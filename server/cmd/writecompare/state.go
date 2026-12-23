package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// rowChange is a row the request inserted (before nil), deleted (after nil)
// or updated, found by comparing the table with its snapshot.
type rowChange struct {
	table  string
	key    string
	before map[string]any
	after  map[string]any
}

type sequenceValue struct {
	lastValue int64
	isCalled  bool
}

type dbState struct {
	changes   []rowChange
	sequences map[string]sequenceValue
}

// tableKeys are the primary key columns of each table, from the snapshot.
type tableKeys map[string][]string

func loadTableKeys(ctx context.Context, s *side) (tableKeys, error) {
	rows, err := s.db.Query(ctx, `SELECT name, primary_key FROM writecompare.wc_tables`)
	if err != nil {
		return nil, fmt.Errorf("%s table keys: %w", s.name, err)
	}
	defer rows.Close()
	keys := tableKeys{}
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

func (s *side) dbState(ctx context.Context, keys tableKeys) (dbState, error) {
	changes, err := s.rowChanges(ctx, keys)
	if err != nil {
		return dbState{}, err
	}
	sequences, err := s.sequenceValues(ctx)
	if err != nil {
		return dbState{}, err
	}
	return dbState{changes: changes, sequences: sequences}, nil
}

func (s *side) rowChanges(ctx context.Context, keys tableKeys) ([]rowChange, error) {
	rows, err := s.db.Query(ctx,
		`SELECT table_name, change, row_data::text FROM writecompare.changes(writecompare.changed_tables())`)
	if err != nil {
		return nil, fmt.Errorf("%s changes: %w", s.name, err)
	}
	defer rows.Close()
	byKey := map[string]*rowChange{}
	var order []string
	for rows.Next() {
		var table, change, data string
		if err := rows.Scan(&table, &change, &data); err != nil {
			return nil, err
		}
		row, err := decodeJSON([]byte(data))
		if err != nil {
			return nil, fmt.Errorf("%s %s row: %w", s.name, table, err)
		}
		values := row.(map[string]any)
		id := table + "\x00" + rowKey(keys[table], values, data)
		entry, ok := byKey[id]
		if !ok {
			entry = &rowChange{table: table, key: rowKey(keys[table], values, data)}
			byKey[id] = entry
			order = append(order, id)
		}
		if change == "+" {
			entry.after = values
		} else {
			entry.before = values
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s changes: %w", s.name, err)
	}
	changes := make([]rowChange, len(order))
	for i, id := range order {
		changes[i] = *byKey[id]
	}
	return changes, nil
}

// rowKey is the primary key as text, or the whole row for a table without one.
func rowKey(columns []string, values map[string]any, whole string) string {
	if len(columns) == 0 {
		return whole
	}
	parts := make([]string, len(columns))
	for i, column := range columns {
		parts[i] = fmt.Sprint(values[column])
	}
	return strings.Join(parts, ",")
}

func (s *side) sequenceValues(ctx context.Context) (map[string]sequenceValue, error) {
	rows, err := s.db.Query(ctx, `SELECT name, last_value, is_called FROM writecompare.sequence_values()`)
	if err != nil {
		return nil, fmt.Errorf("%s sequences: %w", s.name, err)
	}
	defer rows.Close()
	values := map[string]sequenceValue{}
	for rows.Next() {
		var name string
		var value sequenceValue
		if err := rows.Scan(&name, &value.lastValue, &value.isCalled); err != nil {
			return nil, err
		}
		values[name] = value
	}
	return values, rows.Err()
}

// redisState is what the request left in its Redis DB: Sidekiq's queues and
// sorted sets, Rails.cache entries, and any other key.
type redisState struct {
	queues     []string
	queueJobs  map[string][]any
	sortedSets map[string][]scheduledJob
	cacheKeys  []string
	otherKeys  map[string]string
}

type scheduledJob struct {
	at  time.Time
	job any
}

var sidekiqSortedSets = map[string]bool{"schedule": true, "retry": true, "dead": true}

// railsCacheMarker starts every value Rails.cache (7.1+ format) writes.
const railsCacheMarker = "\x00\x11"

func (s *side) redisState(ctx context.Context) (redisState, error) {
	state := redisState{queueJobs: map[string][]any{}, sortedSets: map[string][]scheduledJob{}, otherKeys: map[string]string{}}
	keys, err := s.redis.Keys(ctx, "*").Result()
	if err != nil {
		return state, fmt.Errorf("%s Redis keys: %w", s.name, err)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := s.readRedisKey(ctx, key, &state); err != nil {
			return state, fmt.Errorf("%s Redis %s: %w", s.name, key, err)
		}
	}
	return state, nil
}

func (s *side) readRedisKey(ctx context.Context, key string, state *redisState) error {
	switch {
	case key == "queues":
		members, err := s.redis.SMembers(ctx, key).Result()
		sort.Strings(members)
		state.queues = members
		return err
	case strings.HasPrefix(key, "queue:"):
		return s.readQueue(ctx, key, state)
	case sidekiqSortedSets[key]:
		return s.readSortedSet(ctx, key, state)
	}
	return s.readOtherKey(ctx, key, state)
}

func (s *side) readQueue(ctx context.Context, key string, state *redisState) error {
	items, err := s.redis.LRange(ctx, key, 0, -1).Result()
	if err != nil {
		return err
	}
	jobs := make([]any, len(items))
	for i, item := range items {
		if jobs[i], err = decodeJSON([]byte(item)); err != nil {
			return fmt.Errorf("job JSON: %w", err)
		}
	}
	state.queueJobs[strings.TrimPrefix(key, "queue:")] = jobs
	return nil
}

func (s *side) readSortedSet(ctx context.Context, key string, state *redisState) error {
	entries, err := s.redis.ZRangeWithScores(ctx, key, 0, -1).Result()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		job, err := decodeJSON([]byte(entry.Member.(string)))
		if err != nil {
			return fmt.Errorf("job JSON: %w", err)
		}
		at := time.Unix(0, int64(entry.Score*1e9)).UTC()
		state.sortedSets[key] = append(state.sortedSets[key], scheduledJob{at: at, job: job})
	}
	return nil
}

func (s *side) readOtherKey(ctx context.Context, key string, state *redisState) error {
	kind, err := s.redis.Type(ctx, key).Result()
	if err != nil {
		return err
	}
	var value string
	switch kind {
	case "string":
		value, err = s.redis.Get(ctx, key).Result()
		if strings.HasPrefix(value, railsCacheMarker) {
			state.cacheKeys = append(state.cacheKeys, key)
			return err
		}
	case "hash":
		value, err = redisText(s.redis.HGetAll(ctx, key).Result())
	case "set":
		value, err = redisText(s.redis.SMembers(ctx, key).Result())
	case "list":
		value, err = redisText(s.redis.LRange(ctx, key, 0, -1).Result())
	case "zset":
		value, err = redisText(s.redis.ZRangeWithScores(ctx, key, 0, -1).Result())
	default:
		value = "(" + kind + ")"
	}
	if err != nil {
		return err
	}
	ttl, err := s.redis.TTL(ctx, key).Result()
	if err != nil {
		return err
	}
	if ttl > 0 {
		value += " (expires)"
	}
	state.otherKeys[key] = kind + " " + value
	return nil
}

func redisText[T any](value T, err error) (string, error) {
	if err != nil {
		return "", err
	}
	if set, ok := any(value).([]string); ok {
		sort.Strings(set)
	}
	return fmt.Sprint(value), nil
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
