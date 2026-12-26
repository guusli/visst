package categorize

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// BayesSettings is Family::BayesSettings: families.bayes_settings over the
// defaults.
type BayesSettings struct {
	ExcludedCategoryIDs     []string
	SkipSelfLabels          bool
	SelfLabelGraceDays      int64
	ExcludeTransfers        bool
	MaxTrainingTransactions int64
	IncludeNotes            bool
	WordSplit               string
	DropNumbers             bool
	KeepSingleChars         bool
	DropCodes               bool
	SpreadFilter            bool
	SpreadMargin            float64
	Bigrams                 bool
	MerchantNameWords       bool
	AmountField             bool
	AmountByDirection       bool
	AccountField            bool
	MerchantField           bool
	LockSimilarMerchants    bool
	SimilarThreshold        float64
	SimilarMinNeighbours    int64
	SimilarCommonShare      float64
	SimilarSkipSelf         bool
	SimilarSelfGraceDays    int64
	Complement              bool
	Smoothing               float64
	Prior                   bool
	Binary                  bool
	SeparateFields          bool
	Threshold               float64
	MinCategoryExamples     int64
	LockResults             bool

	stored []member
}

type settingKind int

const (
	kindBool settingKind = iota
	kindInt
	kindFloat
	kindList
	kindChoice
)

type settingField struct {
	key        string
	kind       settingKind
	def        any
	min, max   float64
	choices    []string
	boolField  func(*BayesSettings) *bool
	intField   func(*BayesSettings) *int64
	floatField func(*BayesSettings) *float64
}

func boolSetting(key string, def bool, field func(*BayesSettings) *bool) settingField {
	return settingField{key: key, kind: kindBool, def: def, boolField: field}
}

func intSetting(key string, def int64, min, max float64, field func(*BayesSettings) *int64) settingField {
	return settingField{key: key, kind: kindInt, def: def, min: min, max: max, intField: field}
}

func floatSetting(key string, def, min, max float64, field func(*BayesSettings) *float64) settingField {
	return settingField{key: key, kind: kindFloat, def: def, min: min, max: max, floatField: field}
}

