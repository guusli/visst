package main

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

var (
	uuidPattern       = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	timestampPattern  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2}| UTC)?$`)
	embeddedTimestamp = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:\d{2})`)
	timestampLayouts  = []string{
		"2006-01-02T15:04:05.999999999Z07:00",
		"2006-01-02T15:04:05.999999999",
		"2006-01-02 15:04:05.999999999",
	}
	// Delays a run schedules jobs with: SyncJob's ConcurrentSyncError retry
	// (30 s plus up to 15% jitter), AutoMatchTransfersJob (1 min).
	knownDelays = []time.Duration{30 * time.Second, time.Minute}
)

// retryWait names a wait: :polynomially_longer delay by its executions:
// executions**4 + 2 seconds plus up to 15% of executions**4.
func retryWait(delay *time.Duration) (string, bool) {
	if delay == nil {
		return "", false
	}
	for n := 1; n <= 25; n++ {
		power := float64(n * n * n * n)
		low := time.Duration((power+2)*float64(time.Second)) - time.Second
		high := time.Duration((power*1.15+2)*float64(time.Second)) + time.Second
		if *delay >= low && *delay <= high {
			return fmt.Sprintf("<retry wait %d>", n), true
		}
	}
	return "", false
}

// normalizer names what is random or depends on the moment, as
// writecompare does: new UUIDs become <uuid:N> in the order met, times
// within the steps <now>, a time a known delay after them <now+DELAY>.
type normalizer struct {
	known      map[string]bool
	names      map[string]string
	start, end time.Time
	slack      time.Duration
	// refs name a new row's UUID by its masked content, so rows that only
	// differ in the rows they point at still sort alike on both sides.
	refs map[string]string
}

func (n *normalizer) value(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[n.uuids(key)] = n.value(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = n.value(item)
		}
		return out
	case json.Number:
		if d, err := decimal.NewFromString(string(v)); err == nil {
			return json.Number(d.String())
		}
		return v
	case string:
		if label, ok := n.timestamp(v); ok {
			return label
		}
		return n.uuids(n.embeddedTimestamps(v))
	}
	return v
}

// embeddedTimestamps labels the ISO 8601 times inside a longer string (the
// JSON text of syncs.sync_stats).
func (n *normalizer) embeddedTimestamps(s string) string {
	if len(s) < 25 {
		return s
	}
	return embeddedTimestamp.ReplaceAllStringFunc(s, func(match string) string {
		if label, ok := n.timestamp(match); ok {
			return label
		}
		return match
	})
}

func (n *normalizer) uuids(s string) string {
	return uuidPattern.ReplaceAllStringFunc(s, func(id string) string {
		id = strings.ToLower(id)
		if n.known[id] {
			return id
		}
		name, ok := n.names[id]
		if !ok {
			name = fmt.Sprintf("<uuid:%d>", len(n.names)+1)
			n.names[id] = name
		}
		return name
	})
}

func (n *normalizer) timestamp(s string) (string, bool) {
	if !timestampPattern.MatchString(s) {
		return "", false
	}
	for _, layout := range timestampLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return n.instant(t), true
		}
	}
	return "", false
}

