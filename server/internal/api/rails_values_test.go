package api

import (
	"encoding/json"
	"errors"
	"math"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
)

func TestRubyPositiveIntParamParsesLikeInteger(t *testing.T) {
	cases := []struct {
		query string
		want  int
		ok    bool
	}{
		{"", 1, true},
		{"page=", 1, true},
		{"page=%20%20", 1, true},
		{"page=12", 12, true},
		{"page=%2012%0A", 12, true},
		{"page=%2B12", 12, true},
		{"page=0d12", 12, true},
		{"page=1_2", 12, true},
		{"page=012", 12, true},
		{"page=99999999999999999999999", math.MaxInt, true},
		{"page=1&page=3", 3, true},
		{"page=0", 0, false},
		{"page=-1", 0, false},
		{"page=1__2", 0, false},
		{"page=_1", 0, false},
		{"page=0x12", 0, false},
		{"page=1.5", 0, false},
		{"page=abc", 0, false},
		{"page=3&page=x", 0, false},
		{"page[]=1", 0, false},
		{"page[a]=1", 0, false},
	}
	for _, c := range cases {
		query, err := url.ParseQuery(c.query)
		if err != nil {
			t.Fatal(err)
		}
		got, err := rubyPositiveIntParam(query, "page", 1)
		if c.ok && (err != nil || got != c.want) {
			t.Errorf("%q: got %d, %v; want %d", c.query, got, err, c.want)
		}
		var invalid paramError
		if !c.ok && !errors.As(err, &invalid) {
			t.Errorf("%q: got %d, %v; want invalid", c.query, got, err)
		}
	}
}

func TestNormalizeInstitutionDomain(t *testing.T) {
	cases := map[string]string{
		"HTTPS://WWW.Example.COM:8080/path?q": "example.com",
		" bank.se ":                           "bank.se",
		"https://www.tbank.ru/":               "tbank.ru",
		"bank.se#x":                           "bank.se",
		"www.":                                "",
		"   ":                                 "",
	}
	for in, want := range cases {
		got := normalizeInstitutionDomain(&in)
		if (want == "" && got != nil) || (want != "" && (got == nil || *got != want)) {
			t.Errorf("%q: got %v, want %q", in, got, want)
		}
	}
	if normalizeInstitutionDomain(nil) != nil {
		t.Error("nil should stay nil")
	}
}

func TestRailsBaseURLCases(t *testing.T) {
	cases := []struct {
		host      string
		headers   map[string]string
		assumeSSL bool
		want      string
	}{
		{"localhost:3000", nil, false, "http://localhost:3000"},
		{"localhost:3000", nil, true, "https://localhost:3000"},
		{"example.com:443", nil, true, "https://example.com"},
		{"example.com:80", nil, false, "http://example.com"},
		{"localhost:3000", map[string]string{"X-Forwarded-Host": "a.com, b.com:8443"}, false, "http://b.com:8443"},
		{"localhost:3000", map[string]string{"X-Forwarded-Host": "a.com,"}, false, "http://a.com"},
		{"localhost:3000", map[string]string{"X-Forwarded-Host": "a.com:443", "X-Forwarded-Proto": "https"}, false, "https://a.com"},
		{"localhost:3000", map[string]string{"X-Forwarded-Proto": "https, ws"}, false, "http://localhost:3000"},
		{"localhost:3000", map[string]string{"X-Forwarded-Proto": "nonsense", "X-Forwarded-Scheme": "https"}, false, "https://localhost:3000"},
		{"localhost:3000", map[string]string{"X-Forwarded-Ssl": "on"}, false, "https://localhost:3000"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.Host = c.host
		for name, value := range c.headers {
			r.Header.Set(name, value)
		}
		t.Setenv("RAILS_ASSUME_SSL", strconv.FormatBool(c.assumeSSL))
		if got, err := railsBaseURL(r); err != nil || got != c.want {
			t.Errorf("%s %v: got %s, want %s", c.host, c.headers, got, c.want)
		}
	}
}

func TestOptionalRailsTime(t *testing.T) {
	value := pgtype.Timestamp{Time: time.Date(2026, 6, 1, 10, 0, 0, 123456000, time.UTC), Valid: true}
	stockholm, err := time.LoadLocation("Europe/Stockholm")
	if err != nil {
		t.Fatal(err)
	}
	london, err := time.LoadLocation("Europe/London")
	if err != nil {
		t.Fatal(err)
	}
	winter := pgtype.Timestamp{Time: time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC), Valid: true}
	cases := []struct {
		value    pgtype.Timestamp
		location *time.Location
		want     string
	}{
		{value, time.UTC, "2026-06-01T10:00:00.123Z"},
		{value, stockholm, "2026-06-01T12:00:00.123+02:00"},
		{winter, london, "2026-01-01T10:00:00.000+00:00"},
	}
	for _, c := range cases {
		if got := optionalRailsTime(c.value, c.location); got == nil || *got != c.want {
			t.Errorf("got %v, want %s", got, c.want)
		}
	}
	if optionalRailsTime(pgtype.Timestamp{}, time.UTC) != nil {
		t.Error("null should stay null")
	}
}

func TestMoneyFormatsThroughFloat(t *testing.T) {
	cases := map[string]string{
		"5000.0000":            "5000.0000",
		"123456789012345.6789": "123456789012345.6719",
		"-0.0001":              "-0.0001",
		"0.00005":              "0.0001",
	}
	for in, want := range cases {
		if got, err := rubyMoney(in); err != nil || got != want {
			t.Errorf("%s: got %s, %v; want %s", in, got, err, want)
		}
	}
}

