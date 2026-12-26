// Command importcompare checks that the Go port of an Enable Banking item
// sync (internal/ebimport) has the same effects as Rails'
// EnableBankingItem::Syncer. For each scenario it resets two copies of the
// database and their Redis DBs, runs the scenario's setup SQL, serves its
// canned Enable Banking answers from a fake, runs perform_sync and
// perform_post_sync in the Rails container and in-process in Go, and
// compares every row each side changed, the sequences, the Sidekiq jobs,
// what each side asked Enable Banking and what each raised. See
// server/importcompare/README.md.
//
//	importcompare/run.sh -run 'first import' -show
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/guusli/visst/server/internal/enablebanking"
	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/railsjobs"
)

type options struct {
	scenarios      stringList
	railsDB        string
	goDB           string
	railsRedis     string
	goRedis        string
	sourceDB       string
	secretKeyBase  string
	fakeEB         string
	testKey        string
	railsContainer string
	railsLog       string
	run            string
	show           bool
	slack          time.Duration
	maxDiffs       int
	repeat         int
}

// stringList is a repeatable flag whose values may also be comma-separated.
type stringList []string

func (l *stringList) String() string { return strings.Join(*l, ",") }

func (l *stringList) Set(value string) error {
	for _, part := range strings.Split(value, ",") {
		if part = strings.TrimSpace(part); part != "" {
			*l = append(*l, part)
		}
	}
	return nil
}

var timeNow = time.Now

func main() {
	opts := parseFlags()
	failed, err := run(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "importcompare:", err)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}

