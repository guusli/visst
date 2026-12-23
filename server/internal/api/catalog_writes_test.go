package api

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestToSentence(t *testing.T) {
	cases := map[string][]string{
		"":               nil,
		"a":              {"a"},
		"a and b":        {"a", "b"},
		"a, b, and c":    {"a", "b", "c"},
		"a, b, c, and d": {"a", "b", "c", "d"},
	}
	for want, items := range cases {
		if got := toSentence(items); got != want {
			t.Errorf("toSentence(%q) = %q, want %q", items, got, want)
		}
	}
}

func TestSuggestedCategoryIcon(t *testing.T) {
	cases := map[string]string{
		"Monthly Subscription": "wifi",
		"Café Visits":          "coffee",
		"Car rental":           "car",
		"Fuel":                 "fuel",
		"Something else":       "shapes",
		"":                     "shapes",
	}
	for name, want := range cases {
		if got := suggestedCategoryIcon(name); got != want {
			t.Errorf("suggestedCategoryIcon(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestWebsiteDomain(t *testing.T) {
	cases := map[string]string{
		"spotify.com":                     "spotify.com",
		"https://www.spotify.com/se?x=1":  "spotify.com",
		"http://www.netflix.com:8080/a#b": "netflix.com",
		"Spotify.COM":                     "Spotify.COM",
	}
	for website, want := range cases {
		got, err := websiteDomain(website)
		if err != nil || got != want {
			t.Errorf("websiteDomain(%q) = %q, %v, want %q", website, got, err, want)
		}
	}
	for _, website := range []string{"user@host.com", "a b.com", "https://x.com/%zz", "https://[::1]/"} {
		if _, err := websiteDomain(website); !errors.Is(err, errLeaveToRails) {
			t.Errorf("websiteDomain(%q) should be left to Rails, got %v", website, err)
		}
	}
}

func TestWriteParamsBlankAndList(t *testing.T) {
	params := testWriteParams(t, `{"space": "  ", "false": false, "zero": 0, "nulls": [null], "ids": ["a", null, "a", "b"], "mixed": ["a", 1]}`)
	for name, want := range map[string]bool{"space": true, "false": true, "zero": false, "nulls": true, "missing": true} {
		if got := params.blank(name); got != want {
			t.Errorf("blank(%s) = %v, want %v", name, got, want)
		}
	}
	if ids, err := params.list("ids"); err != nil || len(ids) != 2 {
		t.Errorf("list(ids) = %v, %v", ids, err)
	}
	if _, err := params.list("mixed"); err == nil {
		t.Error("list(mixed) took a number")
	}
}

func testWriteParams(t *testing.T, body string) writeParams {
	t.Helper()
	r := httptest.NewRequest("PATCH", "/api/v1/tags/1", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	params, ok := parseWriteParams(r, []byte(body))
	if !ok {
		t.Fatalf("parseWriteParams(%s) refused", body)
	}
	return params
}
