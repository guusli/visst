package api

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingPayloadReadsBackAsSaved(t *testing.T) {
	for _, value := range []any{nil, true, false, 20, "gpt-4o-mini", "yes", "null", "123", "12:30", "a b", "-a", "#x", "é\"\\", "05:00", "<&>"} {
		payload, err := settingPayload(settingChange{"openai_model", value})
		if err != nil {
			t.Fatal(err)
		}
		if got, err := decodeSettingValue(&payload); err != nil || got != value {
			t.Errorf("%v saved as %q reads back as %v, %v", value, payload, got, err)
		}
	}
}

func TestSettingPayloadEncryptsTheAccessToken(t *testing.T) {
	t.Setenv("SECRET_KEY_BASE", "not-a-secret")
	payload, err := settingPayload(settingChange{"openai_access_token", "sk-test"})
	if err != nil || strings.Contains(payload, "sk-test") {
		t.Errorf("payload %q, %v", payload, err)
	}
}

func TestParseWriteParamsRefusesOddRequests(t *testing.T) {
	for _, c := range []struct {
		name, target, contentType, body string
		ok                              bool
	}{
		{"JSON object", "/api/v1/me", "application/json", `{"theme":"dark"}`, true},
		{"empty body", "/api/v1/me", "", "", true},
		{"query string", "/api/v1/me?theme=dark", "application/json", `{}`, false},
		{"form body", "/api/v1/me", "application/x-www-form-urlencoded", "theme=dark", false},
		{"array", "/api/v1/me", "application/json", `[1]`, false},
		{"JSON synonym", "/api/v1/me", "text/x-json", `{"theme":"dark"}`, true},
		{"trailing bracket", "/api/v1/me", "application/json", `{"theme":"dark"}]`, false},
		{"whitespace only", "/api/v1/me", "application/json", `  `, false},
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
		day, ok := monthStartDayParam(testWriteParams(t, `{"month_start_day": `+body+`}`))
		if !ok || day != want {
			t.Errorf("%s: got %d %v, want %d", body, day, ok, want)
		}
	}
	for _, body := range []string{`0`, `29`, `28.5`, `"5"`, `null`, `true`, `0.5`} {
		if _, ok := monthStartDayParam(testWriteParams(t, `{"month_start_day": `+body+`}`)); ok {
			t.Errorf("%s should be refused", body)
		}
	}
}