// bayesFields are Family::BayesSettings::DEFAULTS in their order, with
// RANGES and CHOICES.
var bayesFields = []settingField{
	{key: "excluded_category_ids", kind: kindList},
	boolSetting("skip_self_labels", true, func(s *BayesSettings) *bool { return &s.SkipSelfLabels }),
	intSetting("self_label_grace_days", 90, 1, 3650, func(s *BayesSettings) *int64 { return &s.SelfLabelGraceDays }),
	boolSetting("exclude_transfers", false, func(s *BayesSettings) *bool { return &s.ExcludeTransfers }),
	intSetting("max_training_transactions", 5000, 100, 20000, func(s *BayesSettings) *int64 { return &s.MaxTrainingTransactions }),
	boolSetting("include_notes", true, func(s *BayesSettings) *bool { return &s.IncludeNotes }),
	{key: "word_split", kind: kindChoice, def: "ascii", choices: []string{"ascii", "unicode", "symbols"}},
	boolSetting("drop_numbers", false, func(s *BayesSettings) *bool { return &s.DropNumbers }),
	boolSetting("keep_single_chars", true, func(s *BayesSettings) *bool { return &s.KeepSingleChars }),
	boolSetting("drop_codes", false, func(s *BayesSettings) *bool { return &s.DropCodes }),
	boolSetting("spread_filter", false, func(s *BayesSettings) *bool { return &s.SpreadFilter }),
	floatSetting("spread_margin", 0.1, 0.0, 0.9, func(s *BayesSettings) *float64 { return &s.SpreadMargin }),
	boolSetting("bigrams", false, func(s *BayesSettings) *bool { return &s.Bigrams }),
	boolSetting("merchant_name_words", true, func(s *BayesSettings) *bool { return &s.MerchantNameWords }),
	boolSetting("amount_field", false, func(s *BayesSettings) *bool { return &s.AmountField }),
	boolSetting("amount_by_direction", true, func(s *BayesSettings) *bool { return &s.AmountByDirection }),
	boolSetting("account_field", false, func(s *BayesSettings) *bool { return &s.AccountField }),
	boolSetting("merchant_field", false, func(s *BayesSettings) *bool { return &s.MerchantField }),
	boolSetting("lock_similar_merchants", false, func(s *BayesSettings) *bool { return &s.LockSimilarMerchants }),
	floatSetting("similar_threshold", 0.9, 0.5, 0.99, func(s *BayesSettings) *float64 { return &s.SimilarThreshold }),
	intSetting("similar_min_neighbours", 2, 1, 3, func(s *BayesSettings) *int64 { return &s.SimilarMinNeighbours }),
	floatSetting("similar_common_share", 0.2, 0.01, 1.0, func(s *BayesSettings) *float64 { return &s.SimilarCommonShare }),
	boolSetting("similar_skip_self", true, func(s *BayesSettings) *bool { return &s.SimilarSkipSelf }),
	intSetting("similar_self_grace_days", 90, 1, 3650, func(s *BayesSettings) *int64 { return &s.SimilarSelfGraceDays }),
	boolSetting("complement", false, func(s *BayesSettings) *bool { return &s.Complement }),
	floatSetting("smoothing", 1.0, 0.001, 10.0, func(s *BayesSettings) *float64 { return &s.Smoothing }),
	boolSetting("prior", false, func(s *BayesSettings) *bool { return &s.Prior }),
	boolSetting("binary", false, func(s *BayesSettings) *bool { return &s.Binary }),
	boolSetting("separate_fields", false, func(s *BayesSettings) *bool { return &s.SeparateFields }),
	floatSetting("threshold", 0.7, 0.05, 0.99, func(s *BayesSettings) *float64 { return &s.Threshold }),
	intSetting("min_category_examples", 5, 1, 100, func(s *BayesSettings) *int64 { return &s.MinCategoryExamples }),
	boolSetting("lock_results", false, func(s *BayesSettings) *bool { return &s.LockResults }),
}

var (
	plainInteger = regexp.MustCompile(`^[ \t\n\v\f\r]*[+-]?(?:0|[1-9][0-9]*)[ \t\n\v\f\r]*$`)
	plainFloat   = regexp.MustCompile(`^[ \t\n\v\f\r]*[+-]?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?[ \t\n\v\f\r]*$`)
)

// errUnsureSetting marks a stored value Go might not coerce as Ruby does:
// the job goes to Rails.
type errUnsureSetting struct{ key string }

func (e errUnsureSetting) Error() string {
	return fmt.Sprintf("bayes setting %s holds a value Go does not read as Ruby does", e.key)
}

// ParseBayesSettings is Family::BayesSettings.new(families.bayes_settings).
// A value Go is not sure to read as Ruby does is an error.
func ParseBayesSettings(raw []byte) (BayesSettings, error) {
	settings := BayesSettings{}
	var stored map[string]any
	if len(raw) > 0 && string(raw) != "null" {
		decoder := json.NewDecoder(strings.NewReader(string(raw)))
		decoder.UseNumber()
		if err := decoder.Decode(&stored); err != nil {
			return settings, errUnsureSetting{"(column)"}
		}
	}
	for _, field := range bayesFields {
		value, present := stored[field.key]
		if err := settings.apply(field, value, present); err != nil {
			return settings, err
		}
		if stored := settings.storedValue(field); stored != nil {
			settings.stored = append(settings.stored, member{field.key, stored})
		}
	}
	return settings, nil
}

func (s *BayesSettings) apply(field settingField, value any, present bool) error {
	switch field.kind {
	case kindBool:
		*field.boolField(s) = field.def.(bool)
		if present {
			*field.boolField(s) = activeModelBoolean(value)
		}
	case kindInt:
		number, err := coerceInteger(field, value, present)
		if err != nil {
			return err
		}
		*field.intField(s) = number
	case kindFloat:
		number, err := coerceFloat(field, value, present)
		if err != nil {
			return err
		}
		*field.floatField(s) = number
	case kindList:
		list, err := coerceList(field.key, value)
		if err != nil {
			return err
		}
		s.ExcludedCategoryIDs = list
	case kindChoice:
		s.WordSplit = field.def.(string)
		if text, ok := value.(string); ok && slices.Contains(field.choices, text) {
			s.WordSplit = text
		}
	}
	return nil
}

