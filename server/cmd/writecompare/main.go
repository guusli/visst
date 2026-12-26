// Command writecompare checks that a write has the same effects on the Go
// API as on Rails. For each case of a cases file it resets two copies of the
// database and their Redis DBs, sends the request to Rails and to Go, and
// compares the responses, every row the request changed, the sequences and
// the Sidekiq jobs it enqueued. See server/writecompare/README.md.
//
//	go run ./cmd/writecompare -cases writecompare/cases.yml \
//	  -cookie admin=/path/to/cookie -cookie member=/path/to/cookie-member
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/guusli/visst/server/internal/railscompat"
)

type options struct {
	casesPath     string
	railsURL      string
	goURL         string
	railsDB       string
	goDB          string
	railsRedis    string
	goRedis       string
	sourceDB      string
	secretKeyBase string
	cookies       cookieFiles
	run           string
	show          bool
	slack         time.Duration
	goIsRails     bool
	maxDiffs      int
	repeat        int
	fakeEB        string
}

func main() {
	opts := parseFlags()
	failed, err := run(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "writecompare:", err)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}

func parseFlags() options {
	opts := options{cookies: cookieFiles{}}
	flag.StringVar(&opts.casesPath, "cases", "writecompare/cases.yml", "cases file (YAML or JSON)")
	flag.StringVar(&opts.railsURL, "rails", "http://localhost:33010", "Rails under comparison")
	flag.StringVar(&opts.goURL, "go", "http://localhost:33011", "Go API under comparison")
	flag.StringVar(&opts.railsDB, "rails-db", "postgres://visst:spike@localhost:55432/wc_rails?sslmode=disable", "Rails' database copy")
	flag.StringVar(&opts.goDB, "go-db", "postgres://visst:spike@localhost:55432/wc_go?sslmode=disable", "Go's database copy")
	flag.StringVar(&opts.railsRedis, "rails-redis", "redis://localhost:36379/2", "Rails' Redis DB")
	flag.StringVar(&opts.goRedis, "go-redis", "redis://localhost:36379/3", "Go's Redis DB")
	flag.StringVar(&opts.sourceDB, "source-db", "visst_spike", "the original database, which is never written")
	flag.StringVar(&opts.secretKeyBase, "secret-key-base", envOr("SECRET_KEY_BASE", "spike-only-not-secret"), "Rails' SECRET_KEY_BASE, to read encrypted columns")
	flag.Var(opts.cookies, "cookie", "name=path of a file holding a Cookie header value (repeatable)")
	flag.StringVar(&opts.run, "run", "", "only cases whose name matches this regexp")
	flag.BoolVar(&opts.show, "show", false, "print every case's effects, not only differences")
	flag.DurationVar(&opts.slack, "slack", 2*time.Second, "how far outside the request a timestamp still counts as <now>")
	flag.BoolVar(&opts.goIsRails, "go-is-rails", false, "the Go address is a Rails too (self-check): allow Rails answers there")
	flag.IntVar(&opts.maxDiffs, "max-diffs", 80, "differences printed per case (0 for all)")
	flag.IntVar(&opts.repeat, "repeat", 1, "run the cases this many times (to look for flaky ones)")
	flag.StringVar(&opts.fakeEB, "fake-eb", "", "address for the fake Enable Banking server (host:port; Rails calls it at /rails, Go at /go)")
	flag.Parse()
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
}

func run(opts options) (bool, error) {
	ctx := context.Background()
	cases, err := selectCases(opts)
	if err != nil {
		return false, err
	}
	r, err := newRunner(ctx, opts)
	if err != nil {
		return false, err
	}
	defer r.close()

	started := time.Now()
	var results []caseResult
	for range max(opts.repeat, 1) {
		for _, c := range cases {
			result := r.runCase(ctx, c)
			result.print(opts)
			results = append(results, result)
		}
	}
	return printSummary(results, time.Since(started)), nil
}

func selectCases(opts options) ([]Case, error) {
	cases, err := loadCases(opts.casesPath)
	if err != nil {
		return nil, err
	}
	if opts.run == "" {
		return cases, nil
	}
	pattern, err := regexp.Compile(opts.run)
	if err != nil {
		return nil, fmt.Errorf("-run: %w", err)
	}
	var selected []Case
	for _, c := range cases {
		if pattern.MatchString(c.Name) {
			selected = append(selected, c)
		}
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("no case matches -run %q", opts.run)
	}
	return selected, nil
}

