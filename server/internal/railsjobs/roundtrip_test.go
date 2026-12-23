package railsjobs

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/shopspring/decimal"
)

// TestEnqueueForRails pushes a job of every argument kind into a real Redis,
// for testdata/roundtrip.rb to load in Rails: wc.sh check-jobs runs both.
// It is skipped unless RAILSJOBS_REDIS_URL is set.
func TestEnqueueForRails(t *testing.T) {
	redisURL := os.Getenv("RAILSJOBS_REDIS_URL")
	if redisURL == "" {
		t.Skip("RAILSJOBS_REDIS_URL is not set")
	}
	client, err := New(redisURL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	family := Record("Family", familyID)
	jobs := []Job{
		{Class: "DataCacheClearJob", Args: []any{family}},
		{Class: "AutoCategorizeJob", Args: []any{family, []string{"95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b"}}},
		{Class: "ExchangeRateBalanceRefreshJob", Args: []any{[]any{Hash{
			{Key: "from", Value: "EUR"}, {Key: "to", Value: "USD"},
			{Key: "date", Value: Date{2026, time.December, 1}},
			{Key: "stored_at", Value: time.Date(2026, 12, 23, 10, 11, 12, 345678000, time.UTC)},
		}}}},
		{Class: "AccountLogoBackfillJob", Args: []any{Kwargs{{Key: "batch_size", Value: 5}}}},
		{Class: "ImportMarketDataJob", Args: valuesArgs()},
		{Class: "AutoMatchTransfersJob", Args: []any{family}, RunAt: time.Now().Add(time.Hour)},
		{Class: "DataCacheClearJob", Args: []any{family}, Locale: "sv", Timezone: "Europe/Stockholm",
			Priority: new(int)},
		{Class: "ImportMarketDataJob", Args: []any{decimal.RequireFromString("0.1"),
			TimeWithZone{time.Date(2026, 6, 1, 12, 0, 0, 0, mustLocation(t, "America/New_York"))}}},
	}
	for _, job := range jobs {
		job.Queue = mustQueue(t, job.Class)
		if _, err := client.Enqueue(context.Background(), job); err != nil {
			t.Fatal(err)
		}
	}
}

func mustLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	location, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return location
}
