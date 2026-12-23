package api

import (
	"errors"
	"net/url"
	"slices"
	"testing"

	"github.com/guusli/visst/server/internal/store"
)

func TestRailsUUIDCastsLikeActiveRecord(t *testing.T) {
	const canonical = "95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b"
	for value, want := range map[string]string{
		canonical:                                   canonical,
		"95BD23E2-D6B8-5FF8-8F8C-E4BDB366A28B":      canonical,
		"95bd23e2d6b85ff88f8ce4bdb366a28b":          canonical,
		"{95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b}":    canonical,
		"95bd-23e2-d6b8-5ff8-8f8c-e4bd-b366-a28b-":  canonical,
		"{95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b":     "",
		"95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28":       "",
		"95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b\n":    "",
		"not-a-uuid":                                "",
		"95bd23e2--d6b8-5ff8-8f8c-e4bdb366a28b":     "",
		"95bd23e2-d6b8-5ff8-8f8c-e4bdb366a28b-0000": "",
	} {
		got, ok := railsUUID(value)
		if got != want || ok != (want != "") {
			t.Errorf("%q: got %q %v, want %q", value, got, ok, want)
		}
	}
}

func TestEditableFields(t *testing.T) {
	cases := []struct {
		name  string
		facts editFacts
		want  []string
	}{
		{"owner", editFacts{access: "owner", categoryEditable: true}, userEditFields},
		{"read only", editFacts{access: "read_only", categoryEditable: true}, []string{}},
		{"no access", editFacts{categoryEditable: true}, []string{}},
		{"read write", editFacts{access: "read_write", categoryEditable: true}, []string{"notes", "category_id", "merchant_id", "tag_ids"}},
		{"read write transfer leg", editFacts{access: "read_write", transfer: true}, []string{"notes"}},
		{"full control linked", editFacts{access: "full_control", categoryEditable: true, linked: true},
			[]string{"name", "notes", "excluded", "category_id", "merchant_id", "tag_ids", "one_time"}},
		{"owner transfer", editFacts{access: "owner", transfer: true},
			[]string{"name", "date", "notes", "excluded"}},
		{"owner split part", editFacts{access: "owner", categoryEditable: true, splitChild: true},
			[]string{"notes", "excluded", "category_id", "merchant_id", "tag_ids"}},
		{"owner split original", editFacts{access: "owner", categoryEditable: true, splitParent: true},
			[]string{"name", "notes", "category_id", "merchant_id", "tag_ids", "one_time"}},
	}
	for _, c := range cases {
		if got := editableFields(c.facts); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestLikeliestFirst(t *testing.T) {
	food, rent := "food", "rent"
	categories := map[string]*string{"a": &rent, "b": nil, "c": &food, "d": &food, "e": nil}

	got := likeliestFirst([]string{"a", "b", "c", "d", "e"}, categories, &food, []string{"c"})
	if want := []string{"d", "a", "b", "e", "c"}; !slices.Equal(got, want) {
		t.Errorf("categorized: got %v, want %v", got, want)
	}
	got = likeliestFirst([]string{"a", "b", "c", "d", "e"}, categories, nil, nil)
	if want := []string{"b", "e", "a", "c", "d"}; !slices.Equal(got, want) {
		t.Errorf("uncategorized: got %v, want %v", got, want)
	}
}

func TestManualMatchExchangeRateTolerance(t *testing.T) {
	for env, want := range map[string]float64{"": 0.1, "0.05": 0.1, "0.3": 0.3, "0.9": 0.5, "-1": 0.1, "abc": 0.1, "Inf": 0.1, "NaN": 0.1} {
		if got := manualMatchExchangeRateTolerance(env); got != want {
			t.Errorf("%q: got %v, want %v", env, got, want)
		}
	}
}

func TestRubyInteger(t *testing.T) {
	valid := map[string]int{"5": 5, " +5 ": 5, "\v5\f": 5, "1\n\n": 1, "05": 5, "0_1": 1, "1_000_000": 1000000, "0d12": 12, "-0d5": -5, "0D5": 5, "00": 0}
	for value, want := range valid {
		if got, ok := rubyInteger(value); !ok || got != want {
			t.Errorf("%q: got %d %v, want %d", value, got, ok, want)
		}
	}
	for _, value := range []string{"", "+", "1__2", "_1", "1_", "0d", "0d_1", "0_d1", "0x5", "0b1", "0o7", "+ 1", "1 2", "1.5", "7\x00", "0d0d1"} {
		if got, ok := rubyInteger(value); ok {
			t.Errorf("%q: got %d, want invalid", value, got)
		}
	}
}

func TestGroupSkipParam(t *testing.T) {
	cases := map[string]int{"": 0, "skip=0": 0, "skip=": 0, "skip=%20": 0, "skip=3": 3, "skip=1&skip=2": 2, "skip=1_0": 10}
	for query, want := range cases {
		values, _ := url.ParseQuery(query)
		if got, err := groupSkipParam(values); err != nil || got != want {
			t.Errorf("%q: got %d %v, want %d", query, got, err, want)
		}
	}
	for _, query := range []string{"skip=-1", "skip=abc", "skip=00", "skip[]=1", "skip=1.5"} {
		values, _ := url.ParseQuery(query)
		var invalid paramError
		if _, err := groupSkipParam(values); !errors.As(err, &invalid) {
			t.Errorf("%q: got %v, want invalid skip", query, err)
		}
	}
	values, _ := url.ParseQuery("skip=99999999999999999999999")
	if _, err := groupSkipParam(values); !errors.Is(err, errServedByRails) {
		t.Errorf("huge skip: got %v, want it left to Rails", err)
	}
}

func TestGroupUncategorized(t *testing.T) {
	amazon, blank := "Amazon", " "
	merchantID := "m1"
	entry := func(id, name string, negative bool, merchant *string) store.UncategorizedEntriesRow {
		row := store.UncategorizedEntriesRow{ID: id, TransactionID: "t" + id, Name: name, Negative: negative, MerchantName: merchant}
		if merchant != nil {
			row.MerchantID = &merchantID
		}
		return row
	}
	groups := groupUncategorized([]store.UncategorizedEntriesRow{
		entry("1", "Coffee", false, nil),
		entry("2", "AMZN 123", false, &amazon),
		entry("3", "unknown transaction ", false, nil),
		entry("4", "Unknown transaction", false, nil),
		entry("5", "Amazon", false, nil),
		entry("6", "Coffee", true, nil),
		entry("7", "Coffee", false, &blank),
	})
	type summary struct {
		name, kind string
		ids        []string
	}
	got := []summary{}
	for _, g := range groups {
		ids := []string{}
		for _, e := range g.entries {
			ids = append(ids, e.ID)
		}
		got = append(got, summary{g.name, g.transactionType, ids})
	}
	want := []summary{
		{" ", "expense", []string{"1", "7"}},
		{"Amazon", "expense", []string{"2", "5"}},
		{"Coffee", "income", []string{"6"}},
		{"Unknown transaction", "expense", []string{"4"}},
		{"unknown transaction ", "expense", []string{"3"}},
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i].name != want[i].name || got[i].kind != want[i].kind || !slices.Equal(got[i].ids, want[i].ids) {
			t.Errorf("group %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestCustomOpenAIEndpoint(t *testing.T) {
	for uri, want := range map[string]bool{
		"":                                false,
		"https://api.openai.com":          false,
		"https://api.openai.com/v1/":      false,
		"https://us.api.openai.com/v1":    false,
		"https://API.OpenAI.com:443/v1":   false,
		"http://api.openai.com/v1":        true,
		"https://api.openai.com:8443/v1":  true,
		"https://api.openai.com/v2":       true,
		"https://openrouter.ai/api/v1":    true,
		"http://localhost:11434/v1":       true,
		"https://evil.api.openai.com.com": true,
	} {
		if got := customOpenAIEndpoint(uri); got != want {
			t.Errorf("%q: got %v, want %v", uri, got, want)
		}
	}
}

func TestSanitizedFilename(t *testing.T) {
	for name, want := range map[string]string{
		"receipt.pdf":          "receipt.pdf",
		" foo:bar.jpg\n":       "foo-bar.jpg",
		"a/b\\c|d$e%f?.png":    "a-b-c-d-e-f-.png",
		"\x00 x \u202Ey.txt\t": "x -y.txt",
	} {
		if got := sanitizedFilename(name); got != want {
			t.Errorf("%q: got %q, want %q", name, got, want)
		}
	}
}
