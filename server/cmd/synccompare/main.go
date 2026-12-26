// Command synccompare runs the same sync on two copies of the database, in
// Rails (SyncJob.perform_now in the Rails container) and in Go's job runner,
// and compares every row the run changed and every job it left. See the
// "Go job runner" section of server/README.md.
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"os"
	"regexp"
	"sort"
	"time"
)

//go:embed runner.rb
var runnerScript []byte

type options struct {
	scenarios       string
	run             string
	railsContainer  string
	railsDB         string
	goDB            string
	railsRedis      string
	goRedis         string
	railsURL        string
	goURL           string
	cookie          string
	slack           time.Duration
	show            bool
	fakeEB          string
	fakeFrankfurter string
	secretKeyBase   string
	fakeOpenAI      string
	prelude         string
}

func main() {
	opts := options{}
	flag.StringVar(&opts.scenarios, "scenarios", "cmd/synccompare/scenarios.yml", "scenario file")
	flag.StringVar(&opts.run, "run", "", "only scenarios whose name matches this regexp")
	flag.StringVar(&opts.railsContainer, "rails-container", "visst-wc-rails-transfer", "the Rails container on the Rails copy")
	flag.StringVar(&opts.railsDB, "rails-db", "postgres://visst:spike@localhost:55432/wc_rails_transfer?sslmode=disable", "Rails' copy")
	flag.StringVar(&opts.goDB, "go-db", "postgres://visst:spike@localhost:55432/wc_go_transfer?sslmode=disable", "Go's copy")
	flag.StringVar(&opts.railsRedis, "rails-redis", "redis://localhost:36379/6", "the Redis DB of the Rails container")
	flag.StringVar(&opts.goRedis, "go-redis", "redis://localhost:36379/7", "the Redis DB Go hands jobs to Rails in")
	flag.StringVar(&opts.railsURL, "rails-url", "http://localhost:33030", "the Rails server, for request steps")
	flag.StringVar(&opts.goURL, "go-url", "", "a Go server with GO_JOBS=1 on Go's copy: request steps go to it and its runner runs Go's jobs; without it Go's jobs run in this process")
	flag.StringVar(&opts.cookie, "cookie", "", "file with a signed-in Cookie header, for request steps")
	flag.DurationVar(&opts.slack, "slack", 2*time.Second, "clock slack between the host and the containers")
	flag.BoolVar(&opts.show, "show", false, "print each scenario's effects (Rails side)")
	flag.StringVar(&opts.fakeEB, "fake-eb", "", "address for a fake Enable Banking (host:port) answering the scenarios' enable_banking; Rails must call it at /rails (the EB container), Go calls it at /go. Empty: Enable Banking items are handed to Rails")
	flag.StringVar(&opts.fakeFrankfurter, "fake-frankfurter", "127.0.0.1:33025", "address for the fake Frankfurter (host:port) both sides call: Rails at /rails, Go at /go")
	flag.StringVar(&opts.secretKeyBase, "secret-key-base", envOr("SECRET_KEY_BASE", "spike-only-not-secret"), "Rails' SECRET_KEY_BASE, for the item import's encrypted columns")
	flag.StringVar(&opts.fakeOpenAI, "fake-openai", "", "address for a fake OpenAI-compatible server (host:port, reachable from the Rails container as host.docker.internal) answering the scenarios' openai; without it neither side may call an AI server")
	flag.StringVar(&opts.prelude, "prelude", "", "SQL file run before each scenario's setup_sql, in its session (cmd/synccompare/categorize_prelude.sql)")
	flag.Parse()
	failed, err := run(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "synccompare:", err)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}

func run(opts options) (bool, error) {
	ctx := context.Background()
	scenarios, err := loadScenarios(opts.scenarios)
	if err != nil {
		return false, err
	}
	var pattern *regexp.Regexp
	if opts.run != "" {
		if pattern, err = regexp.Compile(opts.run); err != nil {
			return false, err
		}
	}
	c, err := newComparison(ctx, opts)
	if err != nil {
		return false, err
	}
	defer c.close()
	failed := false
	started := time.Now()
	count := 0
	for _, scenario := range scenarios {
		if pattern != nil && !pattern.MatchString(scenario.Name) {
			continue
		}
		count++
		result := c.runScenario(ctx, scenario)
		result.print(opts)
		failed = failed || !result.passed()
	}
	fmt.Printf("\n%d scenarios in %s", count, time.Since(started).Round(time.Millisecond))
	if failed {
		fmt.Println(": some differ")
	} else {
		fmt.Println(": all match")
	}
	return failed, nil
}

type result struct {
	scenario   Scenario
	err        error
	diffs      []difference
	checks     []string
	shown      effects
	railsTook  time.Duration
	goTook     time.Duration
	railsNotes []string
	goNotes    []string
}

func (r result) passed() bool { return r.err == nil && len(r.diffs) == 0 && len(r.checks) == 0 }

func (r result) print(opts options) {
	verdict := "PASS"
	if !r.passed() {
		verdict = "FAIL"
	}
	fmt.Printf("%s  %s\n      rails %s · go %s\n", verdict, r.scenario.Name, r.railsTook.Round(time.Millisecond), r.goTook.Round(time.Millisecond))
	if r.err != nil {
		fmt.Printf("      error: %v\n", r.err)
	}
	for _, note := range r.railsNotes {
		fmt.Printf("      rails: %s\n", note)
	}
	for _, note := range r.goNotes {
		fmt.Printf("      go:    %s\n", note)
	}
	for _, check := range r.checks {
		fmt.Printf("      %s\n", check)
	}
	if len(r.diffs) > 0 {
		fmt.Println("      differences:")
		for _, d := range r.diffs {
			fmt.Printf("        %s\n            rails: %s\n            go:    %s\n", d.path, d.rails, d.gogo)
		}
	}
	if opts.show {
		for _, path := range sortedEffectPaths(r.shown) {
			fmt.Printf("        %s = %s\n", path, r.shown[path])
		}
	}
}

func sortedEffectPaths(e effects) []string {
	paths := make([]string, 0, len(e))
	for path := range e {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	return paths
}

func envOr(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}
