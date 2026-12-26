package main

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/guusli/visst/server/internal/railscompat"
)

const knownID = "0b631e3a-088a-52b3-a227-d61eba1c12fd"

func testNormalizer(t *testing.T, started time.Time) *normalizer {
	t.Helper()
	decryptor, err := railscompat.NewDecryptor(railscompat.DerivedEncryptionKeys("spike-only-not-secret"))
	if err != nil {
		t.Fatal(err)
	}
	res := response{started: started, ended: started.Add(40 * time.Millisecond)}
	return newNormalizer(map[string]bool{knownID: true}, res, 2*time.Second, decryptor)
}

func TestNewUUIDsAreNamedInOrderOfAppearance(t *testing.T) {
	n := testNormalizer(t, time.Now())
	first, second := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	got := n.value(map[string]any{
		"a": "gid://sure/Tag/" + first,
		"b": []any{second, first, knownID},
	}, false)
	want := map[string]any{
		"a": "gid://sure/Tag/<uuid:1>",
		"b": []any{"<uuid:2>", "<uuid:1>", knownID},
	}
	assertJSON(t, got, want)
}

func TestTimestampsOfTheRequestBecomeNow(t *testing.T) {
	started := time.Date(2026, 12, 23, 17, 46, 31, 100_000_000, time.UTC)
	n := testNormalizer(t, started)
	for _, value := range []string{
		"2026-12-23T17:46:31.13334",
		"2026-12-23T17:46:31.134Z",
		"2026-12-23T18:46:31.134+01:00",
		"2026-12-23 17:46:31.12 UTC",
		"2026-12-23T17:46:31.120000000Z",
	} {
		if got := n.text(value, false); got != "<now>" {
			t.Errorf("%s: got %q", value, got)
		}
	}
	if got := n.text("2026-12-23T12:12:07.624984", false); got != "2026-12-23T12:12:07.624984" {
		t.Errorf("an older timestamp changed: %q", got)
	}
}

func TestTimesComputedFromNowAreRelative(t *testing.T) {
	started := time.Date(2026, 12, 23, 17, 47, 36, 500_000_000, time.UTC)
	n := testNormalizer(t, started)
	written := n.text("2026-12-23T17:48:06.546356161Z", true)
	if written != "<now+30s>" {
		t.Fatalf("scheduled_at: got %q", written)
	}
	if got := n.text("2026-12-23T17:48:06.546Z", false); got != "<now+30s>" {
		t.Errorf("the same instant in the body: got %q", got)
	}
	if got := n.text("2027-01-10T00:05:00.000000000Z", true); got != "2027-01-10T00:05:00.000000000Z" {
		t.Errorf("a time from a date changed: %q", got)
	}
}

func TestEncryptedValuesCompareByPlaintextAndMode(t *testing.T) {
	n := testNormalizer(t, time.Now())
	random := `{"p":"Pcs5","h":{"iv":"ARNAkcByMd3dlpJI","at":"WmMfWJf7mMIWWtuQCfwNig=="}}`
	deterministic := `{"p":"sFuXQgsjRNZJAc5uZbEZ","h":{"iv":"x4TGHSoJjEcp0Qm0","at":"6pDw+KxrybnnCYOE+ZAqtw=="}}`
	if got := n.text(random, true); got != "<encrypted random: Bob>" {
		t.Errorf("random: got %q", got)
	}
	if got := n.text(deterministic, true); got != "<encrypted deterministic: bob@example.com>" {
		t.Errorf("deterministic: got %q", got)
	}
}

func TestNumbersCompareByValue(t *testing.T) {
	n := testNormalizer(t, time.Now())
	if n.value(json.Number("10.0"), false) != n.value(json.Number("10"), false) {
		t.Error("10.0 and 10 differ")
	}
}

func TestJobStampsAreMasked(t *testing.T) {
	started := time.Now()
	n := testNormalizer(t, started)
	job := map[string]any{
		"jid": "17b596253641ebf0acbf7acb", "created_at": json.Number("1798048021450"), "enqueued_at": json.Number("1798048021450"),
		"args": []any{map[string]any{"job_id": "177889d0-bae6-44bc-809a-2afb08efc2f9", "provider_job_id": nil,
			"enqueued_at": started.Add(10 * time.Millisecond).UTC().Format(time.RFC3339Nano)}},
	}
	got := normalizeJob(job, n)
	want := map[string]any{
		"jid": "<jid>", "created_at": "<created_at>", "enqueued_at": "<enqueued_at>",
		"args": []any{map[string]any{"job_id": "<uuid:1>", "provider_job_id": nil, "enqueued_at": "<now>"}},
	}
	assertJSON(t, got, want)
}

func TestOneSidedRowIsListedOnce(t *testing.T) {
	rails := map[string]string{"db tags[<uuid:1>]": "inserted", "db tags[<uuid:1>].name": `"A"`, "body": "(empty)"}
	other := map[string]string{"body.name": `"A"`}
	diffs := compareLines(rails, other)
	var paths []string
	for _, d := range diffs {
		paths = append(paths, d.path)
	}
	want := []string{"body", "body.name", "db tags[<uuid:1>]"}
	assertJSON(t, paths, want)
}

func TestIgnorePathsDropMatchingLines(t *testing.T) {
	e := effects{lines: map[string]string{
		"response set-cookie _sure_session": "path=/",
		"db syncs[x].window_start_date":     `"2026-12-22"`,
		"db syncs[x].window_end_date":       "null",
		"body.items[0].token":               `"t"`,
	}, notes: map[string]string{}}
	e.dropIgnoredPaths([]string{"response set-cookie _sure_session", "db syncs[*].window_start_date"})
	if len(e.lines) != 2 || e.lines["db syncs[x].window_end_date"] == "" || e.lines["body.items[0].token"] == "" {
		t.Errorf("left %v", e.lines)
	}
	if !ignoredBodyPath("body.items[3].token", bodyIgnorePatterns([]string{"items[].token"})) {
		t.Error("items[].token does not match body.items[3].token")
	}
}

func TestCookieJarAppliesSetCookie(t *testing.T) {
	jar := parseCookieHeader("session_token=abc; _sure_session=old")
	header := http.Header{}
	header.Add("Set-Cookie", "_sure_session=new; path=/; HttpOnly")
	jar.update(header)
	if got := jar.header(); got != "session_token=abc; _sure_session=new" {
		t.Errorf("got %q", got)
	}
}

func assertJSON(t *testing.T, got, want any) {
	t.Helper()
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("\n got: %s\nwant: %s", gotJSON, wantJSON)
	}
}

func TestBcryptDigestsCompareByCostAndPassword(t *testing.T) {
	n := testNormalizer(t, time.Now())
	n.passwords = []string{"Other1!", "OldPassw0rd!"}
	digest := "$2a$04$BZ0SBN.Jrs373iM00ez35uvNvfCSXbB7NKvk.U8UI7fwgv5bLm/O2"
	if got := n.text(digest, true); got != `<bcrypt $2a$04$ of "OldPassw0rd!">` {
		t.Errorf("known password: got %q", got)
	}
	n.passwords = nil
	if got := n.text(digest, true); got != "<bcrypt $2a$04$ of an unknown password>" {
		t.Errorf("unknown password: got %q", got)
	}
}
