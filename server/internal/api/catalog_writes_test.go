package api

import (
	"errors"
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

func TestDecodeCSRFToken(t *testing.T) {
	if decoded, ok := decodeCSRFToken("8CdpETTl-R7OPwSCictxOX8017VuJcrQFccYCAFpu7eyQdgGJS-SAxbjSwxNHn0-NqWsAfVy570J2C20A9uOJw"); !ok || len(decoded) != 64 {
		t.Errorf("unpadded URL-safe token: %d bytes, ok %v", len(decoded), ok)
	}
	if _, ok := decodeCSRFToken("not base64 !!"); ok {
		t.Error("a token with spaces decoded")
	}
}

func TestWriteParamsBlankAndList(t *testing.T) {
	params := writeParams{
		"space": []byte(`"  "`), "false": []byte(`false`), "zero": []byte(`0`),
		"nulls": []byte(`[null]`), "ids": []byte(`["a", null, "a", "b"]`), "mixed": []byte(`["a", 1]`),
	}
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
