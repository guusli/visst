package api

import (
	"net/http"
	"os"
	"slices"
	"strings"
)

const msgNotServerManager = "You are not authorized to perform this action"

// The settings an environment variable locks, in the order Rails lists them.
var lockingEnvironment = []struct{ field, env string }{
	{"openai_access_token", "OPENAI_ACCESS_TOKEN"},
	{"openai_uri_base", "OPENAI_URI_BASE"},
	{"openai_model", "OPENAI_MODEL"},
	{"openai_json_mode", "LLM_JSON_MODE"},
	{"llm_max_items_per_call", "LLM_MAX_ITEMS_PER_CALL"},
	{"openai_request_timeout", "OPENAI_REQUEST_TIMEOUT"},
	{"brand_fetch_client_id", "BRAND_FETCH_CLIENT_ID"},
	{"brand_fetch_high_res_logos", "BRAND_FETCH_HIGH_RES_LOGOS"},
}

var openaiJSONModes = []string{"strict", "json_object", "none"}
var onboardingStates = []string{"open", "closed", "invite_only"}

type serverSettingsJSON struct {
	Locked                   []string `json:"locked"`
	AutoSyncTime             any      `json:"auto_sync_time"`
	MarketDataSyncTime       any      `json:"market_data_sync_time"`
	AutoSyncTimezone         any      `json:"auto_sync_timezone"`
	MarketDataSyncTimezone   any      `json:"market_data_sync_timezone"`
	AutoSyncEnabled          bool     `json:"auto_sync_enabled"`
	MarketDataSyncEnabled    bool     `json:"market_data_sync_enabled"`
	OpenaiAccessTokenSet     bool     `json:"openai_access_token_set"`
	OpenaiURIBase            any      `json:"openai_uri_base"`
	OpenaiModel              any      `json:"openai_model"`
	OpenaiJSONMode           *string  `json:"openai_json_mode"`
	LLMMaxItemsPerCall       any      `json:"llm_max_items_per_call"`
	OpenaiRequestTimeout     any      `json:"openai_request_timeout"`
	BrandFetchClientID       any      `json:"brand_fetch_client_id"`
	BrandFetchHighResLogos   bool     `json:"brand_fetch_high_res_logos"`
	OnboardingState          any      `json:"onboarding_state"`
	RequireEmailConfirmation bool     `json:"require_email_confirmation"`
}

func (s *Server) getServerSettings(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	managesServer, err := s.managesServer(r, current.User.Role)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !s.config.SelfHosted || !managesServer {
		writeError(w, http.StatusForbidden, msgNotServerManager)
		return
	}
	settings, err := s.loadRailsSettings(r.Context())
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newServerSettingsJSON(settings))
}

func newServerSettingsJSON(settings railsSettings) serverSettingsJSON {
	current := settingsInEffect(settings)
	return serverSettingsJSON{
		Locked:                   lockedSettings(),
		AutoSyncTime:             settings.str("auto_sync_time", envFetch("AUTO_SYNC_TIME", "02:22")),
		MarketDataSyncTime:       settings.str("market_data_sync_time", envFetch("MARKET_DATA_SYNC_TIME", "22:00")),
		AutoSyncTimezone:         settings.str("auto_sync_timezone", envFetch("AUTO_SYNC_TIMEZONE", "UTC")),
		MarketDataSyncTimezone:   settings.str("market_data_sync_timezone", envFetch("MARKET_DATA_SYNC_TIMEZONE", "UTC")),
		AutoSyncEnabled:          settings.boolean("auto_sync_enabled", envFetch("AUTO_SYNC_ENABLED", "1") == "1"),
		MarketDataSyncEnabled:    settings.boolean("market_data_sync_enabled", envFetch("MARKET_DATA_SYNC_ENABLED", "1") == "1"),
		OpenaiAccessTokenSet:     rubyPresent(current("openai_access_token")),
		OpenaiURIBase:            current("openai_uri_base"),
		OpenaiModel:              current("openai_model"),
		OpenaiJSONMode:           openaiJSONMode(settings),
		LLMMaxItemsPerCall:       rubyValueToI(current("llm_max_items_per_call")),
		OpenaiRequestTimeout:     rubyValueToI(current("openai_request_timeout")),
		BrandFetchClientID:       current("brand_fetch_client_id"),
		BrandFetchHighResLogos:   isTrueSetting(current("brand_fetch_high_res_logos")),
		OnboardingState:          onboardingState(settings),
		RequireEmailConfirmation: settings.boolean("require_email_confirmation", envFetch("REQUIRE_EMAIL_CONFIRMATION", "true") == "true"),
	}
}

func lockedSettings() []string {
	locked := []string{}
	for _, setting := range lockingEnvironment {
		if envPresent(setting.env) {
			locked = append(locked, setting.field)
		}
	}
	return locked
}

// settingsInEffect is ServerSettingsController#current: the environment goes
// before what is saved.
func settingsInEffect(settings railsSettings) func(field string) any {
	saved := map[string]func() any{
		"openai_access_token": func() any { return settings.str("openai_access_token", envValue("OPENAI_ACCESS_TOKEN")) },
		"openai_uri_base":     func() any { return settings.str("openai_uri_base", envValue("OPENAI_URI_BASE")) },
		"openai_model":        func() any { return settings.str("openai_model", envValue("OPENAI_MODEL")) },
		"llm_max_items_per_call": func() any {
			return settings.integer("llm_max_items_per_call", integerFromEnv("LLM_MAX_ITEMS_PER_CALL"))
		},
		"openai_request_timeout": func() any {
			return settings.integer("openai_request_timeout", integerFromEnv("OPENAI_REQUEST_TIMEOUT"))
		},
		"brand_fetch_client_id": func() any { return settings.str("brand_fetch_client_id", envValue("BRAND_FETCH_CLIENT_ID")) },
		"brand_fetch_high_res_logos": func() any {
			return settings.boolean("brand_fetch_high_res_logos", envFetch("BRAND_FETCH_HIGH_RES_LOGOS", "false") == "true")
		},
	}
	return func(field string) any {
		for _, setting := range lockingEnvironment {
			if setting.field == field && envPresent(setting.env) {
				return envValue(setting.env)
			}
		}
		return presenceOf(saved[field]())
	}
}

// Setting.integer_from_env
func integerFromEnv(name string) any {
	value, ok := os.LookupEnv(name)
	if !ok || rubyBlank(value) {
		return nil
	}
	return rubyToI(strings.TrimSpace(value))
}

func isTrueSetting(value any) bool {
	return value == true || value == "true"
}

// Provider::Openai.json_mode
func openaiJSONMode(settings railsSettings) *string {
	for _, mode := range []any{envValue("LLM_JSON_MODE"), settings.str("openai_json_mode", envValue("LLM_JSON_MODE"))} {
		if text, ok := mode.(string); ok && slices.Contains(openaiJSONModes, text) {
			return &text
		}
	}
	return nil
}

// Setting.onboarding_state
func onboardingState(settings railsSettings) any {
	fallback := defaultOnboardingState()
	value := settings.str("onboarding_state", fallback)
	if !rubyPresent(value) && settings.boolean("require_invite_for_signup", false) {
		return "invite_only"
	}
	if rubyPresent(value) {
		return value
	}
	return fallback
}

func defaultOnboardingState() string {
	if value := os.Getenv("ONBOARDING_STATE"); slices.Contains(onboardingStates, value) {
		return value
	}
	return "open"
}
