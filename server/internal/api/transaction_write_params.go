package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// writeBody is the JSON body of a write as Rails' params hold it: numbers
// as json.Number, and nils dropped from arrays (deep munge).
type writeBody map[string]any

type writeBodyKey struct{}

func writeBodyFrom(ctx context.Context) writeBody {
	return ctx.Value(writeBodyKey{}).(writeBody)
}

// transactionWriteRoute runs a transaction write the way Api::V1::BaseController
// does before the action: the CSRF check, then the session. Requests whose
// params Go does not read as Rails would (a query string, a body that is not
// a JSON object) go to Rails, as does every write when Go cannot enqueue jobs.
func (s *Server) transactionWriteRoute(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.rails == nil {
			internalError(w, r, errNoRails)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			internalError(w, r, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		body, ok := parseWriteBody(r, raw)
		if !ok || s.jobs == nil || strings.Contains(r.PathValue("id"), ".") || r.URL.RawQuery != "" || r.Header.Get("Forwarded") != "" {
			s.rails.ServeHTTP(w, r)
			return
		}
		passed, err := s.csrfCheck(w, r, body["authenticity_token"])
		if err != nil {
			internalError(w, r, err)
			return
		}
		if !passed {
			return
		}
		current, err := s.loadCurrent(r)
		if errors.Is(err, errUnauthenticated) {
			s.deleteSessionTokenCookie(w, r)
			writeError(w, http.StatusUnauthorized, msgUnauthenticated)
			return
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), currentKey{}, current)
		ctx = context.WithValue(ctx, writeBodyKey{}, body)
		next(w, r.WithContext(ctx))
	})
}

// handToRails passes a write Go decided not to answer to Rails, before Go
// wrote anything, without the session cookie Go already set.
func (s *Server) handToRails(w http.ResponseWriter, r *http.Request) {
	w.Header().Del("Set-Cookie")
	s.rails.ServeHTTP(w, r)
}

// Authentication#find_session_by_cookie deletes a session_token cookie that
// names no active session.
func (s *Server) deleteSessionTokenCookie(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(sessionTokenCookie); err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionTokenCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0),
		SameSite: http.SameSiteLaxMode, Secure: s.config.SecureCookies,
	})
}

var jsonMediaTypes = []string{"application/json", "text/x-json", "application/jsonrequest"}

func parseWriteBody(r *http.Request, raw []byte) (writeBody, bool) {
	if len(raw) == 0 {
		return writeBody{}, true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !containsFold(jsonMediaTypes, mediaType) || !utf8.Valid(raw) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil || decoder.More() {
		return nil, false
	}
	object, ok := deepMunge(value).(map[string]any)
	if !ok {
		return nil, false
	}
	return object, true
}

func containsFold(list []string, value string) bool {
	for _, item := range list {
		if strings.EqualFold(item, value) {
			return true
		}
	}
	return false
}

// deepMunge is ActionDispatch's NoNilParamEncoder: nils go from arrays.
func deepMunge(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			v[key] = deepMunge(item)
		}
		return v
	case []any:
		kept := make([]any, 0, len(v))
		for _, item := range v {
			if item != nil {
				kept = append(kept, deepMunge(item))
			}
		}
		return kept
	default:
		return v
	}
}

func (b writeBody) has(name string) bool {
	_, ok := b[name]
	return ok
}

// text is BaseController#text_param.
func (b writeBody) text(name string) (string, error) {
	value, ok := b[name].(string)
	if !ok {
		return "", invalidParam(name)
	}
	return value, nil
}

// boolean is BaseController#boolean_param.
func (b writeBody) boolean(name string) (bool, error) {
	value, ok := b[name].(bool)
	if !ok {
		return false, invalidParam(name)
	}
	return value, nil
}

var amountPattern = regexp.MustCompile(`^-?[0-9]{1,15}(\.[0-9]{1,4})?$`)

// amount is BaseController#amount_param.
func (b writeBody) amount(name string) (decimal.Decimal, error) {
	text := paramToS(b[name])
	if !amountPattern.MatchString(text) {
		return decimal.Decimal{}, invalidParam(name)
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, invalidParam(name)
	}
	return value, nil
}

var plainISODate = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)

// date is BaseController#date_param: nil when blank. Date.iso8601 takes
// more forms than YYYY-MM-DD (week and ordinal dates, times); those go to
// Rails, unless they have no digit at all.
func (b writeBody) date(name string) (*Date, error) {
	value := b[name]
	if !paramPresent(value) {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok {
		return nil, invalidParam(name)
	}
	if !strings.ContainsAny(text, "0123456789") {
		return nil, invalidParam(name)
	}
	if !plainISODate.MatchString(text) {
		return nil, errServedByRails
	}
	parsed, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return nil, invalidParam(name)
	}
	return &Date{parsed}, nil
}

// list is BaseController#list_param without an allowed list.
func (b writeBody) list(name string) ([]string, error) {
	value := b[name]
	if !paramPresent(value) {
		return []string{}, nil
	}
	items, ok := value.([]any)
	if !ok {
		return nil, invalidParam(name)
	}
	result := []string{}
	seen := map[string]bool{}
	for _, item := range items {
		text, ok := item.(string)
		if !ok {
			return nil, invalidParam(name)
		}
		if !seen[text] {
			seen[text] = true
			result = append(result, text)
		}
	}
	return result, nil
}

// paramPresent is Object#present? for a JSON param.
func paramPresent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return !rubyBlank(v)
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}

// paramUUID is the id Active Record finds for value.to_s, if any.
func paramUUID(value any) (string, bool) {
	return railsUUID(paramToS(value))
}

// paramToS is #to_s of a JSON param, for the values whose text matters;
// arrays and hashes give a text that is no number and no id.
func paramToS(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		text := v.String()
		if !strings.ContainsAny(text, ".eE") {
			return text
		}
		f, err := v.Float64()
		if err != nil {
			return "\x00float"
		}
		return rubyFloatToS(f)
	default:
		return "\x00collection"
	}
}

// rubyFloatToS is Float#to_s.
func rubyFloatToS(f float64) string {
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	abs := math.Abs(f)
	if abs >= 1e16 || abs < 1e-4 {
		text := strconv.FormatFloat(f, 'e', -1, 64)
		mantissa, exponent, _ := strings.Cut(text, "e")
		if !strings.Contains(mantissa, ".") {
			mantissa += ".0"
		}
		return mantissa + "e" + exponent
	}
	text := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

// writeParamFailure answers a param error as Rails' rescue_from does, or
// hands the request to Rails.
func (s *Server) writeParamFailure(w http.ResponseWriter, r *http.Request, err error) {
	var param paramError
	switch {
	case errors.As(err, &param):
		writeError(w, http.StatusUnprocessableEntity, param.Error())
	case errors.Is(err, errServedByRails):
		s.handToRails(w, r)
	default:
		internalError(w, r, err)
	}
}
