package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/railscompat"
)

var (
	uuidPattern      = regexp.MustCompile(`(?i)[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	bcryptPattern    = regexp.MustCompile(`^\$2[abxy]\$\d{2}\$[./A-Za-z0-9]{53}$`)
	timestampPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}(\.\d+)?(Z|[+-]\d{2}:?\d{2}| UTC)?$`)
)

var timestampLayouts = []string{
	"2006-01-02T15:04:05.999999999Z07:00",
	"2006-01-02T15:04:05.999999999Z0700",
	"2006-01-02 15:04:05.999999999Z07:00",
	"2006-01-02 15:04:05.999999999 UTC",
	"2006-01-02T15:04:05.999999999",
	"2006-01-02 15:04:05.999999999",
}

// normalizer rewrites one side's effects so that what is random or depends
// on the moment matches across sides:
//
//   - a UUID that did not exist before the request becomes <uuid:N>,
//     numbered in the order the effects are walked (database rows, then
//     jobs, then the response), so the same new record gets the same name
//     wherever it shows up;
//   - a timestamp within the request (plus slack) becomes <now>; a later one
//     with a fraction of a second, written by the request (a changed column
//     or a job), becomes <now+DURATION> measured from when the request was
//     sent, and the response gets the same label for the same instant;
//   - an Active Record encrypted value becomes its plaintext, marked with
//     the mode it was encrypted in, since random IVs differ on every write;
//   - numbers compare by value (Ruby 10.0 equals 10).
type normalizer struct {
	known     map[string]bool
	names     map[string]string
	start     time.Time
	end       time.Time
	slack     time.Duration
	decryptor *railscompat.Decryptor
	relative  map[int64]string
	passwords []string
}

func newNormalizer(known map[string]bool, res response, slack time.Duration, decryptor *railscompat.Decryptor) *normalizer {
	return &normalizer{
		known: known, names: map[string]string{}, start: res.started, end: res.ended,
		slack: slack, decryptor: decryptor, relative: map[int64]string{},
	}
}

// value normalizes a decoded JSON value. written says it was written by the
// request (an inserted row, a changed column, a job), so a future timestamp
// in it is taken as computed from now.
func (n *normalizer) value(v any, written bool) any {
	switch v := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for _, key := range sortedKeys(v) {
			out[n.uuids(key)] = n.value(v[key], written)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = n.value(item, written)
		}
		return out
	case json.Number:
		return canonicalNumber(v)
	case string:
		return n.text(v, written)
	}
	return v
}

func (n *normalizer) text(s string, written bool) string {
	if strings.HasPrefix(s, `{"p":`) {
		plain, deterministic, encoding, err := n.decryptor.DecryptDetails(s)
		if err == nil && plain != s {
			mode := "random"
			if deterministic {
				mode = "deterministic"
			}
			if encoding != "" {
				mode += " " + encoding
			}
			return fmt.Sprintf("<encrypted %s: %s>", mode, n.text(plain, written))
		}
	}
	if bcryptPattern.MatchString(s) {
		return n.bcrypt(s)
	}
	if label, ok := n.timestamp(s, written); ok {
		return label
	}
	return n.uuids(s)
}

// bcrypt names a has_secure_password digest by its version, cost and the
// case's password it matches, since its salt is random.
func (n *normalizer) bcrypt(digest string) string {
	prefix := digest[:7]
	for _, password := range n.passwords {
		if bcrypt.CompareHashAndPassword([]byte(digest), []byte(password)) == nil {
			return fmt.Sprintf("<bcrypt %s of %q>", prefix, password)
		}
	}
	return fmt.Sprintf("<bcrypt %s of an unknown password>", prefix)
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

func (n *normalizer) timestamp(s string, written bool) (string, bool) {
	if !timestampPattern.MatchString(s) {
		return "", false
	}
	t, ok := parseTimestamp(s)
	if !ok {
		return "", false
	}
	return n.instant(t, written)
}

func (n *normalizer) instant(t time.Time, written bool) (string, bool) {
	if !t.Before(n.start.Add(-n.slack)) && !t.After(n.end.Add(n.slack)) {
		return "<now>", true
	}
	if label, ok := n.relative[t.UnixMilli()]; ok {
		return label, true
	}
	if written && t.After(n.end) && t.Before(n.end.Add(400*24*time.Hour)) && t.Nanosecond() != 0 {
		label := fmt.Sprintf("<now+%s>", t.Sub(n.start).Truncate(time.Second))
		n.relative[t.UnixMilli()] = label
		return label, true
	}
	return "", false
}

func parseTimestamp(s string) (time.Time, bool) {
	for _, layout := range timestampLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

func canonicalNumber(n json.Number) any {
	d, err := decimal.NewFromString(string(n))
	if err != nil {
		return string(n)
	}
	return json.Number(d.String())
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// maskedText is a value as JSON with every new UUID blanked, to order
// inserted rows the same way on both sides before naming their UUIDs.
func (n *normalizer) maskedText(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return uuidPattern.ReplaceAllStringFunc(string(data), func(id string) string {
		if n.known[strings.ToLower(id)] {
			return id
		}
		return "<uuid>"
	})
}
