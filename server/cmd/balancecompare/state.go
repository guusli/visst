package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The tables the balance step writes, compared row by row; every other
// table either side changed must hold the same rows on both.
var keyedTables = map[string]func(row map[string]any) string{
	"balances": func(row map[string]any) string {
		return fmt.Sprint(row["account_id"], " ", row["date"], " ", row["currency"])
	},
	"accounts":          func(row map[string]any) string { return fmt.Sprint(row["id"]) },
	"debug_log_entries": func(row map[string]any) string { return fmt.Sprint(row["id"]) },
}

type state struct {
	tables  map[string]map[string]map[string]any
	changed []string
	others  map[string][]string
}

type sideState struct {
	before, after state
	started       time.Time
}

func checkSameSnapshot(ctx context.Context, railsPool, goPool *pgxpool.Pool) error {
	var railsDigest, goDigest string
	if err := railsPool.QueryRow(ctx, "SELECT writecompare.snapshot_digest()").Scan(&railsDigest); err != nil {
		return fmt.Errorf("Rails copy has no writecompare snapshot: %w", err)
	}
	if err := goPool.QueryRow(ctx, "SELECT writecompare.snapshot_digest()").Scan(&goDigest); err != nil {
		return fmt.Errorf("Go copy has no writecompare snapshot: %w", err)
	}
	if railsDigest != goDigest {
		return fmt.Errorf("the two copies have different snapshots")
	}
	return nil
}

func capture(ctx context.Context, pool *pgxpool.Pool) (state, error) {
	s := state{tables: map[string]map[string]map[string]any{}, others: map[string][]string{}}
	for table, key := range keyedTables {
		rows, err := jsonRows(ctx, pool, fmt.Sprintf("SELECT to_jsonb(t)::text FROM public.%s t", table))
		if err != nil {
			return s, err
		}
		byKey := map[string]map[string]any{}
		for _, raw := range rows {
			row, err := decodeRow(raw)
			if err != nil {
				return s, err
			}
			byKey[key(row)] = row
		}
		s.tables[table] = byKey
	}
	if err := pool.QueryRow(ctx, "SELECT writecompare.changed_tables()").Scan(&s.changed); err != nil {
		return s, err
	}
	for _, table := range s.changed {
		if _, keyed := keyedTables[table]; keyed {
			continue
		}
		rows, err := jsonRows(ctx, pool, "SELECT change || ' ' || row_data::text FROM writecompare.changes(ARRAY[$1])", table)
		if err != nil {
			return s, err
		}
		sort.Strings(rows)
		s.others[table] = rows
	}
	return s, nil
}

func jsonRows(ctx context.Context, pool *pgxpool.Pool, query string, args ...any) ([]string, error) {
	rows, err := pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		result = append(result, raw)
	}
	return result, rows.Err()
}

func decodeRow(raw string) (map[string]any, error) {
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.UseNumber()
	var row map[string]any
	return row, decoder.Decode(&row)
}

func compareStates(rails, goSide sideState) []string {
	var diffs []string
	if !slices.Equal(rails.after.changed, goSide.after.changed) {
		diffs = append(diffs, fmt.Sprintf("changed tables: Rails %v, Go %v", rails.after.changed, goSide.after.changed))
	}
	for _, table := range sortedKeys(keyedTables) {
		diffs = append(diffs, compareTable(table, rails, goSide)...)
	}
	for _, table := range rails.after.changed {
		if _, keyed := keyedTables[table]; keyed {
			continue
		}
		if !slices.Equal(rails.after.others[table], goSide.after.others[table]) {
			diffs = append(diffs, fmt.Sprintf("%s: rows differ from the snapshot differently\n  Rails: %v\n  Go:    %v",
				table, rails.after.others[table], goSide.after.others[table]))
		}
	}
	return diffs
}

// compareTable compares a keyed table after the runs. Rows that were there
// before keep their id and created_at, or not, alike on both sides;
// timestamps the runs wrote count as "written" when they are not older than
// the side's start. Debug log entries the runs added have random ids, so
// they compare as a multiset without them.
func compareTable(table string, rails, goSide sideState) []string {
	var diffs []string
	railsRows, goRows := rails.after.tables[table], goSide.after.tables[table]
	var railsNew, goNew []string
	for _, key := range unionKeys(railsRows, goRows) {
		railsRow, inRails := railsRows[key]
		goRow, inGo := goRows[key]
		railsOld, existedRails := rails.before.tables[table][key]
		goOld, existedGo := goSide.before.tables[table][key]
		if table == "debug_log_entries" && !existedRails && !existedGo {
			if inRails {
				railsNew = append(railsNew, canonical(normalize(railsRow, railsOld, rails.started, true)))
			}
			if inGo {
				goNew = append(goNew, canonical(normalize(goRow, goOld, goSide.started, true)))
			}
			continue
		}
		switch {
		case inRails && !inGo:
			diffs = append(diffs, fmt.Sprintf("%s %s: only in Rails: %s", table, key, canonical(railsRow)))
		case inGo && !inRails:
			diffs = append(diffs, fmt.Sprintf("%s %s: only in Go: %s", table, key, canonical(goRow)))
		default:
			r := normalize(railsRow, railsOld, rails.started, false)
			g := normalize(goRow, goOld, goSide.started, false)
			if columns := differingColumns(r, g); len(columns) > 0 {
				diffs = append(diffs, fmt.Sprintf("%s %s: %s", table, key, strings.Join(columns, ", ")))
			}
		}
	}
	sort.Strings(railsNew)
	sort.Strings(goNew)
	if !slices.Equal(railsNew, goNew) {
		diffs = append(diffs, fmt.Sprintf("%s added:\n  Rails: %v\n  Go:    %v", table, railsNew, goNew))
	}
	return diffs
}

const clockSlack = 2 * time.Second

func normalize(row, before map[string]any, started time.Time, dropID bool) map[string]any {
	out := map[string]any{}
	for column, value := range row {
		out[column] = value
	}
	if dropID {
		delete(out, "id")
	} else if before != nil {
		out["id"] = stamp(row["id"] == before["id"], "kept id", "new id")
	} else {
		out["id"] = "new id"
	}
	for _, column := range []string{"created_at", "updated_at"} {
		value, ok := row[column].(string)
		if !ok {
			continue
		}
		switch {
		case before != nil && before[column] == value:
			out[column] = "unchanged"
		case written(value, started):
			out[column] = "written by the run"
		}
	}
	return out
}

func stamp(ok bool, yes, no string) string {
	if ok {
		return yes
	}
	return no
}

func written(value string, started time.Time) bool {
	t, err := time.Parse("2006-01-02T15:04:05.999999", value)
	return err == nil && !t.Before(started.UTC().Add(-clockSlack))
}

func differingColumns(rails, goRow map[string]any) []string {
	var columns []string
	for _, column := range unionKeys(rails, goRow) {
		r, g := canonical(rails[column]), canonical(goRow[column])
		if r != g {
			columns = append(columns, fmt.Sprintf("%s Rails %s Go %s", column, r, g))
		}
	}
	return columns
}

func canonical(v any) string {
	var b bytes.Buffer
	encoder := json.NewEncoder(&b)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		return fmt.Sprintf("%v", v)
	}
	return strings.TrimSpace(b.String())
}

func unionKeys[V any](a, b map[string]V) []string {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	return sortedKeys(keys)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
