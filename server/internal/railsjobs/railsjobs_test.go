package railsjobs

import (
	"bufio"
	"context"
	"encoding/json"
	"math"
	"math/big"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/shopspring/decimal"
)

// captured is one line of testdata/captured.jsonl, written by
// testdata/capture.rb from what Rails pushed to Sidekiq.
type captured struct {
	Name          string   `json:"name"`
	Queue         string   `json:"queue"`
	ScheduleScore *float64 `json:"schedule_score"`
	Payload       string   `json:"payload"`
}

// capturedStamps are the parts of a captured payload that are random or
// read from the clock, which the Go client is made to reproduce.
type capturedStamps struct {
	JID        string `json:"jid"`
	CreatedAt  int64  `json:"created_at"`
	EnqueuedAt *int64 `json:"enqueued_at"`
	Args       []struct {
		JobID       string  `json:"job_id"`
		EnqueuedAt  string  `json:"enqueued_at"`
		ScheduledAt *string `json:"scheduled_at"`
	} `json:"args"`
}

const (
	familyID = "0b631e3a-088a-52b3-a227-d61eba1c12fd"
	syncID   = "ac4f4264-a8c6-4d10-8245-b09f6a0040d8"
)

// capturedJobs are the Go equivalents of the perform_later calls in
// testdata/capture.rb. RunAt for set(wait:) comes from the capture.
var capturedJobs = map[string]Job{
	"sync":             {Class: "SyncJob", Args: []any{Record("Sync", syncID)}},
	"sync_kwargs":      {Class: "SyncJob", Args: []any{Record("Sync", syncID), Kwargs{{Key: "balances_only", Value: true}}}},
	"data_cache_clear": {Class: "DataCacheClearJob", Args: []any{Record("Family", familyID)}},
	"data_cache_clear_zone_locale": {
		Class: "DataCacheClearJob", Args: []any{Record("Family", familyID)}, Locale: "sv", Timezone: "Europe/Stockholm",
	},
	"auto_categorize": {
		Class: "AutoCategorizeJob",
		Args:  []any{Record("Family", familyID), []string{"95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b", "861ad33b-5174-50aa-b7a3-762bdbfafb70"}},
	},
	"exchange_rate_refresh": {
		Class: "ExchangeRateBalanceRefreshJob",
		Args: []any{[]any{Hash{
			{Key: "from", Value: "EUR"},
			{Key: "to", Value: "USD"},
			{Key: "date", Value: Date{2026, time.December, 1}},
			{Key: "stored_at", Value: time.Date(2026, 12, 23, 10, 11, 12, 345678000, time.UTC)},
		}}},
	},
	"entry_scheduled_sync": {
		Class: "EntryScheduledSyncJob",
		Args:  []any{"95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b", "720db67d-edd7-5941-9160-d7f03e14fdac"},
		RunAt: time.Date(2027, 1, 10, 0, 5, 0, 0, time.UTC),
	},
	"auto_match_transfers_wait": {Class: "AutoMatchTransfersJob", Args: []any{Record("Family", familyID)}},
	"past_run_at": {
		Class: "AutoMatchTransfersJob", Args: []any{Record("Family", familyID)}, RunAt: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC),
	},
	"account_logo_backfill_kwargs": {Class: "AccountLogoBackfillJob", Args: []any{Kwargs{{Key: "batch_size", Value: 5}}}},
	"values":                       {Class: "ImportMarketDataJob", Args: valuesArgs()},
}

func valuesArgs() []any {
	stockholm, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		panic(err)
	}
	bignum, _ := new(big.Int).SetString("12345678901234567890", 10)
	return []any{
		Hash{
			{Key: "mode", Value: Symbol("full")},
			{Key: "clear_cache", Value: false, StringKey: true},
			{Key: "n", Value: 1.5},
			{Key: "nothing", Value: nil},
		},
		Hash{{Key: "a", Value: 1, StringKey: true}},
		IndifferentHash{{Key: "b", Value: []any{1, "x"}}},
		TimeWithZone{time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)},
		TimeWithZone{time.Date(2026, 12, 23, 10, 0, 0, 0, stockholm)},
		decimal.RequireFromString("12.50"), decimal.RequireFromString("3"), decimal.RequireFromString("-0.001"),
		[]any{Record("Family", familyID), nil, true, 7},
		"<b>&\u00e5\u2028\u0001\t\"\\/",
		Symbol("sym"), 10.0, 1e20, 0.1, 2.5e-7, 1234567.0, 1e15, negativeZero(), bignum,
	}
}

func negativeZero() float64 {
	zero := 0.0
	return -zero
}

func TestPayloadsMatchRails(t *testing.T) {
	for _, c := range readCaptured(t) {
		t.Run(c.Name, func(t *testing.T) {
			job, ok := capturedJobs[c.Name]
			if !ok {
				t.Fatalf("no Go job for captured %q", c.Name)
			}
			stamps := parseStamps(t, c.Payload)
			job.Queue = mustQueue(t, job.Class)
			if job.RunAt.IsZero() && stamps.Args[0].ScheduledAt != nil {
				job.RunAt = parseTime(t, *stamps.Args[0].ScheduledAt)
			}
			client, rdb := clientReplaying(t, stamps)

			if _, err := client.Enqueue(context.Background(), job); err != nil {
				t.Fatal(err)
			}

			got, score := storedPayload(t, rdb, c)
			if got != c.Payload {
				t.Errorf("payload differs\n rails: %s\n    go: %s", c.Payload, got)
			}
			if c.ScheduleScore != nil && score != *c.ScheduleScore {
				t.Errorf("schedule score: rails %v, go %v", *c.ScheduleScore, score)
			}
		})
	}
}

