package api

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestRailsTime(t *testing.T) {
	stamp := time.Date(2026, time.December, 23, 12, 12, 7, 659725000, time.UTC)
	stockholm, _ := time.LoadLocation("Europe/Stockholm")
	london, _ := time.LoadLocation("Europe/London")
	cases := map[*time.Location]string{
		time.UTC:  "2026-12-23T12:12:07.659Z",
		stockholm: "2026-12-23T13:12:07.659+01:00",
		london:    "2026-12-23T12:12:07.659+00:00",
	}
	for location, want := range cases {
		if got := railsTime(stamp, location); got != want {
			t.Errorf("%s: got %s, want %s", location, got, want)
		}
	}
}

func TestRailsBaseURL(t *testing.T) {
	t.Setenv("RAILS_ASSUME_SSL", "false")
	cases := []struct {
		host    string
		headers map[string]string
		want    string
	}{
		{"localhost:3001", nil, "http://localhost:3001"},
		{"example.com:80", nil, "http://example.com"},
		{"go:3001", map[string]string{"X-Forwarded-Host": "a.example, b.example:8443"}, "http://b.example:8443"},
		{"go:3001", map[string]string{"X-Forwarded-Proto": "https", "X-Forwarded-Host": "c.example:443"}, "https://c.example"},
		{"go:3001", map[string]string{"X-Forwarded-Proto": "https, http"}, "http://go:3001"},
		{"go:3001", map[string]string{"X-Forwarded-Proto": "https, bogus"}, "https://go:3001"},
		{"go:80", map[string]string{"X-Forwarded-Ssl": "on"}, "https://go:80"},
		{"go", map[string]string{"X-Forwarded-Scheme": "https"}, "https://go"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/api/v1/family", nil)
		r.Host = c.host
		for name, value := range c.headers {
			r.Header.Set(name, value)
		}
		got, err := railsBaseURL(r)
		if err != nil || got != c.want {
			t.Errorf("%s %v: got %q (%v), want %q", c.host, c.headers, got, err, c.want)
		}
	}
}

func TestRailsBaseURLAssumesSSLUnlessTurnedOff(t *testing.T) {
	r := httptest.NewRequest("GET", "/api/v1/family", nil)
	r.Host = "example.com"
	for value, want := range map[string]string{"true": "https://example.com", "False": "https://example.com", "0": "http://example.com", "": "http://example.com"} {
		t.Setenv("RAILS_ASSUME_SSL", value)
		if got, _ := railsBaseURL(r); got != want {
			t.Errorf("RAILS_ASSUME_SSL=%q: got %s, want %s", value, got, want)
		}
	}
}

func TestEscapePathSegment(t *testing.T) {
	if got := escapePathSegment("ab-12_~.!$:@/?#% é"); got != "ab-12_~.!$:@%2F%3F%23%25%20%C3%A9" {
		t.Errorf("got %s", got)
	}
}

func TestMayAutoSync(t *testing.T) {
	newYork, _ := time.LoadLocation("America/New_York")
	now := time.Date(2026, time.December, 23, 3, 0, 0, 0, time.UTC)
	synced := func(t time.Time) pgtype.Timestamp { return pgtype.Timestamp{Time: t, Valid: true} }
	cases := []struct {
		name            string
		active, onLogin bool
		last            pgtype.Timestamp
		location        *time.Location
		want            bool
	}{
		{"no active accounts", false, true, pgtype.Timestamp{}, time.UTC, false},
		{"auto sync off", true, false, pgtype.Timestamp{}, time.UTC, false},
		{"never synced", true, true, pgtype.Timestamp{}, time.UTC, true},
		{"synced today", true, true, synced(now.Add(-time.Hour)), time.UTC, false},
		{"synced yesterday", true, true, synced(now.Add(-4 * time.Hour)), time.UTC, true},
		{"synced today in the family's zone", true, true, synced(now.Add(-4 * time.Hour)), newYork, false},
	}
	for _, c := range cases {
		if got := needsDailySync(c.active, c.onLogin, c.last, c.location, now); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}

func TestTimezoneListed(t *testing.T) {
	for zone, want := range map[string]bool{"": true, "Europe/Stockholm": true, "Stockholm": false, "Europe/Kiev": false} {
		if got := timezoneListed(&zone); got != want {
			t.Errorf("%q: got %v", zone, got)
		}
	}
}