// activeModelBoolean is ActiveModel::Type::Boolean.new.cast(value) ? true : false.
func activeModelBoolean(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case json.Number:
		return !plainInteger.MatchString(string(v)) || strings.Trim(string(v), "+-0") != ""
	case string:
		switch v {
		case "", "0", "f", "F", "false", "FALSE", "off", "OFF":
			return false
		}
	}
	return true
}

func coerceInteger(field settingField, value any, present bool) (int64, error) {
	def := field.def.(int64)
	if !present {
		return def, nil
	}
	var text string
	switch v := value.(type) {
	case json.Number:
		if !plainInteger.MatchString(string(v)) {
			return def, nil
		}
		text = string(v)
	case string:
		if !plainInteger.MatchString(v) {
			return 0, errUnsureSetting{field.key}
		}
		text = v
	default:
		return def, nil
	}
	number, err := strconv.ParseInt(strings.TrimSpace(text), 10, 64)
	if err != nil {
		return 0, errUnsureSetting{field.key}
	}
	return int64(math.Max(field.min, math.Min(field.max, float64(number)))), nil
}

func coerceFloat(field settingField, value any, present bool) (float64, error) {
	def := field.def.(float64)
	if !present {
		return def, nil
	}
	var text string
	switch v := value.(type) {
	case json.Number:
		text = string(v)
	case string:
		text = v
	default:
		return def, nil
	}
	if !plainFloat.MatchString(text) {
		return 0, errUnsureSetting{field.key}
	}
	number, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
	if err != nil || math.IsInf(number, 0) {
		return 0, errUnsureSetting{field.key}
	}
	return math.Max(field.min, math.Min(field.max, number)), nil
}

// coerceList is Array(value).map(&:to_s).reject(&:blank?).uniq.sort.
func coerceList(key string, value any) ([]string, error) {
	var items []any
	switch v := value.(type) {
	case nil:
		return []string{}, nil
	case []any:
		items = v
	case map[string]any:
		return nil, errUnsureSetting{key}
	default:
		items = []any{v}
	}
	list := []string{}
	for _, item := range items {
		var text string
		switch v := item.(type) {
		case string:
			text = v
		case json.Number:
			if strings.ContainsAny(string(v), ".eE") {
				return nil, errUnsureSetting{key}
			}
			text = string(v)
		case bool:
			text = strconv.FormatBool(v)
		case nil:
			continue
		default:
			return nil, errUnsureSetting{key}
		}
		if rubyBlank(text) || slices.Contains(list, text) {
			continue
		}
		list = append(list, text)
	}
	sort.Strings(list)
	return list, nil
}

// storedValue is the field's value when it differs from the default (what
// to_stored keeps), else nil.
func (s *BayesSettings) storedValue(field settingField) any {
	switch field.kind {
	case kindBool:
		if v := *field.boolField(s); v != field.def.(bool) {
			return v
		}
	case kindInt:
		if v := *field.intField(s); v != field.def.(int64) {
			return v
		}
	case kindFloat:
		if v := *field.floatField(s); v != field.def.(float64) {
			return v
		}
	case kindList:
		if len(s.ExcludedCategoryIDs) > 0 {
			return s.ExcludedCategoryIDs
		}
	case kindChoice:
		if s.WordSplit != field.def.(string) {
			return s.WordSplit
		}
	}
	return nil
}

// Digest is BayesSettings#digest: SHA-256 of to_stored.sort.to_json, 12
// hex digits.
func (s BayesSettings) Digest() string {
	pairs := slices.Clone(s.stored)
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].key < pairs[j].key })
	list := make([]any, len(pairs))
	for i, pair := range pairs {
		list[i] = []any{pair.key, pair.value}
	}
	sum := sha256.Sum256(asJSON(list))
	return hex.EncodeToString(sum[:])[:12]
}
