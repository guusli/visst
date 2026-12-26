// Command balancecompare checks that internal/balance materializes balances
// exactly as Rails does. For each scenario it resets two copies of the
// database (the writecompare snapshot), runs the scenario's setup SQL on
// both, runs Rails' balance step for every account in scope on one copy
// (bin/rails runner with runner.rb) and Go's on the other, then compares
// the balances, accounts and debug_log_entries tables and any other table
// either side changed. See the README's "Balances" section.
//
//	go run ./cmd/balancecompare -rails-db postgres://... -go-db postgres://... \
//	  -rails-container visst-wc-rails -scenarios cmd/balancecompare/scenarios.yml
package main

import (
	"context"
	_ "embed"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed runner.rb
var runnerScript []byte

//go:embed prelude.sql
var preludeSQL string

type options struct {
	railsDB        string
	goDB           string
	railsContainer string
	railsTemplate  string
	railsRunDBURL  string
	railsRunRedis  string
	scenariosPath  string
	run            string
	maxDiffs       int
}

func main() {
	opts := options{}
	flag.StringVar(&opts.railsDB, "rails-db", "postgres://visst:spike@localhost:55432/wc_rails?sslmode=disable", "the copy Rails materializes (must have the writecompare snapshot)")
	flag.StringVar(&opts.goDB, "go-db", "postgres://visst:spike@localhost:55432/wc_go?sslmode=disable", "the copy Go materializes")
	flag.StringVar(&opts.railsContainer, "rails-container", "", "a running Rails container on the Rails copy: runs bin/rails runner in it")
	flag.StringVar(&opts.railsTemplate, "rails-template", "visst-spike-rails", "without -rails-container: a one-off container from this container's image and environment")
	flag.StringVar(&opts.railsRunDBURL, "rails-run-db-url", "", "DATABASE_URL of the one-off container (the Rails copy as the container reaches it)")
	flag.StringVar(&opts.railsRunRedis, "rails-run-redis-url", "redis://visst-spike-redis:6379/9", "REDIS_URL of the one-off container")
	flag.StringVar(&opts.scenariosPath, "scenarios", "", "scenarios YAML; without it, one scenario: every account, a full sync")
	flag.StringVar(&opts.run, "run", "", "only scenarios whose name matches this regexp")
	flag.IntVar(&opts.maxDiffs, "max-diffs", 20, "differences printed per scenario (0: all)")
	flag.Parse()

	failed, err := run(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "balancecompare:", err)
		os.Exit(2)
	}
	if failed {
		os.Exit(1)
	}
}

func run(opts options) (bool, error) {
	ctx := context.Background()
	if opts.railsContainer == "" && opts.railsRunDBURL == "" {
		return false, fmt.Errorf("give -rails-container, or -rails-run-db-url for a one-off container")
	}
	scenarios, err := loadScenarios(opts.scenariosPath)
	if err != nil {
		return false, err
	}
	filter, err := regexp.Compile(opts.run)
	if err != nil {
		return false, err
	}
	railsPool, err := pgxpool.New(ctx, opts.railsDB)
	if err != nil {
		return false, err
	}
	defer railsPool.Close()
	goPool, err := pgxpool.New(ctx, opts.goDB)
	if err != nil {
		return false, err
	}
	defer goPool.Close()
	if err := checkSameSnapshot(ctx, railsPool, goPool); err != nil {
		return false, err
	}
	rails, err := newRailsRunner(opts)
	if err != nil {
		return false, err
	}
	defer rails.close()

	failed := false
	var railsTotal, goTotal time.Duration
	runs := 0
	for _, sc := range scenarios {
		if !filter.MatchString(sc.Name) {
			continue
		}
		outcome, err := runScenario(ctx, sc, railsPool, goPool, rails)
		if err != nil {
			return failed, fmt.Errorf("scenario %q: %w", sc.Name, err)
		}
		railsTotal += outcome.railsTime
		goTotal += outcome.goTime
		runs += outcome.runs
		failed = report(sc, outcome, opts.maxDiffs) || failed
	}
	fmt.Printf("\n%d runs: Rails %s, Go %s (materialization only, summed)\n", runs, railsTotal.Round(time.Millisecond), goTotal.Round(time.Millisecond))
	return failed, nil
}

func report(sc scenario, o outcome, maxDiffs int) bool {
	status := "ok  "
	if len(o.diffs) > 0 {
		status = "DIFF"
	}
	fmt.Printf("%s %-60s %3d runs  %3d accounts  Rails %8s  Go %8s\n", status, sc.Name, o.runs, o.accounts,
		o.railsTime.Round(time.Millisecond), o.goTime.Round(time.Millisecond))
	for _, note := range o.notes {
		fmt.Printf("     %s\n", note)
	}
	for i, d := range o.diffs {
		if maxDiffs > 0 && i == maxDiffs {
			fmt.Printf("     ... %d more\n", len(o.diffs)-maxDiffs)
			break
		}
		fmt.Printf("     %s\n", strings.ReplaceAll(d, "\n", "\n     "))
	}
	return len(o.diffs) > 0
}