func newRunner(ctx context.Context, opts options) (*runner, error) {
	railsHost, err := url.Parse(opts.railsURL)
	if err != nil || railsHost.Host == "" {
		return nil, fmt.Errorf("-rails %q is not a URL", opts.railsURL)
	}
	if opts.railsRedis == opts.goRedis || opts.railsDB == opts.goDB {
		return nil, fmt.Errorf("Rails and Go need a database copy and a Redis DB each")
	}
	primary, deterministic, salt := railscompat.DerivedEncryptionKeys(opts.secretKeyBase)
	decryptor, err := railscompat.NewDecryptor(primary, deterministic, salt)
	if err != nil {
		return nil, err
	}
	r := &runner{opts: opts, decryptor: decryptor}
	if opts.fakeEB != "" {
		keyPath := filepath.Join(filepath.Dir(opts.casesPath), "enable_banking_test_key.pem")
		if r.eb, err = startFakeEnableBanking(opts.fakeEB, keyPath); err != nil {
			return nil, err
		}
	}
	if r.rails, err = newSide(ctx, railsSide, opts.railsURL, railsHost.Host, opts.railsDB, opts.railsRedis); err != nil {
		return nil, err
	}
	if r.golang, err = newSide(ctx, goSide, opts.goURL, railsHost.Host, opts.goDB, opts.goRedis); err != nil {
		r.close()
		return nil, err
	}
	if err := r.prepare(ctx); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func newSide(ctx context.Context, name, baseURL, host, databaseURL, redisURL string) (*side, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("%s database URL: %w", name, err)
	}
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("%s database: %w", name, err)
	}
	redisOptions, err := redis.ParseURL(redisURL)
	if err != nil {
		pool.Close()
		return nil, fmt.Errorf("%s Redis URL: %w", name, err)
	}
	client := &http.Client{
		Timeout:       60 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &side{name: name, baseURL: strings.TrimSuffix(baseURL, "/"), host: host, db: pool,
		redis: redis.NewClient(redisOptions), client: client}, nil
}