func (n *normalizer) instant(t time.Time) string {
	if !t.Before(n.start.Add(-n.slack)) && !t.After(n.end.Add(n.slack)) {
		return "<now>"
	}
	for _, delay := range knownDelays {
		latest := n.end.Add(delay + time.Duration(float64(delay)*0.15) + n.slack)
		if !t.Before(n.start.Add(delay-n.slack)) && !t.After(latest) {
			return fmt.Sprintf("<now+%s>", delay)
		}
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// masked is a value with new UUIDs and the moment blanked, to order rows
// and jobs alike on both sides before UUIDs are named.
func (n *normalizer) masked(v any) string {
	return jsonText(n.mask(v))
}

func (n *normalizer) mask(v any) any {
	switch v := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for key, item := range v {
			out[key] = n.mask(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = n.mask(item)
		}
		return out
	case string:
		if timestampPattern.MatchString(v) {
			return "<t>"
		}
		// Timestamps inside a string (sync_stats' window) differ by when
		// each side ran, so they do not order rows either.
		v = embeddedTimestamp.ReplaceAllString(v, "<t>")
		return uuidPattern.ReplaceAllStringFunc(v, func(id string) string {
			if n.known[strings.ToLower(id)] {
				return id
			}
			if ref, ok := n.refs[strings.ToLower(id)]; ok {
				return "<uuid:" + ref + ">"
			}
			return "<uuid>"
		})
	}
	return v
}

// effects are a side's lines: path → value.
type effects map[string]string

func buildEffects(changes []rowChange, jobs []job, otherKeys map[string]string, n *normalizer) effects {
	e := effects{}
	// Two passes, each from this side alone: the second names a row also by
	// the rows it points at (a child sync by its parent).
	n.refs = nil
	n.refs = rowRefs(changes, n)
	n.refs = rowRefs(changes, n)
	sort.SliceStable(changes, func(i, j int) bool {
		ti, tj := tableOf(changes[i].key), tableOf(changes[j].key)
		if ti != tj {
			return ti < tj
		}
		return n.masked(changes[i].after)+n.masked(changes[i].before) < n.masked(changes[j].after)+n.masked(changes[j].before)
	})
	for _, change := range changes {
		addChange(e, change, n)
	}
	lines := make([]string, len(jobs))
	sort.SliceStable(jobs, func(i, j int) bool { return jobSortKey(jobs[i], n) < jobSortKey(jobs[j], n) })
	for i, j := range jobs {
		at := "now"
		if j.at != nil {
			at = n.instant(*j.at)
		}
		if label, ok := retryWait(j.delay); ok {
			at = label
		}
		if strings.Contains(j.where, "dead") {
			at = "dead"
		}
		lines[i] = fmt.Sprintf("%s queue=%s args=%s timezone=%s locale=%s executions=%v at=%s",
			j.class, j.queue, jsonText(n.value(j.arguments)), j.timezone, j.locale, j.executions, at)
	}
	sort.Strings(lines)
	for i, line := range lines {
		e[fmt.Sprintf("job[%d]", i)] = line
	}
	for key, value := range otherKeys {
		e["redis "+n.uuids(key)] = value
	}
	return e
}

// rowRefs names each new row's id by a digest of its masked content.
func rowRefs(changes []rowChange, n *normalizer) map[string]string {
	refs := map[string]string{}
	for _, change := range changes {
		if change.before != nil || change.after == nil {
			continue
		}
		table := tableOf(change.key)
		id := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(change.key, table+"["), "]"))
		if !uuidPattern.MatchString(id) || n.known[id] {
			continue
		}
		sum := sha1.Sum([]byte(table + n.masked(change.after)))
		refs[id] = hex.EncodeToString(sum[:6])
	}
	return refs
}

func jobSortKey(j job, n *normalizer) string {
	return j.class + n.masked(j.arguments)
}

func tableOf(key string) string {
	table, _, _ := strings.Cut(key, "[")
	return table
}

func addChange(e effects, change rowChange, n *normalizer) {
	table := tableOf(change.key)
	key := n.uuids(strings.TrimSuffix(strings.TrimPrefix(change.key, table+"["), "]"))
	prefix := "db " + table + "[" + key + "]"
	switch {
	case change.before == nil:
		e[prefix] = "inserted"
		for _, column := range sortedKeys(change.after) {
			e[prefix+"."+column] = jsonText(n.value(change.after[column]))
		}
	case change.after == nil:
		e[prefix] = "deleted"
	default:
		for _, column := range sortedKeys(change.after) {
			before, after := jsonText(n.value(change.before[column])), jsonText(n.value(change.after[column]))
			if jsonText(change.before[column]) != jsonText(change.after[column]) {
				e[prefix+"."+column] = before + " → " + after
			}
		}
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

type difference struct {
	path        string
	rails, gogo string
}

func compare(rails, other effects) []difference {
	paths := map[string]bool{}
	for path := range rails {
		paths[path] = true
	}
	for path := range other {
		paths[path] = true
	}
	var diffs []difference
	for path := range paths {
		r, rok := rails[path]
		g, gok := other[path]
		if !rok {
			r = "(missing)"
		}
		if !gok {
			g = "(missing)"
		}
		if r != g {
			diffs = append(diffs, difference{path: path, rails: r, gogo: g})
		}
	}
	sort.Slice(diffs, func(i, j int) bool { return diffs[i].path < diffs[j].path })
	return diffs
}
