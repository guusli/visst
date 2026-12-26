package jobqueue

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/guusli/visst/server/internal/railsjobs"
)

func TestImportMarketDataFromRails(t *testing.T) {
	for name, tc := range map[string]struct {
		args []any
		want ImportMarketDataJobArgs
	}{
		"sidekiq-cron's string keys": {
			args: []any{railsjobs.Hash{{Key: "mode", Value: "snapshot", StringKey: true}, {Key: "clear_cache", Value: true, StringKey: true}}},
			want: ImportMarketDataJobArgs{Mode: "snapshot", ClearCache: true},
		},
		"symbol keys and a symbol mode": {
			args: []any{railsjobs.Hash{{Key: "mode", Value: railsjobs.Symbol("full")}}},
			want: ImportMarketDataJobArgs{Mode: "full"},
		},
		"empty options default to full": {
			args: []any{railsjobs.Hash{}},
			want: ImportMarketDataJobArgs{Mode: "full"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := ArgsFromRails(ImportMarketDataJobClass, tc.args)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
	if _, err := ArgsFromRails(ImportMarketDataJobClass, []any{"full"}); err == nil {
		t.Fatal("a String argument was accepted")
	}
}

func TestBalanceRefreshArgsRoundTrip(t *testing.T) {
	stored := json.RawMessage(`{"rates":[` +
		`{"from":"EUR","to":"USD","date":"2026-12-21","stored_at":"2026-12-22T10:11:12.123456789Z","time_zone":"Pacific/Kiritimati"},` +
		`{"from":"USD","to":"EUR","date":"2026-12-20","stored_at":"2026-12-22T10:11:12Z","time_zone":"UTC"}]}`)
	railsArgs, err := balanceRefreshRailsArgs(stored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ArgsFromRails(ExchangeRateBalanceRefreshJobClass, railsArgs)
	if err != nil {
		t.Fatal(err)
	}
	var want ExchangeRateBalanceRefreshJobArgs
	if err := json.Unmarshal(stored, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}
