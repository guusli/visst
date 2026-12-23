package api

import (
	"encoding/json"
	"os"
	"testing"
)

var settingsEnvironment = []string{"OPENAI_ACCESS_TOKEN", "OPENAI_URI_BASE", "OPENAI_MODEL", "LLM_JSON_MODE", "LLM_MAX_ITEMS_PER_CALL",
	"OPENAI_REQUEST_TIMEOUT", "BRAND_FETCH_CLIENT_ID", "BRAND_FETCH_HIGH_RES_LOGOS", "AUTO_SYNC_TIME", "MARKET_DATA_SYNC_TIME",
	"AUTO_SYNC_TIMEZONE", "MARKET_DATA_SYNC_TIMEZONE", "AUTO_SYNC_ENABLED", "MARKET_DATA_SYNC_ENABLED", "ONBOARDING_STATE",
	"REQUIRE_EMAIL_CONFIRMATION"}

func unsetSettingsEnvironment(t *testing.T) {
	t.Helper()
	for _, name := range settingsEnvironment {
		t.Setenv(name, "")
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
}

func settingsFromYAML(t *testing.T, payloads map[string]string) railsSettings {
	t.Helper()
	settings := railsSettings{}
	for key, payload := range payloads {
		value, err := decodeSettingValue(&payload)
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		settings[key] = value
	}
	return settings
}

func assertJSON(t *testing.T, got any, want string) {
	t.Helper()
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	var gotValue, wantValue any
	if err := json.Unmarshal(raw, &gotValue); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(want), &wantValue); err != nil {
		t.Fatal(err)
	}
	gotJSON, _ := json.Marshal(gotValue)
	wantJSON, _ := json.Marshal(wantValue)
	if string(gotJSON) != string(wantJSON) {
		t.Errorf("got  %s\nwant %s", gotJSON, wantJSON)
	}
}

// The expected documents are what Rails' settings_json gave for the same
// environment and saved values.
func TestServerSettingsDefaults(t *testing.T) {
	unsetSettingsEnvironment(t)
	assertJSON(t, newServerSettingsJSON(railsSettings{}), `{"locked":[],"auto_sync_time":"02:22","market_data_sync_time":"22:00",
		"auto_sync_timezone":"UTC","market_data_sync_timezone":"UTC","auto_sync_enabled":true,"market_data_sync_enabled":true,
		"openai_access_token_set":false,"openai_uri_base":null,"openai_model":null,"openai_json_mode":null,
		"llm_max_items_per_call":null,"openai_request_timeout":null,"brand_fetch_client_id":null,
		"brand_fetch_high_res_logos":false,"onboarding_state":"open","require_email_confirmation":true}`)
}

func TestServerSettingsFromEnvironmentAndSavedValues(t *testing.T) {
	unsetSettingsEnvironment(t)
	for name, value := range map[string]string{"LLM_JSON_MODE": "bogus", "BRAND_FETCH_HIGH_RES_LOGOS": "true", "OPENAI_MODEL": "gpt-x",
		"LLM_MAX_ITEMS_PER_CALL": " 12abc", "AUTO_SYNC_TIME": "", "ONBOARDING_STATE": "closed"} {
		t.Setenv(name, value)
	}
	settings := settingsFromYAML(t, map[string]string{
		"openai_json_mode":          "--- strict\n",
		"onboarding_state":          "--- ''\n",
		"require_invite_for_signup": "--- true\n",
		"openai_request_timeout":    "--- 30\n",
		"auto_sync_enabled":         "--- '0'\n",
		"openai_access_token":       "--- ciphertext\n",
		"openai_uri_base":           "--- \"  \"\n",
		"market_data_sync_time":     "--- '05:00'\n",
		"brand_fetch_client_id":     "--- abc\n",
	})
	assertJSON(t, newServerSettingsJSON(settings), `{"locked":["openai_model","openai_json_mode","llm_max_items_per_call","brand_fetch_high_res_logos"],
		"auto_sync_time":"","market_data_sync_time":"05:00","auto_sync_timezone":"UTC","market_data_sync_timezone":"UTC",
		"auto_sync_enabled":false,"market_data_sync_enabled":true,"openai_access_token_set":true,"openai_uri_base":null,
		"openai_model":"gpt-x","openai_json_mode":"strict","llm_max_items_per_call":12,"openai_request_timeout":30,
		"brand_fetch_client_id":"abc","brand_fetch_high_res_logos":true,"onboarding_state":"invite_only","require_email_confirmation":true}`)
}

func TestSavedNilFallsBackToDefault(t *testing.T) {
	t.Setenv("AUTO_SYNC_TIME", "03:00")
	settings := settingsFromYAML(t, map[string]string{"auto_sync_time": "--- \n", "market_data_sync_time": "--- \n...\n"})
	if got := settings.str("auto_sync_time", envFetch("AUTO_SYNC_TIME", "02:22")); got != "03:00" {
		t.Errorf("got %v", got)
	}
	if got := settings.str("market_data_sync_time", "22:00"); got != "22:00" {
		t.Errorf("got %v", got)
	}
}

func TestRubyToI(t *testing.T) {
	for input, want := range map[string]int64{"42": 42, " 12abc": 12, "-7": -7, "+3": 3, "1_000": 1000, "1__0": 1, "_1": 0, "abc": 0, "": 0, "4.9": 4} {
		if got := rubyToI(input); got != want {
			t.Errorf("%q: got %d, want %d", input, got, want)
		}
	}
}
