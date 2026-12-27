package categorize

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Env is what the jobs read besides the database: the process environment
// (Provider::Openai reads ENV before the settings page) and the clock.
// CheckRequest, when set, may refuse a request to the AI server (the
// comparison tools allow only their fake).
type Env struct {
	Getenv       func(string) string
	CheckRequest func(*http.Request) error
	Now          func() time.Time
}

func (e Env) getenv(name string) string {
	if e.Getenv == nil {
		return os.Getenv(name)
	}
	return e.Getenv(name)
}

func (e Env) now() time.Time {
	if e.Now == nil {
		return time.Now()
	}
	return e.Now()
}

const (
	defaultModel          = "gpt-4.1"
	defaultRequestTimeout = 60
	minRequestTimeout     = 1
	defaultItemsPerCall   = 25
	defaultURIBase        = "https://api.openai.com/"
)

var jsonModes = []string{"strict", "json_object", "none"}

// providerConfig is Provider::Openai's class-level configuration.
type providerConfig struct {
	accessToken     string
	uriBase         string
	configuredModel string
	jsonMode        string
	requestTimeout  int64
	itemsPerCall    int64
	extraHeaders    []member
}

// Provider::Openai.configured?
func (p *providerConfig) configured() bool {
	return p.accessToken != "" && !(customEndpoint(p.uriBase) && p.configuredModel == "")
}

func (p *providerConfig) model() string {
	if p.configuredModel != "" {
		return p.configuredModel
	}
	return defaultModel
}

var hostedAPIHost = regexp.MustCompile(`^(?:[a-z0-9-]+\.)?api\.openai\.com$`)