func TestDisplayAmountRoundsToCurrencyPrecision(t *testing.T) {
	cases := []struct {
		amount, currency string
		want             float64
	}{
		{"1234.5650", "USD", 1234.57},
		{"-1234.5650", "USD", -1234.57},
		{"12345.5000", "JPY", 12346},
		{"100.0005", "KWD", 100.001},
		{"0", "XYZ", 0},
	}
	for _, c := range cases {
		if got, err := displayAmount(c.amount, c.currency); err != nil || got != c.want {
			t.Errorf("%s %s: got %v, %v; want %v", c.amount, c.currency, got, err, c.want)
		}
	}
}

func TestSeriesIntervalFollowsPeriodLength(t *testing.T) {
	cases := []struct {
		start, end Date
		want       pgtype.Interval
	}{
		{newDate(2026, 1, 1), newDate(2026, 12, 31), pgtype.Interval{Days: 1, Valid: true}},
		{newDate(2025, 1, 1), newDate(2026, 1, 1), pgtype.Interval{Days: 1, Valid: true}},
		{newDate(2025, 1, 1), newDate(2026, 1, 2), pgtype.Interval{Days: 7, Valid: true}},
		{newDate(2021, 1, 1), newDate(2026, 1, 1), pgtype.Interval{Days: 7, Valid: true}},
		{newDate(2021, 1, 1), newDate(2026, 1, 2), pgtype.Interval{Months: 1, Valid: true}},
	}
	for _, c := range cases {
		if got := seriesInterval(Period{StartDate: c.start, EndDate: c.end}); got != c.want {
			t.Errorf("%s..%s: got %+v, want %+v", c.start, c.end, got, c.want)
		}
	}
}

func TestSyncProblems(t *testing.T) {
	stats, err := parseSyncStats(textPtr(`{"errors": [{"message": "Bank said no"}, "plain", {"message": null}, {"other": 1}, 7, true, null, "  ", "Bank said no"], "data_quality_details": "quality"}`))
	if err != nil {
		t.Fatal(err)
	}
	problems, err := syncProblems(textPtr("Sync failed"), stats)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(problems)
	if err != nil {
		t.Fatal(err)
	}
	if want := `["Sync failed","Bank said no","plain","7","true","quality"]`; string(got) != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestSyncProblemsLeavesUnusualShapesToRails(t *testing.T) {
	for _, raw := range []string{`{"errors": {"a": "b"}}`, `{"errors": [1.5]}`, `{"errors": [{"message": 3}]}`, `[1]`, `NaN`} {
		stats, err := parseSyncStats(&raw)
		if err == nil {
			_, err = syncProblems(nil, stats)
		}
		if !errors.Is(err, errLeaveToRails) {
			t.Errorf("%s: got %v, want errLeaveToRails", raw, err)
		}
	}
}

func TestRateLimitedIsRubyPresentOfOr(t *testing.T) {
	cases := []struct {
		limited, at string
		want        bool
	}{
		{"", "", false},
		{"false", `"2026-12-23"`, true},
		{"null", `""`, false},
		{`"  "`, `"x"`, false},
		{"0", "", true},
		{"true", "", true},
		{"[]", "", false},
	}
	for _, c := range cases {
		var limited, at json.RawMessage
		if c.limited != "" {
			limited = json.RawMessage(c.limited)
		}
		if c.at != "" {
			at = json.RawMessage(c.at)
		}
		if got := jsonPresent(rubyOr(limited, at)); got != c.want {
			t.Errorf("%s || %s: got %v, want %v", c.limited, c.at, got, c.want)
		}
	}
}

func TestConnectionStatus(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	past := pgtype.Timestamp{Time: now.Add(-time.Hour), Valid: true}
	future := pgtype.Timestamp{Time: now.Add(time.Hour), Valid: true}
	cases := []struct {
		session bankSession
		status  string
		reauth  bool
	}{
		{bankSession{}, "not_connected", true},
		{bankSession{ID: textPtr(" ")}, "not_connected", true},
		{bankSession{ID: textPtr("s"), ExpiresAt: past}, "expired", true},
		{bankSession{ID: textPtr("s"), ExpiresAt: future, Status: "requires_update"}, "needs_renewal", true},
		{bankSession{ID: textPtr("s"), Status: "good"}, "connected", false},
		{bankSession{ID: textPtr("s"), ExpiresAt: future, Status: "good"}, "connected", false},
	}
	for _, c := range cases {
		if got := c.session.connectionStatus(now); got != c.status {
			t.Errorf("%+v: got %s, want %s", c.session, got, c.status)
		}
		if got := c.session.needsAuthorization(now); got != c.reauth {
			t.Errorf("%+v: needs authorization %v, want %v", c.session, got, c.reauth)
		}
	}
}

func TestLastChars(t *testing.T) {
	if got := lastChars(textPtr("SE4550000000058398257466"), 4); *got != "7466" {
		t.Errorf("got %s", *got)
	}
	if got := lastChars(textPtr("åäö"), 4); *got != "åäö" {
		t.Errorf("got %s", *got)
	}
	if lastChars(nil, 4) != nil {
		t.Error("nil should stay nil")
	}
}

func TestDisplayNameFallsBackOnBlankNames(t *testing.T) {
	if got := displayName(textPtr(" "), nil, textPtr("a@b.c")); got != "a@b.c" {
		t.Errorf("got %q", got)
	}
	if got := displayName(textPtr("Ann"), textPtr("Lee"), textPtr("a@b.c")); got != "Ann Lee" {
		t.Errorf("got %q", got)
	}
	if got := strings.TrimSpace(displayName(nil, textPtr("Lee"), nil)); got != "Lee" {
		t.Errorf("got %q", got)
	}
}

func textPtr(s string) *string { return &s }