func parseFlags() options {
	var opts options
	flag.Var(&opts.scenarios, "scenarios", "scenario files (repeatable or comma-separated; default importcompare/scenarios.yml)")
	flag.StringVar(&opts.railsDB, "rails-db", "postgres://visst:spike@localhost:55432/wc_rails_split?sslmode=disable", "Rails' database copy")
	flag.StringVar(&opts.goDB, "go-db", "postgres://visst:spike@localhost:55432/wc_go_split?sslmode=disable", "Go's database copy")
	flag.StringVar(&opts.railsRedis, "rails-redis", "redis://localhost:36379/4", "Rails' Redis DB")
	flag.StringVar(&opts.goRedis, "go-redis", "redis://localhost:36379/5", "Go's Redis DB")
	flag.StringVar(&opts.sourceDB, "source-db", "visst_spike", "the original database, which is never written")
	flag.StringVar(&opts.secretKeyBase, "secret-key-base", envOr("SECRET_KEY_BASE", "spike-only-not-secret"), "Rails' SECRET_KEY_BASE, to read and write encrypted columns")
	flag.StringVar(&opts.fakeEB, "fake-eb", "127.0.0.1:33023", "address of the fake Enable Banking server (Rails calls it at /rails, Go at /go)")
	flag.StringVar(&opts.testKey, "test-key", "writecompare/enable_banking_test_key.pem", "the key the fixture connection signs JWTs with (checked by the fake)")
	flag.StringVar(&opts.railsContainer, "rails-container", "visst-wc-rails-eb", "the Rails container whose Enable Banking calls go to the fake")
	flag.StringVar(&opts.railsLog, "rails-log", "", "file for the Rails runner's log output (default: discarded)")
	flag.StringVar(&opts.run, "run", "", "only scenarios whose name matches this regexp")
	flag.BoolVar(&opts.show, "show", false, "print every scenario's effects (Rails side), not only differences")
	flag.DurationVar(&opts.slack, "slack", 2*time.Second, "how far outside a run a timestamp still counts as <now>")
	flag.IntVar(&opts.maxDiffs, "max-diffs", 80, "differences printed per scenario (0 for all)")
	flag.IntVar(&opts.repeat, "repeat", 1, "run the scenarios this many times")
	flag.Parse()
	if len(opts.scenarios) == 0 {
		opts.scenarios = stringList{"importcompare/scenarios.yml"}
	}
	return opts
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

type runner struct {
	opts      options
	rails     *side
	golang    *side
	keys      tableKeys
	known     map[string]bool
	decryptor *railscompat.Decryptor
	eb        *fakeEnableBanking
	ebClient  *enablebanking.Client
	jobs      *railsjobs.Client
	railsRun  *railsRunner
}

func run(opts options) (bool, error) {
	ctx := context.Background()
	scenarios, err := selectScenarios(opts)
	if err != nil {
		return false, err
	}
	r, err := newRunner(ctx, opts)
	if err != nil {
		return false, err
	}
	defer r.close()

	started := time.Now()
	var results []scenarioResult
	for range max(opts.repeat, 1) {
		for _, s := range scenarios {
			result := r.runScenario(ctx, s)
			result.print(opts)
			results = append(results, result)
		}
	}
	return printSummary(results, time.Since(started)), nil
}

func selectScenarios(opts options) ([]Scenario, error) {
	scenarios, err := loadScenarios(opts.scenarios, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	if opts.run == "" {
		return scenarios, nil
	}
	pattern, err := regexp.Compile(opts.run)
	if err != nil {
		return nil, fmt.Errorf("-run: %w", err)
	}
	var selected []Scenario
	for _, s := range scenarios {
		if pattern.MatchString(s.Name) {
			selected = append(selected, s)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no scenario matches -run %q", opts.run)
	}
	return selected, nil
}

func newRunner(ctx context.Context, opts options) (*runner, error) {
	if opts.railsRedis == opts.goRedis || opts.railsDB == opts.goDB {
		return nil, fmt.Errorf("Rails and Go need a database copy and a Redis DB each")
	}
	primary, deterministic, salt := railscompat.DerivedEncryptionKeys(opts.secretKeyBase)
	decryptor, err := railscompat.NewDecryptor(primary, deterministic, salt)
	if err != nil {
		return nil, err
	}
	r := &runner{opts: opts, decryptor: decryptor}
	if r.eb, err = startFakeEnableBanking(opts.fakeEB, opts.testKey); err != nil {
		return nil, err
	}
	if r.rails, err = newSide(ctx, railsSide, opts.railsDB, opts.railsRedis); err != nil {
		r.close()
		return nil, err
	}
	if r.golang, err = newSide(ctx, goSide, opts.goDB, opts.goRedis); err != nil {
		r.close()
		return nil, err
	}
	if err := r.prepare(ctx); err != nil {
		r.close()
		return nil, err
	}
	r.jobs = railsjobs.NewWithRedis(r.golang.redis)
	httpClient, err := enablebanking.HTTPClientFromEnv(func(string) string { return "" })
	if err != nil {
		r.close()
		return nil, err
	}
	r.ebClient = enablebanking.NewClient("http://"+opts.fakeEB+"/"+goSide, httpClient)
	log, err := railsLog(opts.railsLog)
	if err != nil {
		r.close()
		return nil, err
	}
	if r.railsRun, err = startRailsRunner(ctx, opts.railsContainer, log); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func railsLog(path string) (io.Writer, error) {
	if path == "" {
		return io.Discard, nil
	}
	file, err := os.Create(path)
	if err != nil {
		return nil, fmt.Errorf("-rails-log: %w", err)
	}
	return file, nil
}

func newSide(ctx context.Context, name, databaseURL, redisURL string) (*side, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("%s database URL: %w", name, err)
	}
	config.MaxConns = 8
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("%s database: %w", name, err)
	}
	redisOptions, err := redis.ParseURL(redisURL)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("%s Redis URL: %w", name, err)
	}
	return &side{name: name, db: pool, redis: redis.NewClient(redisOptions)}, nil
}

// prepare checks both copies are safe to write and start from the same
// snapshot, and loads what every scenario needs from it.
func (r *runner) prepare(ctx context.Context) error {
	digests := map[string]string{}
	for _, s := range r.sides() {
		if err := s.checkTargets(ctx, r.opts.sourceDB); err != nil {
			return err
		}
		digest, err := s.snapshotDigest(ctx)
		if err != nil {
			return fmt.Errorf("%s snapshot digest: %w", s.name, err)
		}
		digests[s.name] = digest
	}
	if digests[railsSide] != digests[goSide] {
		return fmt.Errorf("the copies have different snapshots: run wc.sh create-dbs (or wc.sh snapshot on identical copies)")
	}
	keys, err := loadTableKeys(ctx, r.rails)
	if err != nil {
		return err
	}
	r.keys = keys
	uuids, err := r.rails.snapshotUUIDs(ctx)
	if err != nil {
		return fmt.Errorf("snapshot UUIDs: %w", err)
	}
	r.known = map[string]bool{}
	for _, id := range uuids {
		r.known[id] = true
	}
	return nil
}

func (r *runner) sides() []*side { return []*side{r.rails, r.golang} }

func (r *runner) close() {
	r.railsRun.close()
	r.eb.close()
	for _, s := range r.sides() {
		if s != nil {
			s.db.Close()
			if err := s.redis.Close(); err != nil {
				fmt.Fprintln(os.Stderr, "importcompare: close Redis:", err)
			}
		}
	}
}

// bothSides runs step for Rails and Go at the same time.
func (r *runner) bothSides(step func(*side) error) error {
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, s := range r.sides() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = step(s)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

type scenarioResult struct {
	s         Scenario
	err       error
	diffs     []difference
	expectErr []string
	shown     map[string]string
	prepare   time.Duration
	railsTook time.Duration
	goTook    time.Duration
	total     time.Duration
}

func (r scenarioResult) passed() bool {
	return r.err == nil && len(r.expectErr) == 0 && (len(r.diffs) > 0) == r.s.ExpectDifferent
}

func (r *runner) runScenario(ctx context.Context, s Scenario) scenarioResult {
	started := time.Now()
	result := scenarioResult{s: s}
	r.eb.reset(s.EnableBanking)
	known, err := r.prepareScenario(ctx, s)
	result.prepare = time.Since(started)
	if err != nil {
		result.err = err
		return result
	}
	for _, step := range s.Before {
		for _, id := range uuidPattern.FindAllString(step.SQL+step.After, -1) {
			known[strings.ToLower(id)] = true
		}
	}
	firstStarted, stepDiffs, err := r.runBefore(ctx, s)
	if err != nil {
		result.err = err
		return result
	}
	r.eb.load(s.EnableBanking)
	runs := map[string]runResult{}
	if runs[railsSide], err = r.railsRun.run(ctx, s.SyncID); err != nil {
		result.err = err
		return result
	}
	runs[goSide] = r.runGo(ctx, s.SyncID)
	result.railsTook, result.goTook = runs[railsSide].took(), runs[goSide].took()
	for name, started := range firstStarted {
		run := runs[name]
		run.started = started
		runs[name] = run
	}
	sideEffects, err := r.collect(ctx, s, known, runs)
	if err != nil {
		result.err = err
		return result
	}
	result.diffs = append(stepDiffs, compareLines(sideEffects[railsSide].lines, sideEffects[goSide].lines)...)
	result.expectErr = checkExpectedError(s, runs)
	if r.opts.show {
		result.shown = sideEffects[railsSide].lines
	}
	result.total = time.Since(started)
	return result
}

// runBefore runs the scenario's earlier syncs on each side. It returns when
// each side's first one started, and the steps whose errors differ.
func (r *runner) runBefore(ctx context.Context, s Scenario) (map[string]time.Time, []difference, error) {
	firstStarted := map[string]time.Time{}
	var diffs []difference
	for i, step := range s.Before {
		now := stepNow(step.SQL)
		if err := r.bothSides(func(side *side) error { return side.runSQL(ctx, expandNow(step.SQL, now)) }); err != nil {
			return nil, nil, fmt.Errorf("before[%d] sql: %w", i, err)
		}
		if step.SyncID == "" {
			continue
		}
		r.eb.load(step.EnableBanking)
		rails, err := r.railsRun.run(ctx, step.SyncID)
		if err != nil {
			return nil, nil, err
		}
		golang := r.runGo(ctx, step.SyncID)
		if len(firstStarted) == 0 {
			firstStarted[railsSide], firstStarted[goSide] = rails.started, golang.started
		}
		if rails.err != golang.err || rails.postErr != golang.postErr {
			diffs = append(diffs, difference{
				path:  fmt.Sprintf("before[%d].error", i),
				rails: fmt.Sprintf("%q / post %q", rails.err, rails.postErr),
				goes:  fmt.Sprintf("%q / post %q", golang.err, golang.postErr),
			})
		}
		if step.After != "" {
			now := stepNow(step.After)
			if err := r.bothSides(func(side *side) error { return side.runSQL(ctx, expandNow(step.After, now)) }); err != nil {
				return nil, nil, fmt.Errorf("before[%d] after: %w", i, err)
			}
		}
	}
	return firstStarted, diffs, nil
}

// stepNow is ${NOW} for a step's SQL: the next whole second, waited for,
// so the rows it writes come after everything the earlier steps wrote on
// both sides (${NOW} has no fraction).
func stepNow(sql string) time.Time {
	if !strings.Contains(sql, "${NOW}") {
		return time.Now()
	}
	next := time.Now().Truncate(time.Second).Add(time.Second)
	time.Sleep(time.Until(next))
	return next
}

func checkExpectedError(s Scenario, runs map[string]runResult) []string {
	if s.ExpectError == nil {
		return nil
	}
	var problems []string
	for _, name := range []string{railsSide, goSide} {
		if got := runs[name].err; got != *s.ExpectError {
			problems = append(problems, fmt.Sprintf("%s raised %q, expected %q", name, got, *s.ExpectError))
		}
	}
	return problems
}

// prepareScenario resets both copies and Redis DBs and runs the setup SQL.
// It returns the UUIDs that exist before the run.
func (r *runner) prepareScenario(ctx context.Context, s Scenario) (map[string]bool, error) {
	now := time.Now()
	err := r.bothSides(func(side *side) error {
		if err := side.reset(ctx); err != nil {
			return err
		}
		if err := side.flushRedis(ctx); err != nil {
			return err
		}
		return side.runSQL(ctx, s.setupFor(side.name, now))
	})
	if err != nil {
		return nil, err
	}
	return r.knownAfterSetup(ctx)
}

// knownAfterSetup adds the UUIDs the setup SQL put in either copy to those
// of the snapshot.
func (r *runner) knownAfterSetup(ctx context.Context) (map[string]bool, error) {
	known := make(map[string]bool, len(r.known))
	for id := range r.known {
		known[id] = true
	}
	for _, s := range r.sides() {
		changes, err := s.rowChanges(ctx, r.keys)
		if err != nil {
			return nil, err
		}
		for _, change := range changes {
			for _, id := range uuidPattern.FindAllString(fmt.Sprint(change.after), -1) {
				known[strings.ToLower(id)] = true
			}
		}
	}
	return known, nil
}

func (r *runner) collect(ctx context.Context, s Scenario, known map[string]bool, runs map[string]runResult) (map[string]effects, error) {
	var mu sync.Mutex
	collected := map[string]effects{}
	err := r.bothSides(func(side *side) error {
		db, err := side.dbState(ctx, r.keys)
		if err != nil {
			return err
		}
		rs, err := side.redisState(ctx)
		if err != nil {
			return err
		}
		run := runs[side.name]
		n := newNormalizer(known, run.started, run.ended, r.opts.slack, r.decryptor)
		e := buildEffects(s, run, db, rs, n)
		r.eb.addTo(e, side.name, n)
		e.dropIgnoredPaths(s.IgnorePaths)
		mu.Lock()
		collected[side.name] = e
		mu.Unlock()
		return nil
	})
	return collected, err
}

func (r scenarioResult) print(opts options) {
	verdict := "PASS"
	if !r.passed() {
		verdict = "FAIL"
	}
	expect := ""
	if r.s.ExpectDifferent {
		expect = " (expects a difference)"
	}
	fmt.Printf("%s  %s%s\n", verdict, r.s.Name, expect)
	if r.err != nil {
		fmt.Printf("      error: %v\n", r.err)
		return
	}
	fmt.Printf("      rails %s · go %s · reset+setup %s · scenario %s\n",
		ms(r.railsTook), ms(r.goTook), ms(r.prepare), ms(r.total))
	for _, problem := range r.expectErr {
		fmt.Printf("      %s\n", problem)
	}
	printDifferences("differences", r.diffs, opts.maxDiffs)
	if r.shown != nil {
		fmt.Println("      effects (rails):")
		for _, path := range sortedKeys(r.shown) {
			fmt.Printf("        %s = %s\n", path, r.shown[path])
		}
	}
}

func printDifferences(label string, diffs []difference, max int) {
	if len(diffs) == 0 {
		return
	}
	fmt.Printf("      %s:\n", label)
	for i, d := range diffs {
		if max > 0 && i == max {
			fmt.Printf("        … %d more (-max-diffs 0 shows all)\n", len(diffs)-max)
			return
		}
		fmt.Printf("        %s\n            rails: %s\n            go:    %s\n", d.path, orMissing(d.rails), orMissing(d.goes))
	}
}

func orMissing(value string) string {
	if value == "" {
		return "(missing)"
	}
	return value
}

func ms(d time.Duration) string {
	return fmt.Sprintf("%dms", d.Milliseconds())
}

func printSummary(results []scenarioResult, took time.Duration) (failed bool) {
	passed := 0
	var railsTimes, goTimes []time.Duration
	for _, r := range results {
		if r.passed() {
			passed++
		}
		if r.err == nil {
			railsTimes, goTimes = append(railsTimes, r.railsTook), append(goTimes, r.goTook)
		}
	}
	fmt.Printf("\n%d/%d scenarios pass in %s (median run rails %s, go %s)\n",
		passed, len(results), took.Round(time.Millisecond), ms(median(railsTimes)), ms(median(goTimes)))
	return passed != len(results)
}

func median(values []time.Duration) time.Duration {
	if len(values) == 0 {
		return 0
	}
	sorted := slices.Clone(values)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	return sorted[len(sorted)/2]
}