// Provider::Openai.custom_endpoint?
func customEndpoint(uriBase string) bool {
	if uriBase == "" {
		return false
	}
	u, err := url.Parse(uriBase)
	if err != nil {
		return true
	}
	port := u.Port()
	if port == "" && u.Scheme == "https" {
		port = "443"
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	hosted := u.Scheme == "https" && hostedAPIHost.MatchString(strings.ToLower(u.Hostname())) && port == "443" && (path == "" || path == "/v1")
	return !hosted
}

// loadProviderConfig reads Provider::Openai's settings: ENV wins over the
// settings table (rails-settings-cached, YAML values; the access token
// encrypted with a key from SECRET_KEY_BASE).
func loadProviderConfig(ctx context.Context, db DB, env Env) (*providerConfig, error) {
	stored, err := loadSettings(ctx, db)
	if err != nil {
		return nil, err
	}
	p := &providerConfig{}
	token := presence(env.getenv("OPENAI_ACCESS_TOKEN"))
	if token == "" {
		raw, err := stringSetting(stored, "openai_access_token", env.getenv("OPENAI_ACCESS_TOKEN"))
		if err != nil {
			return nil, err
		}
		if token, err = decryptSetting(raw, env.getenv("SECRET_KEY_BASE")); err != nil {
			return nil, err
		}
		token = presence(token)
	}
	p.accessToken = token
	for _, field := range []struct {
		env, setting string
		target       *string
	}{
		{"OPENAI_URI_BASE", "openai_uri_base", &p.uriBase},
		{"OPENAI_MODEL", "openai_model", &p.configuredModel},
	} {
		value := presence(env.getenv(field.env))
		if value == "" {
			stored, err := stringSetting(stored, field.setting, env.getenv(field.env))
			if err != nil {
				return nil, err
			}
			value = presence(stored)
		}
		*field.target = value
	}
	if mode := env.getenv("LLM_JSON_MODE"); mode != "auto" {
		storedMode, err := stringSetting(stored, "openai_json_mode", mode)
		if err != nil {
			return nil, err
		}
		for _, candidate := range []string{mode, storedMode} {
			if contains(jsonModes, candidate) {
				p.jsonMode = candidate
				break
			}
		}
	}
	timeout, ok := positiveInteger(env.getenv("OPENAI_REQUEST_TIMEOUT"))
	if !ok {
		timeout, ok = integerSetting(stored, "openai_request_timeout", env.getenv("OPENAI_REQUEST_TIMEOUT"))
	}
	if !ok {
		timeout = defaultRequestTimeout
	}
	p.requestTimeout = max(timeout, minRequestTimeout)
	items, ok := positiveInteger(env.getenv("LLM_MAX_ITEMS_PER_CALL"))
	if !ok {
		items, ok = integerSetting(stored, "llm_max_items_per_call", env.getenv("LLM_MAX_ITEMS_PER_CALL"))
	}
	if !ok {
		items = defaultItemsPerCall
	}
	p.itemsPerCall = items
	p.extraHeaders = extraHeaders(env.getenv("OPENAI_EXTRA_HEADERS"))
	return p, nil
}

func presence(s string) string {
	if rubyBlank(s) {
		return ""
	}
	return s
}

type settingValue struct {
	value   any
	present bool
}

// loadSettings reads the settings rows the provider uses. A blank value
// counts as unset, as rails-settings-cached reads it.
func loadSettings(ctx context.Context, db DB) (map[string]settingValue, error) {
	rows, err := db.Query(ctx, `SELECT var, value FROM settings WHERE var IN ('openai_access_token', 'openai_uri_base',
		'openai_model', 'openai_json_mode', 'openai_request_timeout', 'llm_max_items_per_call')`)
	if err != nil {
		return nil, fmt.Errorf("load settings: %w", err)
	}
	defer rows.Close()
	settings := map[string]settingValue{}
	for rows.Next() {
		var name string
		var payload *string
		if err := rows.Scan(&name, &payload); err != nil {
			return nil, fmt.Errorf("load settings: %w", err)
		}
		if payload == nil || rubyBlank(*payload) {
			continue
		}
		var value any
		if err := yaml.Unmarshal([]byte(*payload), &value); err != nil {
			return nil, fmt.Errorf("setting %s: %w", name, err)
		}
		if value != nil {
			settings[name] = settingValue{value: value, present: true}
		}
	}
	return settings, rows.Err()
}

// stringSetting is a string field: the stored value, else its default
// (the environment variable as Rails booted with it).
func stringSetting(settings map[string]settingValue, name, fallback string) (string, error) {
	stored, ok := settings[name]
	if !ok {
		return fallback, nil
	}
	text, isString := stored.value.(string)
	if !isString {
		return "", fmt.Errorf("setting %s is not a string", name)
	}
	return text, nil
}

// integerSetting is an integer field read through positive_integer: the
// stored value (#to_i of a string), else Setting.integer_from_env.
func integerSetting(settings map[string]settingValue, name, fallback string) (int64, bool) {
	stored, ok := settings[name]
	if !ok {
		if presence(strings.TrimSpace(fallback)) == "" {
			return 0, false
		}
		return positiveInteger(strconv.FormatInt(rubyToI(fallback), 10))
	}
	switch v := stored.value.(type) {
	case int:
		return positiveInteger(strconv.Itoa(v))
	case string:
		return positiveInteger(strconv.FormatInt(rubyToI(v), 10))
	case float64:
		return positiveInteger(strconv.FormatInt(int64(v), 10))
	}
	return 0, false
}

var strictInteger = regexp.MustCompile(`^[+-]?[0-9]+(?:_[0-9]+)*$`)

// positive_integer: Integer(value.to_s.strip, 10, exception: false), when
// positive.
func positiveInteger(value string) (int64, bool) {
	text := strings.Trim(value, " \t\n\v\f\r\x00")
	if !strictInteger.MatchString(text) {
		return 0, false
	}
	n, err := strconv.ParseInt(strings.ReplaceAll(text, "_", ""), 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// rubyToI is String#to_i.
func rubyToI(s string) int64 {
	s = strings.TrimLeft(s, " \t\n\v\f\r")
	negative := false
	if s != "" && (s[0] == '-' || s[0] == '+') {
		negative = s[0] == '-'
		s = s[1:]
	}
	var n int64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' && i > 0 && i+1 < len(s) && isDigit(s[i-1]) && isDigit(s[i+1]) {
			continue
		}
		if !isDigit(c) {
			break
		}
		n = n*10 + int64(c-'0')
	}
	if negative {
		return -n
	}
	return n
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// Provider::Openai.extra_headers: a JSON object from OPENAI_EXTRA_HEADERS,
// values to_s, blank ones dropped; anything else is ignored.
func extraHeaders(raw string) []member {
	if rubyBlank(raw) {
		return nil
	}
	value, err := parseRubyJSON(raw)
	if err != nil {
		return nil
	}
	var pairs orderedObject
	switch v := value.(type) {
	case orderedObject:
		pairs = v
	case []any:
		// Array#to_h of [key, value] pairs.
		for _, item := range v {
			pair, ok := item.([]any)
			if !ok || len(pair) != 2 {
				return nil
			}
			key, isString := pair[0].(string)
			if !isString {
				key = rubyToS(pair[0])
			}
			pairs = pairs.set(key, pair[1])
		}
	default:
		return nil
	}
	var headers []member
	for _, pair := range pairs {
		text := rubyToS(pair.value)
		if rubyBlank(text) {
			continue
		}
		headers = append(headers, member{pair.key, text})
	}
	return headers
}

var settingKeys sync.Map

// decryptSetting is Setting's decrypt_setting: the value the
// MessageEncryptor keyed from SECRET_KEY_BASE decrypts, else the value as
// stored.
func decryptSetting(value, secretKeyBase string) (string, error) {
	if rubyBlank(value) {
		return value, nil
	}
	parts := strings.Split(value, "--")
	if len(parts) != 3 || strings.ContainsAny(value, "\r\n") {
		return value, nil
	}
	decoded := make([][]byte, 3)
	for i, part := range parts {
		data, err := base64.StdEncoding.Strict().DecodeString(part)
		if err != nil {
			return value, nil
		}
		decoded[i] = data
	}
	if secretKeyBase == "" {
		return "", errors.New("the stored OpenAI token is encrypted and SECRET_KEY_BASE is not set")
	}
	key, err := settingKey(secretKeyBase)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	if len(decoded[1]) == 0 || len(decoded[2]) != 16 {
		return value, nil
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, len(decoded[1]))
	if err != nil {
		return value, nil
	}
	plain, err := gcm.Open(nil, decoded[1], append(decoded[0], decoded[2]...), nil)
	if err != nil {
		return value, nil
	}
	var text string
	if err := json.Unmarshal(plain, &text); err != nil {
		return "", errors.New("the stored OpenAI token's payload is not a JSON string")
	}
	return text, nil
}

// EncryptSetting encrypts a setting the way decryptSetting reads it.
func EncryptSetting(value, secretKeyBase string) (string, error) {
	if secretKeyBase == "" {
		return "", errors.New("SECRET_KEY_BASE is not set")
	}
	key, err := settingKey(secretKeyBase)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, plain, nil)
	split := len(sealed) - gcm.Overhead()
	parts := []string{}
	for _, part := range [][]byte{sealed[:split], nonce, sealed[split:]} {
		parts = append(parts, base64.StdEncoding.EncodeToString(part))
	}
	return strings.Join(parts, "--"), nil
}

// settingKey is ActiveSupport::KeyGenerator.new(secret_key_base)
// .generate_key("setting_encryption", 32).
func settingKey(secretKeyBase string) ([]byte, error) {
	if key, ok := settingKeys.Load(secretKeyBase); ok {
		return key.([]byte), nil
	}
	key, err := pbkdf2.Key(sha256.New, secretKeyBase, []byte("setting_encryption"), 1<<16, 32)
	if err != nil {
		return nil, err
	}
	settingKeys.Store(secretKeyBase, key)
	return key, nil
}
