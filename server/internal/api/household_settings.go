package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/store"
)

const (
	// Setting.cache_key with cache_prefix "v1".
	railsSettingsCacheKey = "rails-settings-cached/v1"
	msgOpenAIModelMissing = "OpenAI model is required when custom URI base is configured"
	maxSettingNumber      = 1_000_000
)

// Changing these reschedules Sidekiq cron jobs, which Rails does.
var scheduleSettings = []string{"auto_sync_enabled", "auto_sync_time", "market_data_sync_enabled", "market_data_sync_time"}

var settingTexts = []string{"openai_access_token", "openai_uri_base", "openai_model", "brand_fetch_client_id"}

// A string Psych writes as a plain scalar: starts with a letter, no spaces or
// YAML indicators, not a word YAML reads as a boolean or null. Others go to
// Rails rather than reproduce Psych's quoting.
var plainYAMLString = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._/:+-]*$`)

var yamlReservedWords = []string{"y", "n", "yes", "no", "on", "off", "true", "false", "null"}

// settingChange is one Setting.field = value, in the order Rails saves them.
type settingChange struct {
	field string
	value any
}

// updateServerSettings is ServerSettingsController#update. Changes to the
// sync schedules and a new OpenAI access token (encrypted with a random IV)
// go to Rails, as does any request when Go cannot clear Rails' settings cache.
func (s *Server) updateServerSettings(w http.ResponseWriter, r *http.Request, params writeParams) {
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
	if (params.has("onboarding_state") || params.has("require_email_confirmation")) && current.User.Role != "super_admin" {
		writeError(w, http.StatusForbidden, msgNotServerManager)
		return
	}
	if slices.ContainsFunc(scheduleSettings, params.has) || s.jobs == nil {
		s.handWriteToRails(w, r)
		return
	}
	settings, err := s.loadRailsSettings(r.Context())
	if err != nil {
		internalError(w, r, err)
		return
	}
	changes, err := requestedSettingChanges(params, settings)
	var validation settingValidationError
	switch {
	case errors.As(err, &validation):
		writeError(w, http.StatusUnprocessableEntity, validation.message)
		return
	case err != nil:
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	if !goWritesSettings(changes) {
		s.handWriteToRails(w, r)
		return
	}
	if err := s.saveSettings(r.Context(), changes); err != nil {
		internalError(w, r, err)
		return
	}
	saved, err := s.loadRailsSettings(r.Context())
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, newServerSettingsJSON(saved))
}

type settingValidationError struct{ message string }

func (e settingValidationError) Error() string { return e.message }

// requestedSettingChanges checks every change before any is saved.
func requestedSettingChanges(params writeParams, settings railsSettings) ([]settingChange, error) {
	for _, setting := range lockingEnvironment {
		if envPresent(setting.env) && params.has(setting.field) {
			return nil, paramError{name: setting.field}
		}
	}
	var changes []settingChange
	for _, field := range []string{"brand_fetch_high_res_logos", "require_email_confirmation"} {
		if !params.has(field) {
			continue
		}
		value, ok := params.boolean(field)
		if !ok {
			return nil, paramError{name: field}
		}
		changes = append(changes, settingChange{field, value})
	}
	for _, field := range settingTexts {
		if !params.has(field) {
			continue
		}
		value, err := settingText(params, field)
		if err != nil {
			return nil, err
		}
		changes = append(changes, settingChange{field, value})
	}
	for _, field := range []string{"llm_max_items_per_call", "openai_request_timeout"} {
		if !params.has(field) {
			continue
		}
		value, err := settingNumber(params, field)
		if err != nil {
			return nil, err
		}
		changes = append(changes, settingChange{field, value})
	}
	if params.has("openai_json_mode") {
		value, err := settingChoice(params, "openai_json_mode", openaiJSONModes, true)
		if err != nil {
			return nil, err
		}
		changes = append(changes, settingChange{"openai_json_mode", value})
	}
	if params.has("onboarding_state") {
		value, err := settingChoice(params, "onboarding_state", onboardingStates, false)
		if err != nil {
			return nil, err
		}
		changes = append(changes, settingChange{"require_invite_for_signup", value == "invite_only"}, settingChange{"onboarding_state", value})
	}
	if err := checkOpenAI(changes, settings); err != nil {
		return nil, err
	}
	return changes, nil
}

// settingText is `params[field].nil? ? nil : text_param(field).strip.presence`.
func settingText(params writeParams, field string) (any, error) {
	if params.isNull(field) {
		return nil, nil
	}
	value, ok := params.text(field)
	if !ok {
		return nil, paramError{name: field}
	}
	stripped := rubyStrip(value)
	if rubyBlank(stripped) {
		return nil, nil
	}
	return stripped, nil
}

func settingNumber(params writeParams, field string) (any, error) {
	if params.isNull(field) {
		return nil, nil
	}
	number, ok := params.number(field)
	if !ok || !isIntegerLiteral(number) {
		return nil, paramError{name: field}
	}
	value, err := strconv.ParseInt(string(number), 10, 64)
	if err != nil || value < 1 || value > maxSettingNumber {
		return nil, paramError{name: field}
	}
	return value, nil
}

func settingChoice(params writeParams, field string, choices []string, nullable bool) (any, error) {
	if nullable && params.isNull(field) {
		return nil, nil
	}
	value, ok := params.text(field)
	if !ok || !slices.Contains(choices, value) {
		return nil, paramError{name: field}
	}
	return value, nil
}

// checkOpenAI is Setting.validate_openai_config! with what is in effect for
// the field that does not change.
func checkOpenAI(changes []settingChange, settings railsSettings) error {
	uriBase, uriChanged := changedSetting(changes, "openai_uri_base")
	model, modelChanged := changedSetting(changes, "openai_model")
	if !uriChanged && !modelChanged {
		return nil
	}
	inEffect := settingsInEffect(settings)
	if !uriChanged {
		uriBase = inEffect("openai_uri_base")
	}
	if !modelChanged {
		model = inEffect("openai_model")
	}
	uri, modelText := settingString(uriBase), settingString(model)
	if rubyPresent(uri) && customOpenAIEndpoint(uri) && !rubyPresent(modelText) {
		return settingValidationError{message: msgOpenAIModelMissing}
	}
	return nil
}

func changedSetting(changes []settingChange, field string) (any, bool) {
	for _, change := range changes {
		if change.field == field {
			return change.value, true
		}
	}
	return nil, false
}

// settingString is #to_s on a setting's value.
func settingString(value any) string {
	if value == nil {
		return ""
	}
	return fmt.Sprint(value)
}

// goWritesSettings is false when a value is one Go does not write as Rails
// does: an access token (encrypted with a random IV), a URL Ruby and Go might
// parse apart, or a string Psych would quote.
func goWritesSettings(changes []settingChange) bool {
	for _, change := range changes {
		text, ok := change.value.(string)
		if !ok {
			continue
		}
		if change.field == "openai_access_token" || !isPlainYAMLString(text) {
			return false
		}
		if change.field == "openai_uri_base" && strings.Contains(text, "@") {
			return false
		}
	}
	return true
}

func isPlainYAMLString(text string) bool {
	return plainYAMLString.MatchString(text) && !strings.HasSuffix(text, ":") &&
		!slices.Contains(yamlReservedWords, strings.ToLower(text))
}

// settingYAML is the value column rails-settings-cached writes: Ruby's to_yaml.
func settingYAML(value any) string {
	switch v := value.(type) {
	case nil:
		return "---\n"
	case bool:
		return fmt.Sprintf("--- %t\n", v)
	case int64:
		return fmt.Sprintf("--- %d\n", v)
	case string:
		return "--- " + v + "\n"
	}
	panic(fmt.Sprintf("setting value of type %T", value))
}

// saveSettings saves each change as Setting's field setter does: a new row,
// or the value when it differs. Rails' settings cache is cleared after commit.
func (s *Server) saveSettings(ctx context.Context, changes []settingChange) error {
	now := pgTimestamp(time.Now())
	err := s.inTx(ctx, func(q *store.Queries) error {
		for _, change := range changes {
			if err := saveSetting(ctx, q, change.field, settingYAML(change.value), now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.jobs.DeleteCache(ctx, railsSettingsCacheKey)
}

func saveSetting(ctx context.Context, q *store.Queries, field, value string, now pgtype.Timestamp) error {
	row, err := q.GetSettingRow(ctx, field)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := q.InsertSetting(ctx, store.InsertSettingParams{Var: field, Value: &value, Now: now}); err != nil {
			return fmt.Errorf("insert setting %s: %w", field, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("load setting %s: %w", field, err)
	}
	if row.Value != nil && *row.Value == value {
		return nil
	}
	if err := q.UpdateSetting(ctx, store.UpdateSettingParams{ID: row.ID, Value: &value, Now: now}); err != nil {
		return fmt.Errorf("update setting %s: %w", field, err)
	}
	return nil
}
