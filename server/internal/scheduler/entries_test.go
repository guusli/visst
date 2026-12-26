package scheduler_test

import (
	"testing"
	"time"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/scheduler"
)

func ptr(s string) *string { return &s }

func entry(t *testing.T, settings scheduler.Settings, name string) (scheduler.Entry, bool) {
	t.Helper()
	entries, err := scheduler.Entries(settings, api.ScheduleZoneName)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return scheduler.Entry{}, false
}

func previous(t *testing.T, e scheduler.Entry, now string) string {
	t.Helper()
	at, err := time.Parse(time.RFC3339, now)
	if err != nil {
		t.Fatal(err)
	}
	tick, err := e.Cron.Previous(at)
	if err != nil {
		t.Fatal(err)
	}
	return tick.Format(time.RFC3339)
}

func TestStaticEntriesAreScheduleYML(t *testing.T) {
	entries, err := scheduler.Entries(scheduler.Settings{}, api.ScheduleZoneName)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"clean_syncs": "0 * * * *", "sync_scheduled_items": "*/15 * * * *", "clean_data": "0 3 * * *",
		"clean_debug_log_entries": "30 3 * * *", "clean_sessions": "15 4 * * *",
	}
	if len(entries) != len(want) {
		t.Fatalf("%d entries with both schedules off", len(entries))
	}
	for _, e := range entries {
		if want[e.Name] != e.Cron.String() || e.Queue != "scheduled" {
			t.Errorf("%s: %s on %s", e.Name, e.Cron, e.Queue)
		}
	}
}

// AutoSyncScheduler: the cron line carries the zone, so the local time
// holds across daylight saving changes.
func TestAutoSyncKeepsLocalTimeAcrossDST(t *testing.T) {
	e, ok := entry(t, scheduler.Settings{AutoSyncEnabled: true, AutoSyncTime: ptr("06:30"), AutoSyncTimezone: ptr("Europe/London")}, scheduler.AutoSyncName)
	if !ok || e.Class != "SyncAllJob" || !e.UniqueUntilExecuted {
		t.Fatalf("entry %+v", e)
	}
	for now, want := range map[string]string{
		"2026-03-28T12:00:00Z": "2026-03-28T06:30:00Z", // GMT
		"2026-03-29T12:00:00Z": "2026-03-29T05:30:00Z", // BST from 01:00 UTC that day
		"2026-10-25T12:00:00Z": "2026-10-25T06:30:00Z", // GMT again
		"2026-10-24T05:00:00Z": "2026-10-23T05:30:00Z",
	} {
		if got := previous(t, e, now); got != want {
			t.Errorf("at %s: %s, want %s", now, got, want)
		}
	}
}

func TestAutoSyncTimeAndZoneAsCronSchedulerReadsThem(t *testing.T) {
	for _, c := range []struct {
		time, zone *string
		cron       string
	}{
		{ptr("02:22"), ptr("UTC"), "22 2 * * * Etc/UTC"},
		{nil, nil, "22 2 * * * Etc/UTC"},
		{ptr("7:05"), ptr("Stockholm"), "5 7 * * * Europe/Stockholm"},
		{ptr(" 23:59 "), ptr("America/New_York"), "59 23 * * * America/New_York"},
		{ptr("24:00"), ptr("UTC"), "22 2 * * * Etc/UTC"},
		{ptr("12:5"), ptr("UTC"), "22 2 * * * Etc/UTC"},
		{ptr(""), ptr("UTC"), "22 2 * * * Etc/UTC"},
		{ptr("10:00"), ptr("Mars/Olympus"), "0 10 * * * Etc/UTC"},
		{ptr("10:00"), ptr(""), "0 10 * * * Etc/UTC"},
	} {
		e, ok := entry(t, scheduler.Settings{AutoSyncEnabled: true, AutoSyncTime: c.time, AutoSyncTimezone: c.zone}, scheduler.AutoSyncName)
		if !ok || e.Cron.String() != c.cron {
			t.Errorf("time %v zone %v: %q, want %q", deref(c.time), deref(c.zone), e.Cron, c.cron)
		}
	}
}

// A changed auto_sync_time is read on the next poll: the latest tick is
// the new time's.
func TestAutoSyncTimeChange(t *testing.T) {
	now := "2026-12-26T10:05:00Z"
	before, _ := entry(t, scheduler.Settings{AutoSyncEnabled: true, AutoSyncTime: ptr("02:22"), AutoSyncTimezone: ptr("UTC")}, scheduler.AutoSyncName)
	after, _ := entry(t, scheduler.Settings{AutoSyncEnabled: true, AutoSyncTime: ptr("10:00"), AutoSyncTimezone: ptr("UTC")}, scheduler.AutoSyncName)
	if got := previous(t, before, now); got != "2026-12-26T02:22:00Z" {
		t.Errorf("before: %s", got)
	}
	if got := previous(t, after, now); got != "2026-12-26T10:00:00Z" {
		t.Errorf("after: %s", got)
	}
}

func TestDisabledSchedulesHaveNoEntry(t *testing.T) {
	if _, ok := entry(t, scheduler.Settings{MarketDataSyncEnabled: true}, scheduler.AutoSyncName); ok {
		t.Error("auto sync scheduled while disabled")
	}
	if _, ok := entry(t, scheduler.Settings{AutoSyncEnabled: true}, scheduler.MarketDataName); ok {
		t.Error("market data scheduled while disabled")
	}
}

// MarketDataScheduler: weekdays only, in the zone.
func TestMarketDataOnWeekdays(t *testing.T) {
	e, ok := entry(t, scheduler.Settings{MarketDataSyncEnabled: true, MarketDataSyncTime: ptr("22:00"), MarketDataSyncTimezone: ptr("America/New_York")}, scheduler.MarketDataName)
	if !ok || e.Class != "ImportMarketDataJob" || e.Cron.String() != "0 22 * * 1-5 America/New_York" || len(e.Args) != 1 {
		t.Fatalf("entry %+v", e)
	}
	// Sunday 2026-12-27 18:00 in New York: the last tick is Friday 22:00 EST.
	if got := previous(t, e, "2026-12-27T23:00:00Z"); got != "2026-12-26T03:00:00Z" {
		t.Errorf("got %s", got)
	}
}

func TestGracePeriodFromEnv(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"": 600 * time.Second, "900": 900 * time.Second, "0": 600 * time.Second, "-5": 600 * time.Second,
		"abc": 600 * time.Second, "0x10": 16 * time.Second, "1_000": 1000 * time.Second,
	} {
		if got := scheduler.GracePeriodFromEnv(value); got != want {
			t.Errorf("%q: %s, want %s", value, got, want)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}
