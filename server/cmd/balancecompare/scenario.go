package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"gopkg.in/yaml.v3"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/balance"
)

type scenario struct {
	Name     string `yaml:"name"`
	SetupSQL string `yaml:"setup_sql"`
	// Accounts is SQL selecting the ids of the accounts to sync, in order;
	// every account (by id) when empty.
	Accounts string `yaml:"accounts"`
	// Windows are the sync windows each account is synced with, in turn:
	// "" for a full sync, an ISO date, or today, today-N, today+N (UTC).
	Windows []string `yaml:"windows"`
	// Expect "error" when both sides are to fail.
	Expect string `yaml:"expect"`
}

func loadScenarios(path string) ([]scenario, error) {
	if path == "" {
		return []scenario{{Name: "every account, full sync"}}, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Scenarios []scenario `yaml:"scenarios"`
	}
	if err := yaml.Unmarshal(raw, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return file.Scenarios, nil
}

type outcome struct {
	runs, accounts    int
	railsTime, goTime time.Duration
	diffs, notes      []string
}

func runScenario(ctx context.Context, sc scenario, railsPool, goPool *pgxpool.Pool, rails *railsRunner) (outcome, error) {
	var o outcome
	for _, pool := range []*pgxpool.Pool{railsPool, goPool} {
		if err := prepare(ctx, pool, sc); err != nil {
			return o, err
		}
	}
	runs, accounts, err := scenarioRuns(ctx, railsPool, sc)
	if err != nil {
		return o, err
	}
	o.runs, o.accounts = len(runs), accounts
	railsBefore, err := capture(ctx, railsPool)
	if err != nil {
		return o, err
	}
	goBefore, err := capture(ctx, goPool)
	if err != nil {
		return o, err
	}
	railsStarted := time.Now()
	railsResults, err := rails.materialize(runs)
	if err != nil {
		return o, err
	}
	goStarted := time.Now()
	goResults, err := runGo(ctx, goPool, runs)
	if err != nil {
		return o, err
	}
	railsAfter, err := capture(ctx, railsPool)
	if err != nil {
		return o, err
	}
	goAfter, err := capture(ctx, goPool)
	if err != nil {
		return o, err
	}
	for i := range runs {
		o.railsTime += railsResults[i].duration()
		o.goTime += goResults[i].elapsed
		o.compareRun(sc, runs[i], railsResults[i], goResults[i])
	}
	o.diffs = append(o.diffs, compareStates(
		sideState{before: railsBefore, after: railsAfter, started: railsStarted},
		sideState{before: goBefore, after: goAfter, started: goStarted},
	)...)
	return o, nil
}

func (o *outcome) compareRun(sc scenario, run railsRun, rails railsResult, goSide goResult) {
	label := run.AccountID
	if run.WindowStartDate != nil {
		label += " from " + *run.WindowStartDate
	}
	if rails.AccountID != run.AccountID {
		o.diffs = append(o.diffs, fmt.Sprintf("%s: Rails reported account %s", label, rails.AccountID))
	}
	if rails.Today != goSide.today.String() {
		o.diffs = append(o.diffs, fmt.Sprintf("%s: today is %s in Rails, %s in Go", label, rails.Today, goSide.today))
	}
	railsFailed, goFailed := rails.Error != nil, goSide.err != nil
	switch {
	case railsFailed && goFailed:
		o.notes = append(o.notes, fmt.Sprintf("%s failed on both: Rails %s | Go %v", label, *rails.Error, goSide.err))
		if sc.Expect != "error" {
			o.diffs = append(o.diffs, label+": failed on both sides")
		}
	case railsFailed:
		o.diffs = append(o.diffs, fmt.Sprintf("%s: Rails failed (%s), Go did not", label, *rails.Error))
	case goFailed:
		o.diffs = append(o.diffs, fmt.Sprintf("%s: Go failed (%v), Rails did not", label, goSide.err))
	case sc.Expect == "error":
		o.diffs = append(o.diffs, label+": expected both sides to fail")
	}
}

func prepare(ctx context.Context, pool *pgxpool.Pool, sc scenario) error {
	if _, err := pool.Exec(ctx, "SELECT writecompare.reset()"); err != nil {
		return fmt.Errorf("reset: %w", err)
	}
	if strings.TrimSpace(sc.SetupSQL) == "" {
		return nil
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, preludeSQL); err != nil {
		return fmt.Errorf("prelude: %w", err)
	}
	if _, err := tx.Exec(ctx, sc.SetupSQL); err != nil {
		return fmt.Errorf("setup_sql: %w", err)
	}
	return tx.Commit(ctx)
}

func scenarioRuns(ctx context.Context, pool *pgxpool.Pool, sc scenario) ([]railsRun, int, error) {
	query := sc.Accounts
	if strings.TrimSpace(query) == "" {
		query = "SELECT id FROM accounts ORDER BY id"
	}
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, 0, fmt.Errorf("accounts: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	windows := sc.Windows
	if len(windows) == 0 {
		windows = []string{""}
	}
	var runs []railsRun
	for _, window := range windows {
		date, err := windowDate(window)
		if err != nil {
			return nil, 0, err
		}
		for _, id := range ids {
			runs = append(runs, railsRun{AccountID: id, WindowStartDate: date})
		}
	}
	return runs, len(ids), nil
}

func windowDate(window string) (*string, error) {
	if window == "" {
		return nil, nil
	}
	if rest, ok := strings.CutPrefix(window, "today"); ok {
		days := 0
		if rest != "" {
			n, err := strconv.Atoi(rest)
			if err != nil {
				return nil, fmt.Errorf("window %q: %w", window, err)
			}
			days = n
		}
		date := (balance.DateIn(time.Now(), time.UTC) + balance.Date(days)).String()
		return &date, nil
	}
	if _, err := balance.ParseDate(window); err != nil {
		return nil, fmt.Errorf("window %q: %w", window, err)
	}
	return &window, nil
}

type goResult struct {
	today   balance.Date
	elapsed time.Duration
	err     error
}

func runGo(ctx context.Context, pool *pgxpool.Pool, runs []railsRun) ([]goResult, error) {
	var results []goResult
	for _, r := range runs {
		var timezone *string
		err := pool.QueryRow(ctx, "SELECT f.timezone FROM accounts a JOIN families f ON f.id = a.family_id WHERE a.id = $1", r.AccountID).Scan(&timezone)
		if err != nil {
			return nil, fmt.Errorf("family of %s: %w", r.AccountID, err)
		}
		opts := balance.Options{Today: balance.DateIn(time.Now(), api.FamilyLocation(timezone))}
		if r.WindowStartDate != nil {
			date, err := balance.ParseDate(*r.WindowStartDate)
			if err != nil {
				return nil, err
			}
			opts.WindowStartDate = &date
		}
		started := time.Now()
		_, err = balance.SyncAccount(ctx, pool, r.AccountID, opts)
		results = append(results, goResult{today: opts.Today, elapsed: time.Since(started), err: err})
	}
	return results, nil
}
