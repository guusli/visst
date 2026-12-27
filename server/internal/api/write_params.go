package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/big"
	"mime"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shopspring/decimal"
)

// writeParams is the JSON body of a write as Rails' params hold it: numbers
// as json.Number, so they can be spelled as Ruby would, and nils dropped
// from arrays (deep munge).
type writeParams map[string]any

// Ruby's JSON parser refuses documents nested deeper than this.
const maxJSONNesting = 100

// Mime::JSON and its synonyms, the bodies Rails parses as JSON.
var jsonMediaTypes = []string{"application/json", "text/x-json", "application/jsonrequest"}

var unpairedSurrogateEscape = regexp.MustCompile(`\\u[dD][89a-fA-F]`)

// parseWriteParams reads the body as Rails' params only when Go reads it
// exactly as Rails does: an empty body, or a JSON object. Anything else (a
// form or another type, an array, invalid UTF-8, NUL bytes Postgres
// refuses, lone surrogates, deeper nesting than Ruby's parser takes) is not
// ok, and goes to Rails.
func parseWriteParams(r *http.Request, body []byte) (writeParams, bool) {
	if r.URL.RawQuery != "" {
		return nil, false
	}
	if len(body) == 0 {
		return writeParams{}, true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !slices.Contains(jsonMediaTypes, mediaType) {
		return nil, false
	}
	if !utf8.Valid(body) || bytes.Contains(body, []byte(`\u0000`)) || unpairedSurrogateEscape.Match(body) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) || jsonDepth(body) > maxJSONNesting {
		return nil, false
	}
	object, ok := deepMunge(value).(map[string]any)
	if !ok {
		return nil, false
	}
	return object, true
}

func jsonDepth(body []byte) int {
	decoder := json.NewDecoder(bytes.NewReader(body))
	depth, deepest := 0, 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return deepest
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
			deepest = max(deepest, depth)
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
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

func (p writeParams) has(name string) bool {
	_, ok := p[name]
	return ok
}

func (p writeParams) isNull(name string) bool {
	value, ok := p[name]
	return ok && value == nil
}

// blank is Object#blank? on a param.
func (p writeParams) blank(name string) bool {
	return !paramPresent(p[name])
}

// text is BaseController#text_param.
func (p writeParams) text(name string) (string, error) {
	value, ok := p[name].(string)
	if !ok {
		return "", invalidParam(name)
	}
	return value, nil
}

// stringValue is the param when it is a string.
func (p writeParams) stringValue(name string) (string, bool) {
	value, ok := p[name].(string)
	return value, ok
}

// boolean is BaseController#boolean_param.
func (p writeParams) boolean(name string) (bool, error) {
	value, ok := p.boolValue(name)
	if !ok {
		return false, invalidParam(name)
	}
	return value, nil
}

// boolValue is the param when it is true or false.
func (p writeParams) boolValue(name string) (bool, bool) {
	value, ok := p[name].(bool)
	return value, ok
}

// number is the param when it is a JSON number.
func (p writeParams) number(name string) (json.Number, bool) {
	value, ok := p[name].(json.Number)
	return value, ok
}

func isIntegerLiteral(number json.Number) bool {
	return !strings.ContainsAny(string(number), ".eE")
}

var amountPattern = regexp.MustCompile(`^-?[0-9]{1,15}(\.[0-9]{1,4})?$`)

// amount is BaseController#amount_param: the value's to_s must look like
// an amount, which a JSON number's can too.
func (p writeParams) amount(name string) (decimal.Decimal, error) {
	text := paramToS(p[name])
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
// more forms than YYYY-MM-DD (week and ordinal dates, times), and reads
// dates before the Gregorian reform by the Julian calendar; those go to
// Rails, unless they have no digit at all.
func (p writeParams) date(name string) (*Date, error) {
	value := p[name]
	if !paramPresent(value) {
		return nil, nil
	}
	text, ok := value.(string)
	if !ok || !strings.ContainsAny(text, "0123456789") {
		return nil, invalidParam(name)
	}
	if !plainISODate.MatchString(text) {
		return nil, invalidParam(name)
	}
	parsed, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return nil, invalidParam(name)
	}
	if parsed.Year() < 1583 {
		return nil, invalidParam(name)
	}
	return &Date{parsed}, nil
}

// requiredDate is date_param for a date that must be given.
func (p writeParams) requiredDate(name string) (Date, error) {
	date, err := p.date(name)
	if err != nil {
		return Date{}, err
	}
	if date == nil {
		return Date{}, invalidParam(name)
	}
	return *date, nil
}

// pastDate is BalanceUpdatesController#past_date.
func (p writeParams) pastDate(name string, current *Current) (Date, error) {
	date, err := p.requiredDate(name)
	if err != nil {
		return Date{}, err
	}
	if date.After(today(current.Location).Time) {
		return Date{}, invalidParam(name)
	}
	return date, nil
}

// list is BaseController#list_param without an allowed list.
func (p writeParams) list(name string) ([]string, error) {
	value := p[name]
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

// idLike is a param Rails looks up with `.to_s`: only a string can name a
// record, anything else finds nothing.
func (p writeParams) idLike(name string) (string, bool) {
	return paramUUID(p[name])
}

// nameAndColor is BaseController#name_and_color.
type nameAndColor struct {
	name  *string
	color *string
}

func (p writeParams) nameAndColor(create bool) (nameAndColor, error) {
	changes := nameAndColor{}
	if p.has("name") || create {
		name, err := p.text("name")
		if err != nil {
			return changes, err
		}
		stripped := rubyStrip(name)
		changes.name = &stripped
	}
	if p.has("color") {
		color, err := p.text("color")
		if err != nil {
			return changes, err
		}
		changes.color = &color
	}
	return changes, nil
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
		return rubyNumberToS(v.String())
	default:
		return "\x00collection"
	}
}

// rubyNumberToS spells a JSON number as Ruby's JSON parser makes it: an
// Integer, or a Float.
func rubyNumberToS(number string) string {
	if !strings.ContainsAny(number, ".eE") {
		if n, ok := new(big.Int).SetString(number, 10); ok {
			return n.String()
		}
		return number
	}
	f, err := strconv.ParseFloat(number, 64)
	if err != nil && !math.IsInf(f, 0) {
		return "\x00float"
	}
	return rubyFloatToS(f)
}

// rubyFloatToS is Float#to_s.
func rubyFloatToS(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0 && math.Signbit(f):
		return "-0.0"
	case f == 0:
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
