package jobqueue

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/exchangerates"
)

func TestBalanceRefreshArgsRoundTrip(t *testing.T) {
	zone, err := time.LoadLocation("Pacific/Kiritimati")
	if err != nil {
		t.Fatal(err)
	}
	date, err := balance.ParseDate("2026-12-21")
	if err != nil {
		t.Fatal(err)
	}
	rates := []exchangerates.StoredRate{
		{From: "EUR", To: "USD", Date: date, StoredAt: time.Date(2026, 12, 22, 10, 11, 12, 123456789, time.UTC), Zone: zone},
		{From: "USD", To: "EUR", Date: date, StoredAt: time.Date(2026, 12, 22, 10, 11, 12, 0, time.UTC), Zone: time.UTC},
	}
	stored, err := json.Marshal(storedRateArgs(rates))
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeStoredRates(stored)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, rates) {
		t.Fatalf("got %+v\nwant %+v", got, rates)
	}
}
