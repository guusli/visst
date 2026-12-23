package api

import (
	"context"
	"fmt"
	"math"
	"os"

	"gopkg.in/yaml.v3"
)

// railsSettings is the settings table as rails-settings-cached reads it: each
// value is the YAML that Psych wrote, and a blank one counts as unset.
type railsSettings map[string]any

func (s *Server) loadRailsSettings(ctx context.Context) (railsSettings, error) {
	rows, err := s.queries.ListSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	settings := railsSettings{}
	for _, row := range rows {
		value, err := decodeSettingValue(row.Value)
		if err != nil {
			return nil, fmt.Errorf("setting %s: %w", row.Var, err)
		}
		settings[row.Var] = value
	}
	return settings, nil
}

func decodeSettingValue(payload *string) (any, error) {
	if payload == nil || rubyBlank(*payload) {
		return nil, nil
	}
	var value any
	if err := yaml.Unmarshal([]byte(*payload), &value); err != nil {
		return nil, err
	}
	return value, nil
}

// stored is what a field reads before its type is applied: the saved value,
// or the field's default when nothing is saved.
func (r railsSettings) stored(key string, fallback any) any {
	if value := r[key]; value != nil {
		return value
	}
	return fallback
}

// String fields hand the value back as it was saved.
func (r railsSettings) str(key string, fallback any) any {
	return r.stored(key, fallback)
}

func (r railsSettings) boolean(key string, fallback bool) bool {
	switch v := r.stored(key, fallback).(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	case int:
		return v == 1
	default:
		return false
	}
}

func (r railsSettings) integer(key string, fallback any) any {
	return rubyValueToI(r.stored(key, fallback))
}

// rubyValueToI is #to_i on what YAML or the environment gave.
func rubyValueToI(value any) any {
	switch v := value.(type) {
	case nil:
		return nil
	case int:
		return int64(v)
	case int64:
		return v
	case float64:
		return int64(math.Trunc(v))
	case string:
		return rubyToI(v)
	default:
		return value
	}
}

// envValue is ENV[name]: nil when the variable is not set.
func envValue(name string) any {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return nil
}

// envFetch is ENV.fetch(name, fallback).
func envFetch(name, fallback string) string {
	if value, ok := os.LookupEnv(name); ok {
		return value
	}
	return fallback
}

func envPresent(name string) bool {
	return rubyPresent(envValue(name))
}

// presenceOf is #presence.
func presenceOf(value any) any {
	if rubyPresent(value) {
		return value
	}
	return nil
}
