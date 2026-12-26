package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/guusli/visst/server/internal/jobqueue"
)

// rowSet is the rows of the changed tables that differ from the snapshot:
// plus holds current rows not in the snapshot, minus snapshot rows no longer
// current, both by table and primary key.
type rowSet struct {
	plus  map[string]map[string]any
	minus map[string]map[string]any
}

func readRowSet(ctx context.Context, pool *pgxpool.Pool, keys map[string][]string) (rowSet, error) {
	set := rowSet{plus: map[string]map[string]any{}, minus: map[string]map[string]any{}}
	rows, err := pool.Query(ctx, `SELECT table_name, change, row_data::text FROM writecompare.changes(writecompare.changed_tables())`)
	if err != nil {
		return set, fmt.Errorf("changes: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, change, data string
		if err := rows.Scan(&table, &change, &data); err != nil {
			return set, err
		}
		value, err := decodeJSON([]byte(data))
		if err != nil {
			return set, err
		}
		row := value.(map[string]any)
		key := table + "[" + rowKey(keys[table], row, data) + "]"
		if change == "+" {
			set.plus[key] = row
		} else {
			set.minus[key] = row
		}
	}
	return set, rows.Err()
}

func rowKey(columns []string, row map[string]any, whole string) string {
	if len(columns) == 0 {
		return whole
	}
	parts := make([]string, len(columns))
	for i, column := range columns {
		parts[i] = fmt.Sprint(row[column])
	}
	return strings.Join(parts, ",")
}

func loadTableKeys(ctx context.Context, pool *pgxpool.Pool) (map[string][]string, error) {
	rows, err := pool.Query(ctx, `SELECT name, primary_key FROM writecompare.wc_tables`)
	if err != nil {
		return nil, fmt.Errorf("table keys: %w", err)
	}
	defer rows.Close()
	keys := map[string][]string{}
	for rows.Next() {
		var name string
		var key []string
		if err := rows.Scan(&name, &key); err != nil {
			return nil, err
		}
		keys[name] = key
	}
	return keys, rows.Err()
}

// rowChange is a row the steps changed: before and after the steps (nil
// when it did not exist).
type rowChange struct {
	key           string
	before, after map[string]any
}

// changesBetween is what the steps changed, from the row sets after the
// setup and after the steps.
func changesBetween(setup, final rowSet) []rowChange {
	keys := map[string]bool{}
	for _, set := range []map[string]map[string]any{setup.plus, setup.minus, final.plus, final.minus} {
		for key := range set {
			keys[key] = true
		}
	}
	var changes []rowChange
	for key := range keys {
		before := currentVersion(setup, key, final.minus[key])
		after := currentVersion(final, key, setup.minus[key])
		if jsonText(before) != jsonText(after) {
			changes = append(changes, rowChange{key: key, before: before, after: after})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].key < changes[j].key })
	return changes
}

// currentVersion is the row at key according to a set: its current version,
// nil when the set has it deleted, else the snapshot's version (nil when the
// snapshot has none).
func currentVersion(set rowSet, key string, snapshot map[string]any) map[string]any {
	if row, ok := set.plus[key]; ok {
		return row
	}
	if _, ok := set.minus[key]; ok {
		return nil
	}
	return snapshot
}

// job is a job either side left: in Sidekiq (Redis) or on Go's queue.
type job struct {
	where      string
	class      string
	queue      string
	arguments  any
	timezone   string
	locale     string
	executions any
	at         *time.Time
	// delay is how long after it was enqueued a retried AutoCategorizeJob
	// is scheduled for, to name its retry_on wait.
	delay *time.Duration
}