func readCaptured(t *testing.T) []captured {
	t.Helper()
	file, err := os.Open("testdata/captured.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	var all []captured
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 1<<20), 1<<20)
	for scanner.Scan() {
		var c captured
		if err := json.Unmarshal(scanner.Bytes(), &c); err != nil {
			t.Fatal(err)
		}
		all = append(all, c)
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if len(all) == 0 {
		t.Fatal("no captured payloads")
	}
	return all
}

func parseStamps(t *testing.T, payload string) capturedStamps {
	t.Helper()
	var stamps capturedStamps
	if err := json.Unmarshal([]byte(payload), &stamps); err != nil {
		t.Fatal(err)
	}
	return stamps
}

func parseTime(t *testing.T, value string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339Nano, value)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

func mustQueue(t *testing.T, class string) string {
	t.Helper()
	queue, ok := QueueFor(class)
	if !ok {
		t.Fatalf("no queue for %s", class)
	}
	return queue
}

// clientReplaying returns a client on an in-memory Redis whose ids and clock
// give what Rails used for the captured job.
func clientReplaying(t *testing.T, stamps capturedStamps) (*Client, *redis.Client) {
	t.Helper()
	server := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { rdb.Close() })
	client := NewWithRedis(rdb)
	client.newJobID = func() string { return stamps.Args[0].JobID }
	client.newJID = func() string { return stamps.JID }
	pushedAt := time.UnixMilli(stamps.CreatedAt)
	if stamps.EnqueuedAt != nil {
		pushedAt = time.UnixMilli(*stamps.EnqueuedAt)
	}
	clock := []time.Time{parseTime(t, stamps.Args[0].EnqueuedAt), time.UnixMilli(stamps.CreatedAt), pushedAt}
	client.now = func() time.Time {
		next := clock[0]
		clock = clock[1:]
		return next
	}
	return client, rdb
}

func storedPayload(t *testing.T, rdb *redis.Client, c captured) (string, float64) {
	t.Helper()
	ctx := context.Background()
	if c.ScheduleScore != nil {
		entries, err := rdb.ZRangeWithScores(ctx, "schedule", 0, -1).Result()
		if err != nil || len(entries) != 1 {
			t.Fatalf("schedule: %v %v", entries, err)
		}
		return entries[0].Member.(string), entries[0].Score
	}
	queues, err := rdb.SMembers(ctx, "queues").Result()
	if err != nil || len(queues) != 1 || queues[0] != c.Queue {
		t.Fatalf("queues: %v %v, want [%s]", queues, err, c.Queue)
	}
	items, err := rdb.LRange(ctx, "queue:"+c.Queue, 0, -1).Result()
	if err != nil || len(items) != 1 {
		t.Fatalf("queue:%s: %v %v", c.Queue, items, err)
	}
	return items[0], 0
}

func TestRubyJSONFloat(t *testing.T) {
	// JSON.generate in the Rails image (json 2.21.2), by the float's bits.
	cases := map[uint64]string{
		0x416312d000000000: "10000000.0",
		0x42d6bcc41e900000: "100000000000000.0",
		0x430c6bf526340000: "1e+15",
		0x431550f7dca70000: "1.5e+15",
		0x42dc12218377de40: "123456789012345.0",
		0x43118b54f22aeb00: "1.234567890123456e+15",
		0x4340000000000000: "9.007199254740992e+15",
		0x3eb0c6f7a0b5ed8d: "0.000001",
		0x3eb92a737110e454: "0.0000015",
		0x3e7ad7f29abcaf48: "0.0000001",
		0x3e808ffde1023e12: "0.0000001234",
		0x3fd5555555555555: "0.3333333333333333",
		0x41f8d5d42aaaaaaa: "6666666666.666666",
		0xbff8000000000000: "-1.5",
		0xc415af1d78b58c40: "-1e+20",
		0x3df596be5af73d85: "3.14159e-10",
		0x54b249ad2594c37d: "1e+100",
		0x2b2bff2ee48e0530: "1e-100",
		0x7e3cab7bd666f388: "1.2e+300",
		0x3fe0000000000000: "0.5",
		0x0000000000000001: "5e-324",
		0x7fefffffffffffff: "1.7976931348623157e+308",
	}
	for bits, want := range cases {
		value := math.Float64frombits(bits)
		got, err := rubyJSONFloat(value)
		if err != nil || got != want {
			t.Errorf("%v: got %q (%v), want %q", value, got, err, want)
		}
	}
}

func TestReservedHashKeyIsRefused(t *testing.T) {
	_, err := serializeArgument(Hash{{Key: "_aj_globalid", Value: "x", StringKey: true}})
	if err == nil {
		t.Fatal("expected an error for a reserved key")
	}
}

func TestUnsupportedArgumentIsRefused(t *testing.T) {
	if _, err := serializeArgument(struct{}{}); err == nil {
		t.Fatal("expected an error for a struct argument")
	}
}
