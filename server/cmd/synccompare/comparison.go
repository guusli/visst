package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/jobqueue"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

type side struct {
	name  string
	pool  *pgxpool.Pool
	redis *redis.Client
	url   string
	host  string
}

type comparison struct {
	opts    options
	rails   *side
	golang  *side
	keys    map[string][]string
	known   map[string]bool
	worker  *jobqueue.Worker
	router  *jobqueue.Router
	runner  *syncs.Runner
	jobs    *railsjobs.Client
	tempDir string
	http    *http.Client
}

func newComparison(ctx context.Context, opts options) (*comparison, error) {
	if opts.railsDB == opts.goDB || opts.railsRedis == opts.goRedis {
		return nil, errors.New("Rails and Go need a database copy and a Redis DB each")
	}
	c := &comparison{opts: opts, http: &http.Client{Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	railsHost := ""
	if u, err := url.Parse(opts.railsURL); err == nil {
		railsHost = u.Host
	}
	var err error
	if c.rails, err = newSide(ctx, "rails", opts.railsDB, opts.railsRedis, opts.railsURL, railsHost); err != nil {
		return nil, err
	}
	if c.golang, err = newSide(ctx, "go", opts.goDB, opts.goRedis, opts.goURL, railsHost); err != nil {
		return nil, err
	}
	for _, s := range c.sides() {
		var hasSnapshot bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = 'writecompare')`).Scan(&hasSnapshot); err != nil || !hasSnapshot {
			return nil, fmt.Errorf("%s copy has no writecompare snapshot (wc.sh create-dbs): %v", s.name, err)
		}
	}
	if c.keys, err = loadTableKeys(ctx, c.rails.pool); err != nil {
		return nil, err
	}
	if c.known, err = snapshotUUIDs(ctx, c.rails.pool); err != nil {
		return nil, err
	}
	if err := jobqueue.EnsureSchema(ctx, c.golang.pool); err != nil {
		return nil, err
	}
	c.jobs = railsjobs.NewWithRedis(c.golang.redis)
	server := api.NewServer(c.golang.pool, nil, nil, c.jobs, api.Config{})
	router, worker := jobqueue.New(c.golang.pool, c.jobs, syncs.Config{
		Zones:                 api.FamilyZone,
		ExchangeRateTolerance: syncs.ExchangeRateToleranceFromEnv(os.Getenv("TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE")),
		BrandFetch:            server.BrandFetch,
	}, jobqueue.WorkerConfig{})
	c.worker, c.router, c.runner = worker, router, router.Runner()
	if c.tempDir, err = os.MkdirTemp("", "synccompare"); err != nil {
		return nil, err
	}
	if err := os.Chmod(c.tempDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(c.tempDir, "runner.rb"), runnerScript, 0o644); err != nil {
		return nil, err
	}
	return c, nil
}

func newSide(ctx context.Context, name, databaseURL, redisURL, serverURL, host string) (*side, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("%s database URL: %w", name, err)
	}
	config.MaxConns = 6
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("%s database: %w", name, err)
	}
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("%s Redis URL: %w", name, err)
	}
	if options.DB == 0 {
		return nil, fmt.Errorf("%s: refusing Redis DB 0", name)
	}
	return &side{name: name, pool: pool, redis: redis.NewClient(options), url: strings.TrimSuffix(serverURL, "/"), host: host}, nil
}

func (c *comparison) sides() []*side { return []*side{c.rails, c.golang} }

func (c *comparison) close() {
	for _, s := range c.sides() {
		if s != nil {
			s.pool.Close()
			s.redis.Close()
		}
	}
	if c.tempDir != "" {
		os.RemoveAll(c.tempDir)
	}
}

func snapshotUUIDs(ctx context.Context, pool *pgxpool.Pool) (map[string]bool, error) {
	rows, err := pool.Query(ctx, `SELECT writecompare.snapshot_uuids()`)
	if err != nil {
		return nil, fmt.Errorf("snapshot UUIDs: %w", err)
	}
	defer rows.Close()
	known := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		known[strings.ToLower(id)] = true
	}
	return known, rows.Err()
}

// reset puts the side back to the snapshot, empties its Redis DB and Go's
// queue, and runs the setup.
func (c *comparison) reset(ctx context.Context, s *side, setupSQL string) error {
	if _, err := s.pool.Exec(ctx, `SELECT writecompare.reset()`); err != nil {
		return fmt.Errorf("%s reset: %w", s.name, err)
	}
	if s == c.golang {
		if _, err := s.pool.Exec(ctx, `TRUNCATE go_jobs.jobs`); err != nil {
			return fmt.Errorf("go queue reset: %w", err)
		}
	}
	if err := s.redis.FlushDB(ctx).Err(); err != nil {
		return fmt.Errorf("%s Redis flush: %w", s.name, err)
	}
	if strings.TrimSpace(setupSQL) != "" {
		if _, err := s.pool.Exec(ctx, setupSQL); err != nil {
			return fmt.Errorf("%s setup: %w", s.name, err)
		}
	}
	return nil
}

func (c *comparison) runScenario(ctx context.Context, scenario Scenario) result {
	res := result{scenario: scenario}
	setups := map[string]rowSet{}
	setupStarts := map[string]time.Time{}
	for _, s := range c.sides() {
		setupStarts[s.name] = time.Now()
		if err := c.reset(ctx, s, scenario.SetupSQL); err != nil {
			res.err = err
			return res
		}
		set, err := readRowSet(ctx, s.pool, c.keys)
		if err != nil {
			res.err = err
			return res
		}
		setups[s.name] = set
	}
	known := c.knownAfterSetup(setups)
	jars, tokens, err := c.signIn(ctx, scenario)
	if err != nil {
		res.err = err
		return res
	}
	railsStart := time.Now()
	res.railsNotes, err = c.runRails(ctx, scenario.Steps, jars["rails"], tokens["rails"])
	railsEnd := time.Now()
	res.railsTook = railsEnd.Sub(railsStart)
	if err != nil {
		res.err = err
		return res
	}
	goStart := time.Now()
	res.goNotes, err = c.runGo(ctx, scenario.Steps, jars["go"], tokens["go"])
	goEnd := time.Now()
	res.goTook = goEnd.Sub(goStart)
	if err != nil {
		res.err = err
		return res
	}
	sideEffects := map[string]effects{}
	windows := map[string][2]time.Time{"rails": {setupStarts["rails"], railsEnd}, "go": {setupStarts["go"], goEnd}}
	for _, s := range c.sides() {
		e, err := c.collect(ctx, s, setups[s.name], known, windows[s.name])
		if err != nil {
			res.err = err
			return res
		}
		sideEffects[s.name] = e
	}
	addNotes(sideEffects["rails"], res.railsNotes)
	addNotes(sideEffects["go"], res.goNotes)
	res.diffs = compare(sideEffects["rails"], sideEffects["go"])
	res.shown = sideEffects["rails"]
	res.checks, err = c.checkRouting(ctx, scenario)
	if err != nil {
		res.err = err
	}
	return res
}

func (c *comparison) knownAfterSetup(setups map[string]rowSet) map[string]bool {
	known := make(map[string]bool, len(c.known))
	for id := range c.known {
		known[id] = true
	}
	for _, set := range setups {
		for _, row := range set.plus {
			for _, id := range uuidPattern.FindAllString(jsonText(row), -1) {
				known[strings.ToLower(id)] = true
			}
		}
	}
	return known
}

func (c *comparison) collect(ctx context.Context, s *side, setup rowSet, known map[string]bool, window [2]time.Time) (effects, error) {
	final, err := readRowSet(ctx, s.pool, c.keys)
	if err != nil {
		return nil, err
	}
	jobs, other, err := redisJobs(ctx, s.redis)
	if err != nil {
		return nil, err
	}
	if s == c.golang {
		queued, err := goQueueJobs(ctx, s.pool)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, queued...)
	}
	n := &normalizer{known: known, names: map[string]string{}, start: window[0], end: window[1], slack: c.opts.slack}
	return buildEffects(changesBetween(setup, final), jobs, other, n), nil
}

// checkRouting checks where Go put the scenario's syncs: on its own queue,
// or handed to Rails' Sidekiq.
func (c *comparison) checkRouting(ctx context.Context, scenario Scenario) ([]string, error) {
	var problems []string
	sidekiq, _, err := redisJobs(ctx, c.golang.redis)
	if err != nil {
		return nil, err
	}
	queued, err := goQueueJobs(ctx, c.golang.pool)
	if err != nil {
		return nil, err
	}
	has := func(jobs []job, syncID string) bool {
		for _, j := range jobs {
			if j.class == "SyncJob" && strings.Contains(jsonText(j.arguments), syncID) {
				return true
			}
		}
		return false
	}
	for _, id := range scenario.ExpectHandOff {
		if !has(sidekiq, id) || has(queued, id) {
			problems = append(problems, fmt.Sprintf("check: sync %s should be handed to Rails' Sidekiq", id))
		}
	}
	for _, id := range scenario.ExpectGoQueued {
		if !has(queued, id) {
			problems = append(problems, fmt.Sprintf("check: sync %s should be on Go's queue", id))
		}
	}
	return problems, nil
}

// runRails runs the steps in the Rails container, in batches of steps
// runner.rb takes, and sends request steps to the Rails server.
func (c *comparison) runRails(ctx context.Context, steps []Step, jar cookieJar, token string) ([]string, error) {
	var notes []string
	var batch []Step
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		out, err := c.runnerRB(batch)
		batch = nil
		notes = append(notes, out...)
		return err
	}
	for _, step := range steps {
		if step.railsOnly() {
			batch = append(batch, step)
			continue
		}
		if err := flush(); err != nil {
			return notes, err
		}
		note, err := c.send(ctx, c.rails, step.Request, jar, token)
		if err != nil {
			return notes, err
		}
		notes = append(notes, note)
	}
	return notes, flush()
}

func (c *comparison) runnerRB(steps []Step) ([]string, error) {
	data, err := json.Marshal(steps)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(c.tempDir, "steps.json"), data, 0o644); err != nil {
		return nil, err
	}
	dir := "/tmp/synccompare"
	if out, err := exec.Command("docker", "cp", c.tempDir+"/.", c.opts.railsContainer+":"+dir).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("docker cp: %v: %s", err, out)
	}
	out, err := exec.Command("docker", "exec", c.opts.railsContainer, "bin/rails", "runner", dir+"/runner.rb", dir+"/steps.json").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("rails runner: %v: %s", err, out)
	}
	var notes []string
	for _, line := range strings.Split(string(out), "\n") {
		payload, ok := strings.CutPrefix(line, "SYNCCOMPARE ")
		if !ok {
			continue
		}
		var stepResult map[string]any
		if err := json.Unmarshal([]byte(payload), &stepResult); err != nil {
			return nil, err
		}
		if message, ok := stepResult["error"]; ok {
			notes = append(notes, fmt.Sprintf("step %v raised %v", stepResult["step"], message))
		}
		if cancelled, ok := stepResult["cancelled"]; ok {
			notes = append(notes, fmt.Sprintf("step %v cancel returned %v", stepResult["step"], cancelled))
		}
	}
	return notes, nil
}

// addNotes compares what the steps answered: a raised error by its step
// (the messages are Ruby's and Go's own), other notes as they are.
func addNotes(e effects, notes []string) {
	for i, note := range notes {
		if step, _, raised := strings.Cut(note, " raised "); raised {
			e["note "+step] = "raised"
			continue
		}
		e[fmt.Sprintf("note[%d]", i)] = note
	}
}
