package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Scenario is one Enable Banking item sync run on both sides. See
// server/importcompare/README.md.
type Scenario struct {
	Name string `yaml:"name"`
	// SetupSQL runs on both copies after the reset. It must insert the
	// syncs row SyncID names (status syncing) and whatever state the sync
	// needs.
	SetupSQL string `yaml:"setup_sql"`
	SyncID   string `yaml:"sync_id"`
	// EnableBanking are the fake Enable Banking server's answers; each side
	// gets its own copy.
	EnableBanking []EnableBankingResponse `yaml:"enable_banking"`
	// IgnoreColumns ("table.column") are left out of the row comparison.
	IgnoreColumns []string `yaml:"ignore_columns"`
	// IgnorePaths are output lines left out of the comparison (as
	// writecompare: the path as printed, * for any text).
	IgnorePaths []string `yaml:"ignore_paths"`
	// ExpectError is the message perform_sync should raise on both sides
	// ("" for none). Unset: not checked beyond comparing the sides.
	ExpectError *string `yaml:"expect_error"`
	// ExpectDifferent makes the scenario pass only when the sides differ,
	// for checking the tool itself.
	ExpectDifferent bool `yaml:"expect_different"`
	// GoSetupSQL runs on the Go copy only, after SetupSQL: for sabotage
	// scenarios that check the tool notices a difference.
	GoSetupSQL string `yaml:"go_setup_sql"`
	// Before are earlier syncs each side runs with its own implementation
	// after the setup, in order, before the compared one: the state a
	// later sync meets (stored rows, entries) comes from them.
	Before []Step `yaml:"before"`
}

// Step is an earlier sync of a scenario.
type Step struct {
	// SQL runs on both copies first (${NOW} expanded), e.g. to insert the
	// step's syncs row.
	SQL string `yaml:"sql"`
	// SyncID is the sync to run; none for a step that only runs SQL.
	SyncID        string                  `yaml:"sync_id"`
	EnableBanking []EnableBankingResponse `yaml:"enable_banking"`
	// After runs on both copies once the step's sync ran, e.g. to complete
	// it or edit what it imported.
	After string `yaml:"after"`
}

type scenarioFile struct {
	Scenarios []Scenario `yaml:"scenarios"`
}

var (
	relativeDate = regexp.MustCompile(`\$\{D([+-])(\d+)\}`)
	uuidLike     = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

// loadScenarios reads the scenario files, with ${TODAY} and ${D-3} /
// ${D+2} replaced by dates relative to today (UTC) everywhere in the file.
func loadScenarios(paths []string, today time.Time) ([]Scenario, error) {
	var all []Scenario
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read scenarios: %w", err)
		}
		var file scenarioFile
		if err := yaml.Unmarshal([]byte(expandDates(string(data), today)), &file); err != nil {
			return nil, fmt.Errorf("parse %s: %w", path, err)
		}
		for i, s := range file.Scenarios {
			if err := s.validate(); err != nil {
				return nil, fmt.Errorf("%s scenario %d (%s): %w", path, i+1, s.Name, err)
			}
		}
		all = append(all, file.Scenarios...)
	}
	return all, nil
}

func expandDates(text string, today time.Time) string {
	text = strings.ReplaceAll(text, "${TODAY}", today.Format(time.DateOnly))
	return relativeDate.ReplaceAllStringFunc(text, func(match string) string {
		parts := relativeDate.FindStringSubmatch(match)
		days, _ := strconv.Atoi(parts[2])
		if parts[1] == "-" {
			days = -days
		}
		return today.AddDate(0, 0, days).Format(time.DateOnly)
	})
}

// expandNow replaces ${NOW} with a timestamp taken once per scenario, so
// both copies get the same literal.
func expandNow(sql string, now time.Time) string {
	return strings.ReplaceAll(sql, "${NOW}", now.UTC().Format("2006-01-02 15:04:05"))
}

func (s Scenario) validate() error {
	switch {
	case s.Name == "":
		return fmt.Errorf("name is missing")
	case !uuidLike.MatchString(s.SyncID):
		return fmt.Errorf("sync_id %q is not a UUID", s.SyncID)
	case strings.TrimSpace(s.SetupSQL) == "":
		return fmt.Errorf("setup_sql is missing (it inserts the sync)")
	}
	for i, step := range s.Before {
		if step.SyncID != "" && !uuidLike.MatchString(step.SyncID) {
			return fmt.Errorf("before[%d].sync_id %q is not a UUID", i, step.SyncID)
		}
	}
	for i, r := range s.EnableBanking {
		if r.Method == "" || !strings.HasPrefix(r.Path, "/") {
			return fmt.Errorf("enable_banking[%d] needs a method and a path starting with /", i)
		}
	}
	for _, column := range s.IgnoreColumns {
		if !strings.Contains(column, ".") {
			return fmt.Errorf("ignore_columns entry %q is not table.column", column)
		}
	}
	return nil
}

func (s Scenario) setupFor(side string, now time.Time) string {
	sql := s.SetupSQL
	if side == goSide && s.GoSetupSQL != "" {
		sql += ";\n" + s.GoSetupSQL
	}
	return expandNow(sql, now)
}

// requestBody is a canned body as sent: JSON unless it is a string.
func requestBody(body any) (string, error) {
	switch v := body.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encode body: %w", err)
	}
	return string(encoded), nil
}
