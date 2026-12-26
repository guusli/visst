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
	"github.com/guusli/visst/server/internal/ebimport"
	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/jobqueue"
	"github.com/guusli/visst/server/internal/railscompat"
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
	ebFake  *ebFake
	fxFake  *fxFake
	// openaiFake answers both sides' AI requests; scenarioEnv is the
	// running scenario's openai_env, prelude the -prelude SQL.
	openaiFake  *openaiFake
	scenarioEnv map[string]string
	prelude     string
	// decryptor reads encrypted columns, whose ciphertext is random.
	decryptor *railscompat.Decryptor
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
	config := syncs.Config{
		Zones:                 api.FamilyZone,
		ExchangeRateTolerance: syncs.ExchangeRateToleranceFromEnv(os.Getenv("TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE")),
		BrandFetch:            server.BrandFetch,
	}
	primary, deterministic, salt := railscompat.DerivedEncryptionKeys(opts.secretKeyBase)
	if c.decryptor, err = railscompat.NewDecryptor(primary, deterministic, salt); err != nil {
		return nil, err
	}
	var importer *ebimport.ItemImporter
	if opts.fakeEB != "" {
		if c.ebFake, err = startEBFake(opts.fakeEB); err != nil {
			return nil, err
		}
		importer = &ebimport.ItemImporter{Options: ebimport.Options{
			Client:    enablebanking.NewClient("http://"+opts.fakeEB+"/go", http.DefaultClient),
			Decryptor: c.decryptor,
			Jobs:      c.jobs,
		}}
		config.ItemImporter = importer
	}
	if opts.fakeFrankfurter == "" {
		return nil, errors.New("-fake-frankfurter is required: neither side may reach the real Frankfurter")
	}
	if c.fxFake, err = startFXFake(opts.fakeFrankfurter); err != nil {
		return nil, err
	}
	config.ExchangeRates = &exchangerates.Service{BaseURL: c.frankfurterURL("go"), Cache: c.jobs}
	if opts.fakeOpenAI != "" {
		if c.openaiFake, err = startOpenAIFake(opts.fakeOpenAI); err != nil {
			return nil, err
		}
	}
	if opts.prelude != "" {
		data, err := os.ReadFile(opts.prelude)
		if err != nil {
			return nil, err
		}
		c.prelude = string(data) + "\n"
	}
	router, worker := jobqueue.New(c.golang.pool, c.jobs, config, jobqueue.WorkerConfig{Env: c.goEnv, CheckRequest: c.checkGoRequest})
	if importer != nil {
		importer.Options.SyncJobs = router
	}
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

// frankfurterURL is the fake Frankfurter's base URL for a side: Rails
// reaches the host from its container.
func (c *comparison) frankfurterURL(side string) string {
	_, port, _ := strings.Cut(c.opts.fakeFrankfurter, ":")
	if side == "rails" {
		return "http://host.docker.internal:" + port + "/rails"
	}
	return "http://127.0.0.1:" + port + "/go"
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
	if c.ebFake != nil {
		c.ebFake.load(scenario.EnableBanking)
	}
	c.fxFake.load(scenario.Frankfurter)
	if c.openaiFake != nil {
		c.openaiFake.load(scenario.OpenAI, expandLabels)
	} else if len(scenario.OpenAI) > 0 {
		res.err = errors.New("the scenario has openai answers: needs -fake-openai")
		return res
	}
	c.scenarioEnv = scenario.OpenAIEnv
	for _, s := range c.sides() {
		setupStarts[s.name] = time.Now()
		if err := c.reset(ctx, s, c.expand(s.name, c.prelude+scenario.SetupSQL)); err != nil {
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
	res.railsNotes, err = c.runRails(ctx, c.expandSteps("rails", scenario.Steps), jars["rails"], tokens["rails"])
	railsEnd := time.Now()
	res.railsTook = railsEnd.Sub(railsStart)
	if err != nil {
		res.err = err
		return res
	}
	goStart := time.Now()
	res.goNotes, err = c.runGo(ctx, c.expandSteps("go", scenario.Steps), jars["go"], tokens["go"])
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
	for _, s := range c.sides() {
		for i, request := range c.fxFake.received(s.name) {
			sideEffects[s.name][fmt.Sprintf("frankfurter[%d]", i)] = request
		}
	}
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
	changes := changesBetween(setup, final)
	for _, change := range changes {
		c.decryptRow(change.before)
		c.decryptRow(change.after)
	}
	e := buildEffects(changes, jobs, other, n)
	if c.openaiFake != nil {
		c.openaiFake.addEffects(e, s.name)
		base := c.openaiFake.base(s.name)
		for key, value := range e {
			e[key] = strings.ReplaceAll(value, base, "{{openai_base}}")
		}
	}
	return e, nil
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
	data, err := json.Marshal(map[string]any{"classes": jobqueue.RegisteredClasses(), "steps": steps})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(c.tempDir, "steps.json"), data, 0o644); err != nil {
		return nil, err
	}
	dir := "/tmp/synccompare"
	for _, name := range []string{"runner.rb", "steps.json"} {
		if err := c.copyIntoContainer(filepath.Join(c.tempDir, name), dir+"/"+name); err != nil {
			return nil, err
		}
	}
	fake := c.frankfurterURL("rails")
	args := []string{"exec", "-e", "FRANKFURTER_URL=" + fake}
	for _, env := range c.railsEnv() {
		args = append(args, "-e", env)
	}
	args = append(args, c.opts.railsContainer, "bin/rails", "runner", dir+"/runner.rb", dir+"/steps.json", fake)
	out, err := exec.Command("docker", args...).CombinedOutput()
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

// copyIntoContainer writes a file into the Rails container through docker
// exec, which works where docker cp trips over the container's mounts.
// copyIntoContainer writes as root: a directory an earlier docker cp made is
// not the app user's. The runner only reads the files.
func (c *comparison) copyIntoContainer(source, target string) error {
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	cmd := exec.Command("docker", "exec", "-i", "-u", "0", c.opts.railsContainer, "sh", "-c", `mkdir -p "$(dirname "$1")" && cat > "$1" && chmod a+r "$1"`, "sh", target)
	cmd.Stdin = file
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("copy %s into %s: %v: %s", filepath.Base(source), c.opts.railsContainer, err, out)
	}
	return nil
}

// decryptRow shows encrypted columns as their plaintext: an encrypted jsonb
// value is kept by Postgres as an object {"h":..,"p":..}, an encrypted
// string as that object's JSON text.
func (c *comparison) decryptRow(row map[string]any) {
	for column, value := range row {
		var message string
		switch v := value.(type) {
		case map[string]any:
			if _, ok := v["p"]; !ok || len(v) != 2 {
				continue
			}
			if _, ok := v["h"]; !ok {
				continue
			}
			// Decrypt wants Rails' key order, "p" first.
			message = `{"p":` + jsonText(v["p"]) + `,"h":` + jsonText(v["h"]) + `}`
		case string:
			if !strings.HasPrefix(v, `{"p":`) {
				continue
			}
			message = v
		default:
			continue
		}
		plain, err := c.decryptor.Decrypt(message)
		if err != nil {
			row[column] = "<undecryptable>"
			continue
		}
		row[column] = "<encrypted: " + plain + ">"
	}
}
