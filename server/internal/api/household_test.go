package api

import (
	"encoding/base64"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/guusli/visst/server/internal/railscompat"
)

// The strings Go writes as plain YAML scalars, with Ruby's to_yaml for each
// (checked with Psych 5 in the Rails image).
func TestSettingYAMLMatchesPsych(t *testing.T) {
	plain := map[string]string{
		"gpt-4o-mini":               "--- gpt-4o-mini\n",
		"https://api.openai.com/v1": "--- https://api.openai.com/v1\n",
		"http://localhost:11434/v1": "--- http://localhost:11434/v1\n",
		"invite_only":               "--- invite_only\n",
		"abc:def":                   "--- abc:def\n",
		"NaN":                       "--- NaN\n",
		"e5":                        "--- e5\n",
	}
	for text, want := range plain {
		if !isPlainYAMLString(text) {
			t.Errorf("%q should be plain", text)
		}
		if got := settingYAML(text); got != want {
			t.Errorf("settingYAML(%q) = %q, want %q", text, got, want)
		}
	}
	// Psych quotes these; Go leaves them to Rails.
	for _, text := range []string{"y", "N", "yes", "Off", "null", "123", "1.5", "12:30", "x:", "a b", "-a", "#x", "é", "2026-01-01"} {
		if isPlainYAMLString(text) {
			t.Errorf("%q should not be plain", text)
		}
	}
	for value, want := range map[any]string{nil: "---\n", true: "--- true\n", false: "--- false\n", int64(20): "--- 20\n"} {
		if got := settingYAML(value); got != want {
			t.Errorf("settingYAML(%v) = %q, want %q", value, got, want)
		}
	}
}

func TestToSentence(t *testing.T) {
	for _, c := range []struct {
		items []string
		want  string
	}{
		{[]string{"A"}, "A"},
		{[]string{"A", "B"}, "A and B"},
		{[]string{"A", "B", "C"}, "A, B, and C"},
	} {
		if got := toSentence(c.items); got != c.want {
			t.Errorf("toSentence(%v) = %q, want %q", c.items, got, c.want)
		}
	}
}

func TestValidAuthenticityToken(t *testing.T) {
	session, err := railscompat.NewSessionCSRFToken()
	if err != nil {
		t.Fatal(err)
	}
	masked, err := railscompat.MaskedCSRFToken(session)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name            string
		token           string
		valid, compared bool
	}{
		{"masked global token", masked, true, true},
		{"unmasked session token", session, true, true},
		{"empty", "", false, false},
		{"wrong length", "abc", false, false},
		{"right length, other token", base64.RawURLEncoding.EncodeToString(make([]byte, 32)), false, true},
	} {
		valid, compared := validAuthenticityToken(c.token, session)
		if valid != c.valid || compared != c.compared {
			t.Errorf("%s: valid %v compared %v, want %v %v", c.name, valid, compared, c.valid, c.compared)
		}
	}
}

func TestParseWriteParamsLeavesOddRequestsToRails(t *testing.T) {
	for _, c := range []struct {
		name, target, contentType, body string
		ok                              bool
	}{
		{"JSON object", "/api/v1/me", "application/json", `{"theme":"dark"}`, true},
		{"empty body", "/api/v1/me", "", "", true},
		{"query string", "/api/v1/me?theme=dark", "application/json", `{}`, false},
		{"form body", "/api/v1/me", "application/x-www-form-urlencoded", "theme=dark", false},
		{"array", "/api/v1/me", "application/json", `[1]`, false},
		{"NUL", "/api/v1/me", "application/json", `{"first_name":"a\u0000"}`, false},
		{"lone surrogate", "/api/v1/me", "application/json", `{"first_name":"\ud800"}`, false},
		{"too deep", "/api/v1/me", "application/json", `{"a":` + strings.Repeat("[", 100) + strings.Repeat("]", 100) + `}`, false},
	} {
		r := httptest.NewRequest("PATCH", c.target, strings.NewReader(c.body))
		r.Header.Set("Content-Type", c.contentType)
		if _, ok := parseWriteParams(r, []byte(c.body)); ok != c.ok {
			t.Errorf("%s: ok %v, want %v", c.name, ok, c.ok)
		}
	}
}

func TestMonthStartDayParam(t *testing.T) {
	for body, want := range map[string]int32{`5`: 5, `5.7`: 5, `27.9`: 27, `1e1`: 10} {
		day, ok := monthStartDayParam(writeParams{"month_start_day": []byte(body)})
		if !ok || day != want {
			t.Errorf("%s: got %d %v, want %d", body, day, ok, want)
		}
	}
	for _, body := range []string{`0`, `29`, `28.5`, `"5"`, `null`, `true`, `0.5`} {
		if _, ok := monthStartDayParam(writeParams{"month_start_day": []byte(body)}); ok {
			t.Errorf("%s should be refused", body)
		}
	}
}