func redisJobs(ctx context.Context, rdb *redis.Client) ([]job, map[string]string, error) {
	keys, err := rdb.Keys(ctx, "*").Result()
	if err != nil {
		return nil, nil, err
	}
	sort.Strings(keys)
	var jobs []job
	other := map[string]string{}
	for _, key := range keys {
		switch {
		case key == "queues":
		case strings.HasPrefix(key, "rails-settings-cached/"):
			// rails-settings' read cache, filled when the Rails side reads a
			// setting; not an effect of the sync.
		case strings.HasPrefix(key, "queue:"):
			items, err := rdb.LRange(ctx, key, 0, -1).Result()
			if err != nil {
				return nil, nil, err
			}
			for _, item := range items {
				parsed, err := sidekiqJob(item, "sidekiq "+key, nil)
				if err != nil {
					return nil, nil, err
				}
				jobs = append(jobs, parsed)
			}
		case key == "schedule" || key == "retry" || key == "dead":
			entries, err := rdb.ZRangeWithScores(ctx, key, 0, -1).Result()
			if err != nil {
				return nil, nil, err
			}
			for _, entry := range entries {
				at := time.Unix(0, int64(entry.Score*1e9)).UTC()
				parsed, err := sidekiqJob(entry.Member.(string), "sidekiq "+key, &at)
				if err != nil {
					return nil, nil, err
				}
				jobs = append(jobs, parsed)
			}
		default:
			kind, err := rdb.Type(ctx, key).Result()
			if err != nil {
				return nil, nil, err
			}
			value := kind
			if kind == "string" {
				text, err := rdb.Get(ctx, key).Result()
				if err != nil {
					return nil, nil, err
				}
				value += " " + text
			}
			if ttl, err := rdb.TTL(ctx, key).Result(); err == nil && ttl > 0 {
				value += " (expires)"
			}
			other[key] = value
		}
	}
	return jobs, other, nil
}

func sidekiqJob(raw, where string, at *time.Time) (job, error) {
	value, err := decodeJSON([]byte(raw))
	if err != nil {
		return job{}, err
	}
	payload := value.(map[string]any)
	data := payload["args"].([]any)[0].(map[string]any)
	parsed := job{
		where: where, class: fmt.Sprint(data["job_class"]), queue: fmt.Sprint(data["queue_name"]),
		arguments: data["arguments"], timezone: fmt.Sprint(data["timezone"]), locale: fmt.Sprint(data["locale"]),
		executions: data["executions"], at: at,
	}
	if parsed.class == jobqueue.AutoCategorizeJobClass {
		scheduled, err1 := time.Parse(time.RFC3339Nano, fmt.Sprint(data["scheduled_at"]))
		enqueued, err2 := time.Parse(time.RFC3339Nano, fmt.Sprint(data["enqueued_at"]))
		if err1 == nil && err2 == nil {
			delay := scheduled.Sub(enqueued)
			parsed.delay = &delay
		}
	}
	return parsed, nil
}

func goQueueJobs(ctx context.Context, pool *pgxpool.Pool) ([]job, error) {
	rows, err := jobqueue.List(ctx, pool)
	if err != nil {
		return nil, err
	}
	delays := map[int64]time.Duration{}
	delayRows, err := pool.Query(ctx, `SELECT id, EXTRACT(EPOCH FROM scheduled_at - updated_at)::float8 FROM go_jobs.jobs
		WHERE class = $1 AND scheduled_at IS NOT NULL`, jobqueue.AutoCategorizeJobClass)
	if err != nil {
		return nil, err
	}
	for delayRows.Next() {
		var id int64
		var seconds float64
		if err := delayRows.Scan(&id, &seconds); err != nil {
			delayRows.Close()
			return nil, err
		}
		delays[id] = time.Duration(seconds * float64(time.Second))
	}
	delayRows.Close()
	var jobs []job
	for _, row := range rows {
		arguments, err := activeJobArguments(row)
		if err != nil {
			return nil, err
		}
		at := row.ScheduledAt
		where := "go queue"
		if row.Status == "dead" {
			where = "go dead"
		}
		jobs = append(jobs, job{
			where: where, class: row.Class, queue: row.Queue, arguments: arguments, timezone: row.Timezone,
			locale: row.Locale, executions: json.Number(fmt.Sprint(row.Executions)), at: at,
		})
		if delay, ok := delays[row.ID]; ok {
			jobs[len(jobs)-1].delay = &delay
		}
	}
	return jobs, nil
}

// activeJobArguments is a Go job's arguments as Active Job serializes them.
func activeJobArguments(row *jobqueue.Job) (any, error) {
	arguments, err := jobqueue.ActiveJobArguments(row)
	if err != nil {
		return nil, err
	}
	return decodeJSON(arguments)
}

func decodeJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func jsonText(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(data)
}