// prepare checks both copies are safe to write and start from the same
// snapshot, and loads what every case needs from it.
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
	r.eb.close()
	for _, s := range r.sides() {
		if s != nil {
			s.db.Close()
			s.redis.Close()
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

type caseResult struct {
	c          Case
	err        error
	diffs      []difference
	notes      []difference
	shown      map[string]string
	shownNotes map[string]string
	prepare    time.Duration
	railsTook  time.Duration
	goTook     time.Duration
	total      time.Duration
	goFromRail bool
	goStatus   int
}

func (r caseResult) differs() bool {
	return len(r.diffs) > 0 || r.goFromRail || (r.c.CompareCache && len(r.notes) > 0)
}

func (r caseResult) passed() bool {
	return r.err == nil && r.differs() == r.c.ExpectDifferent
}

func (r *runner) runCase(ctx context.Context, c Case) caseResult {
	started := time.Now()
	result := caseResult{c: c}
	if len(c.EnableBanking) > 0 && r.eb == nil {
		result.err = fmt.Errorf("the case has enable_banking responses: run with -fake-eb")
		return result
	}
	if r.eb != nil {
		r.eb.reset(c.EnableBanking)
	}
	known, tokens, jars, err := r.prepareCase(ctx, c)
	result.prepare = time.Since(started)
	if err != nil {
		result.err = err
		return result
	}
	responses, befores, err := r.sendBoth(ctx, c, tokens, jars)
	if err != nil {
		result.err = err
		return result
	}
	result.railsTook, result.goTook = responses[railsSide].took(), responses[goSide].took()
	result.goFromRail = !r.opts.goIsRails && responses[goSide].header.Get("X-Runtime") != ""
	result.goStatus = responses[goSide].status
	sideEffects, err := r.collect(ctx, c, known, responses, befores)
	if err != nil {
		result.err = err
		return result
	}
	result.diffs = compareLines(sideEffects[railsSide].lines, sideEffects[goSide].lines)
	result.notes = compareLines(sideEffects[railsSide].notes, sideEffects[goSide].notes)
	if r.opts.show {
		result.shown = sideEffects[railsSide].lines
		result.shownNotes = sideEffects[railsSide].notes
	}
	result.total = time.Since(started)
	return result
}

// prepareCase resets both copies and Redis DBs, runs the setup SQL and
// signs in on both sides. It returns the UUIDs that exist before the
// request.
func (r *runner) prepareCase(ctx context.Context, c Case) (map[string]bool, map[string]string, map[string]cookieJar, error) {
	err := r.bothSides(func(s *side) error {
		if err := s.reset(ctx); err != nil {
			return err
		}
		if err := s.flushRedis(ctx); err != nil {
			return err
		}
		return s.runSQL(ctx, c.setupFor(s.name))
	})
	if err != nil {
		return nil, nil, nil, err
	}
	known, err := r.knownAfterSetup(ctx, c)
	if err != nil {
		return nil, nil, nil, err
	}
	cookie, err := r.opts.cookies.read(c.Cookie, r.opts.casesPath)
	if err != nil {
		return nil, nil, nil, err
	}
	var mu sync.Mutex
	tokens, jars := map[string]string{}, map[string]cookieJar{}
	err = r.bothSides(func(s *side) error {
		token, jar, err := s.signIn(ctx, cookie)
		if err != nil {
			return err
		}
		mu.Lock()
		tokens[s.name], jars[s.name] = token, jar
		mu.Unlock()
		if err := s.flushRedis(ctx); err != nil {
			return err
		}
		if err := s.runRedis(ctx, c.SetupRedis); err != nil {
			return err
		}
		return s.runSQL(ctx, c.AfterSignInSQL)
	})
	return known, tokens, jars, err
}

// knownAfterSetup adds the UUIDs setup SQL put in either copy to those of
// the snapshot.
func (r *runner) knownAfterSetup(ctx context.Context, c Case) (map[string]bool, error) {
	if strings.TrimSpace(c.SetupSQL) == "" && strings.TrimSpace(c.GoSetupSQL) == "" {
		return r.known, nil
	}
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

// sendBoth sends the case's before steps and write to Rails, then to Go,
// one side after the other so their times are not skewed by each other.
func (r *runner) sendBoth(ctx context.Context, c Case, tokens map[string]string, jars map[string]cookieJar) (map[string]response, map[string]beforeResult, error) {
	responses, befores := map[string]response{}, map[string]beforeResult{}
	for _, s := range r.sides() {
		jar := jars[s.name]
		before, err := s.runBefore(ctx, c, tokens[s.name], &jar)
		if err != nil {
			return nil, nil, err
		}
		body, err := c.bodyFor(s.name, before)
		if err != nil {
			return nil, nil, err
		}
		res, err := s.send(ctx, c, body, tokens[s.name], jar)
		if err != nil {
			return nil, nil, err
		}
		responses[s.name], befores[s.name] = res, before
	}
	return responses, befores, nil
}

func (r *runner) collect(ctx context.Context, c Case, known map[string]bool, responses map[string]response, befores map[string]beforeResult) (map[string]effects, error) {
	var mu sync.Mutex
	collected := map[string]effects{}
	err := r.bothSides(func(s *side) error {
		db, err := s.dbState(ctx, r.keys)
		if err != nil {
			return err
		}
		rs, err := s.redisState(ctx)
		if err != nil {
			return err
		}
		window := responses[s.name]
		if len(c.Before) > 0 {
			window.started = befores[s.name].started
		}
		n := newNormalizer(known, window, r.opts.slack, r.decryptor)
		n.passwords = c.BcryptPasswords
		e := buildEffects(c, responses[s.name], db, rs, n)
		befores[s.name].addTo(e)
		r.eb.addTo(e, s.name, n)
		e.dropIgnoredPaths(c.IgnorePaths)
		mu.Lock()
		collected[s.name] = e
		mu.Unlock()
		return nil
	})
	return collected, err
}

func (r caseResult) print(opts options) {
	verdict := "PASS"
	if !r.passed() {
		verdict = "FAIL"
	}
	expect := ""
	if r.c.ExpectDifferent {
		expect = " (expects a difference)"
	}
	fmt.Printf("%s  %s%s\n", verdict, r.c.Name, expect)
	if r.err != nil {
		fmt.Printf("      error: %v\n", r.err)
		return
	}
	fmt.Printf("      rails %s · go %s · reset+setup+sign-in %s · case %s\n",
		ms(r.railsTook), ms(r.goTook), ms(r.prepare), ms(r.total))
	if r.goFromRail {
		fmt.Println("      the Go side answered from Rails (X-Runtime header): Go passed the request on instead of serving it")
	}
	if r.goStatus == http.StatusBadGateway && !r.c.ExpectDifferent {
		fmt.Println("      Go answered 502: it passed the request on to its RAILS_URL, so Go does not serve this write yet")
	}
	printDifferences("differences", r.diffs, opts.maxDiffs)
	if len(r.notes) > 0 {
		label := "Rails.cache entries differ (not compared; set compare_cache to fail on them)"
		if r.c.CompareCache {
			label = "Rails.cache entries differ"
		}
		printDifferences(label, r.notes, opts.maxDiffs)
	}
	if r.shown != nil {
		fmt.Println("      effects (rails):")
		for _, path := range sortedKeys(r.shown) {
			fmt.Printf("        %s = %s\n", path, r.shown[path])
		}
		for _, path := range sortedKeys(r.shownNotes) {
			fmt.Printf("        %s = %s (not compared)\n", path, r.shownNotes[path])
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

func printSummary(results []caseResult, took time.Duration) (failed bool) {
	passed := 0
	var railsTimes, goTimes, caseTimes []time.Duration
	for _, r := range results {
		if r.passed() {
			passed++
		}
		if r.err == nil {
			railsTimes, goTimes, caseTimes = append(railsTimes, r.railsTook), append(goTimes, r.goTook), append(caseTimes, r.total)
		}
	}
	fmt.Printf("\n%d/%d cases pass in %s (median per case %s; median request rails %s, go %s)\n",
		passed, len(results), took.Round(time.Millisecond), ms(median(caseTimes)), ms(median(railsTimes)), ms(median(goTimes)))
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
