package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/categorize"
	"github.com/guusli/visst/server/internal/scheduler"
	"github.com/guusli/visst/server/internal/store"
)

const (
	msgOpenAIModelMissing = "OpenAI model is required when custom URI base is configured"
	msgInvalidSyncTime    = "Invalid sync time format. Please use HH:MM format (e.g., 02:30)."
	maxSettingNumber      = 1_000_000
)

var settingTexts = []string{"openai_access_token", "openai_uri_base", "openai_model", "brand_fetch_client_id"}

// settingChange is a setting and its new value.
type settingChange struct {
	field string
	value any
}

// updateServerSettings changes the settings of the whole server.
func (s *Server) updateServerSettings(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	params := req.params
	current := currentFrom(r.Context())
	managesServer, err := s.managesServer(r, current.User.Role)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !managesServer {
		writeError(w, http.StatusForbidden, msgNotServerManager)
		return
	}
	settings, err := s.loadRailsSettings(r.Context())
	if err != nil {
		internalError(w, r, err)
		return
	}
	changes, err := requestedSettingChanges(params, settings, familyTimezone(current))
	var validation validationError
	switch {
	case errors.As(err, &validation):
		writeError(w, http.StatusUnprocessableEntity, validation.message)
		return
	case err != nil:
		writeError(w, http.StatusUnprocessableEntity, err.Error())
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

// requestedSettingChanges checks every change before any is saved.
func requestedSettingChanges(params writeParams, settings railsSettings, timezone string) ([]settingChange, error) {
	for _, setting := range lockingEnvironment {
		if envPresent(setting.env) && params.has(setting.field) {
			return nil, paramError{name: setting.field}
		}
	}
	var changes []settingChange
	for _, field := range []string{"auto_sync_enabled", "market_data_sync_enabled", "brand_fetch_high_res_logos"} {
		if !params.has(field) {
			continue
		}
		value, ok := params.boolValue(field)
		if !ok {
			return nil, paramError{name: field}
		}
		changes = append(changes, settingChange{field, value})
	}
	for _, schedule := range []string{"auto_sync", "market_data_sync"} {
		field := schedule + "_time"
		if !params.has(field) {
			continue
		}
		value, ok := params.stringValue(field)
		if !ok || !scheduler.ValidSyncTime(value) {
			return nil, validationError{message: msgInvalidSyncTime}
		}
		changes = append(changes, settingChange{field, rubyStrip(value)}, settingChange{schedule + "_timezone", timezone})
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
	value, ok := params.stringValue(field)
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
	value, ok := params.stringValue(field)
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
		return validationError{message: msgOpenAIModelMissing}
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

// settingPayload is a value as the settings table holds it: YAML, and an
// access token encrypted before that.
func settingPayload(change settingChange) (string, error) {
	value := change.value
	if text, ok := value.(string); ok && change.field == "openai_access_token" {
		encrypted, err := categorize.EncryptSetting(text, os.Getenv("SECRET_KEY_BASE"))
		if err != nil {
			return "", fmt.Errorf("encrypt %s: %w", change.field, err)
		}
		value = encrypted
	}
	if value == nil {
		return "---\n", nil
	}
	// A JSON scalar is YAML too, and a quoted string is read back as a string
	// whatever it says.
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("encode %s: %w", change.field, err)
	}
	return "--- " + string(encoded) + "\n", nil
}

func familyTimezone(current *Current) string {
	if current.Family.Timezone == nil || rubyBlank(*current.Family.Timezone) {
		return "UTC"
	}
	return *current.Family.Timezone
}

// saveSettings writes each setting that differs from what is saved.
func (s *Server) saveSettings(ctx context.Context, changes []settingChange) error {
	now := pgTimestamp(time.Now())
	return s.inTx(ctx, func(q *store.Queries) error {
		for _, change := range changes {
			payload, err := settingPayload(change)
			if err != nil {
				return err
			}
			if err := saveSetting(ctx, q, change.field, payload, now); err != nil {
				return err
			}
		}
		return nil
	})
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
