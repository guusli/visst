package ebimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The importer works on Enable Banking's JSON the way Rails does on the
// hashes JSON.parse gives: keys keep their order (Ruby hashes are ordered,
// and the stored payloads are written in that order), integers and floats
// stay apart, and the hashes are read with indifferent access.
//
// A value is nil, bool, string, Number, []any or *Object.

// Number is a JSON number as Ruby parses it: an Integer, or a Float when the
// text has a fraction or an exponent.
type Number struct {
	Text  string
	Float bool
}

func (n Number) float() float64 {
	f, err := strconv.ParseFloat(n.Text, 64)
	if err != nil {
		return math.NaN()
	}
	return f
}

// Object is a Ruby hash with string keys, in insertion order.
type Object struct {
	keys []string
	vals map[string]any
}

func NewObject() *Object { return &Object{vals: map[string]any{}} }

func (o *Object) Keys() []string {
	if o == nil {
		return nil
	}
	return o.keys
}

func (o *Object) Len() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

func (o *Object) Has(key string) bool {
	if o == nil {
		return false
	}
	_, ok := o.vals[key]
	return ok
}

func (o *Object) Get(key string) any {
	if o == nil {
		return nil
	}
	return o.vals[key]
}

// Set is Hash#[]=: a new key goes last, an existing one keeps its place.
func (o *Object) Set(key string, value any) *Object {
	if _, ok := o.vals[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.vals[key] = value
	return o
}

func (o *Object) Delete(key string) {
	if _, ok := o.vals[key]; !ok {
		return
	}
	delete(o.vals, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i:i], o.keys[i+1:]...)
			return
		}
	}
}

// Clone is a deep copy.
func (o *Object) Clone() *Object {
	if o == nil {
		return nil
	}
	return cloneValue(o).(*Object)
}

// Except is Hash#except.
func (o *Object) Except(keys ...string) *Object {
	out := o.Clone()
	if out == nil {
		out = NewObject()
	}
	for _, key := range keys {
		out.Delete(key)
	}
	return out
}

// Merge is Hash#merge: other's keys win, new ones go last.
func (o *Object) Merge(other *Object) *Object {
	out := o.Clone()
	if out == nil {
		out = NewObject()
	}
	for _, key := range other.Keys() {
		out.Set(key, cloneValue(other.Get(key)))
	}
	return out
}

func cloneValue(v any) any {
	switch v := v.(type) {
	case *Object:
		if v == nil {
			return (*Object)(nil)
		}
		out := &Object{keys: append([]string(nil), v.keys...), vals: make(map[string]any, len(v.vals))}
		for key, value := range v.vals {
			out.vals[key] = cloneValue(value)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = cloneValue(item)
		}
		return out
	}
	return v
}

// parseJSON is JSON.parse.
func parseJSON(data []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	value, err := decodeValue(decoder)
	if err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after JSON")
	}
	return value, nil
}

func decodeValue(decoder *json.Decoder) (any, error) {
	token, err := decoder.Token()
	if err != nil {
		return nil, err
	}
	switch t := token.(type) {
	case json.Delim:
		switch t {
		case '{':
			return decodeObject(decoder)
		case '[':
			return decodeArray(decoder)
		}
		return nil, fmt.Errorf("unexpected %v", t)
	case json.Number:
		text := string(t)
		return Number{Text: text, Float: strings.ContainsAny(text, ".eE")}, nil
	}
	return token, nil
}

func decodeObject(decoder *json.Decoder) (any, error) {
	object := NewObject()
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := token.(string)
		if !ok {
			return nil, fmt.Errorf("object key %v", token)
		}
		value, err := decodeValue(decoder)
		if err != nil {
			return nil, err
		}
		object.Set(key, value)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return object, nil
}

func decodeArray(decoder *json.Decoder) (any, error) {
	items := []any{}
	for decoder.More() {
		value, err := decodeValue(decoder)
		if err != nil {
			return nil, err
		}
		items = append(items, value)
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	return items, nil
}

// fromStd converts a value decoded by encoding/json (UseNumber) into this
// model. Map keys of encoding/json have no order; they are sorted.
func fromStd(v any) any {
	switch v := v.(type) {
	case map[string]any:
		object := NewObject()
		for _, key := range sortedMapKeys(v) {
			object.Set(key, fromStd(v[key]))
		}
		return object
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = fromStd(item)
		}
		return out
	case json.Number:
		return Number{Text: string(v), Float: strings.ContainsAny(string(v), ".eE")}
	case float64:
		return Number{Text: strconv.FormatFloat(v, 'g', -1, 64), Float: true}
	case int:
		return Number{Text: strconv.Itoa(v)}
	case int64:
		return Number{Text: strconv.FormatInt(v, 10)}
	}
	return v
}

// encodeJSON writes a value as Ruby does. activeSupport is
// ActiveSupport::JSON.encode (what a json/jsonb column stores), which also
// escapes <, > and &; otherwise it is JSON.generate (JSON.dump, to_json
// without ActiveSupport's encoder).
func encodeJSON(v any, activeSupport bool) string {
	var buf strings.Builder
	writeRubyJSON(&buf, v, activeSupport)
	return buf.String()
}

func writeRubyJSON(buf *strings.Builder, v any, activeSupport bool) {
	switch v := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		buf.WriteString(strconv.FormatBool(v))
	case string:
		writeRubyString(buf, v, activeSupport)
	case Number:
		buf.WriteString(jsonNumberText(v))
	case *Object:
		if v == nil {
			buf.WriteString("null")
			return
		}
		buf.WriteByte('{')
		for i, key := range v.keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeRubyString(buf, key, activeSupport)
			buf.WriteByte(':')
			writeRubyJSON(buf, v.vals[key], activeSupport)
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, item := range v {
			if i > 0 {
				buf.WriteByte(',')
			}
			writeRubyJSON(buf, item, activeSupport)
		}
		buf.WriteByte(']')
	default:
		writeRubyString(buf, fmt.Sprint(v), activeSupport)
	}
}

func writeRubyString(buf *strings.Builder, s string, activeSupport bool) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		case '<', '>', '&':
			if activeSupport {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				buf.WriteRune(r)
			}
		}
	}
	buf.WriteByte('"')
}

// jsonNumberText is how the json gem writes a parsed number: an Integer as
// it came, a Float in its shortest form, fixed unless that needs more than
// 15 digits before the point or 8 zeros after it.
func jsonNumberText(n Number) string {
	if !n.Float {
		return n.Text
	}
	f := n.float()
	if f == 0 {
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	sign, digits, point := shortestDigits(f)
	switch {
	case point > 0 && point < len(digits):
		return sign + digits[:point] + "." + digits[point:]
	case point > 0 && point <= 15:
		return sign + digits + strings.Repeat("0", point-len(digits)) + ".0"
	case point <= 0 && point >= -8:
		return sign + "0." + strings.Repeat("0", -point) + digits
	}
	mantissa := digits[:1]
	if len(digits) > 1 {
		mantissa += "." + digits[1:]
	}
	exponent := point - 1
	expSign := "+"
	if exponent < 0 {
		expSign = "-"
		exponent = -exponent
	}
	return sign + mantissa + "e" + expSign + strconv.Itoa(exponent)
}

// rubyFloatToS is Float#to_s.
func rubyFloatToS(f float64) string {
	switch {
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case math.IsNaN(f):
		return "NaN"
	case f == 0:
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	sign, digits, point := shortestDigits(f)
	switch {
	case point > 0 && (point <= 15 || point < len(digits)):
		if point >= len(digits) {
			return sign + digits + strings.Repeat("0", point-len(digits)) + ".0"
		}
		return sign + digits[:point] + "." + digits[point:]
	case point <= 0 && point > -4:
		return sign + "0." + strings.Repeat("0", -point) + digits
	}
	mantissa := digits[:1] + "."
	if len(digits) > 1 {
		mantissa += digits[1:]
	} else {
		mantissa += "0"
	}
	exponent := point - 1
	expSign := "+"
	if exponent < 0 {
		expSign = "-"
		exponent = -exponent
	}
	return fmt.Sprintf("%s%se%s%02d", sign, mantissa, expSign, exponent)
}

// shortestDigits gives the shortest digits that read back as f, and where
// the decimal point goes: f = 0.DIGITS × 10^point.
func shortestDigits(f float64) (sign, digits string, point int) {
	if f < 0 {
		sign = "-"
		f = -f
	}
	text := strconv.FormatFloat(f, 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(text, "e")
	digits = strings.Replace(mantissa, ".", "", 1)
	exp, _ := strconv.Atoi(exponent)
	return sign, digits, exp + 1
}

// rubyToS is #to_s on a parsed JSON value.
func rubyToS(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case Number:
		if v.Float {
			return rubyFloatToS(v.float())
		}
		return v.Text
	}
	return rubyInspect(v)
}

// rubyInspect is #inspect (what #to_s gives for a hash or an array).
func rubyInspect(v any) string {
	switch v := v.(type) {
	case nil:
		return "nil"
	case string:
		return strconv.Quote(v)
	case *Object:
		if v == nil {
			return "nil"
		}
		parts := make([]string, len(v.keys))
		for i, key := range v.keys {
			parts[i] = strconv.Quote(key) + " => " + rubyInspect(v.vals[key])
		}
		return "{" + strings.Join(parts, ", ") + "}"
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = rubyInspect(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return rubyToS(v)
}

// blank is Object#blank?.
func blank(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case bool:
		return !v
	case string:
		return blankString(v)
	case *Object:
		return v.Len() == 0
	case []any:
		return len(v) == 0
	}
	return false
}

func present(v any) bool { return !blank(v) }

// blankString is String#blank?: empty or only whitespace (Unicode's too).
func blankString(s string) bool {
	for _, r := range s {
		if !unicode.IsSpace(r) && r != '\u200b' {
			return false
		}
	}
	return true
}

// presence is Object#presence.
func presence(v any) any {
	if blank(v) {
		return nil
	}
	return v
}

// str is a value used as a string where Ruby code would take it as one; a
// non-string is nil for the checks that only accept strings.
func str(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// dig is Hash#dig with indifferent access; a non-hash in the way gives nil.
func dig(v any, keys ...string) any {
	for _, key := range keys {
		object, ok := v.(*Object)
		if !ok || object == nil {
			return nil
		}
		v = object.Get(key)
	}
	return v
}

// firstPresent is `a.presence || b.presence || ...`.
func firstPresent(values ...any) any {
	for _, v := range values {
		if present(v) {
			return v
		}
	}
	return nil
}

// or is Ruby's `a || b`: the first value that is neither nil nor false.
func or(values ...any) any {
	for _, v := range values {
		if truthy(v) {
			return v
		}
	}
	if len(values) == 0 {
		return nil
	}
	return values[len(values)-1]
}

func truthy(v any) bool {
	switch v := v.(type) {
	case nil:
		return false
	case bool:
		return v
	}
	return true
}

// rubyEqual is == between parsed JSON values: hashes regardless of key order,
// and 1 == 1.0.
func rubyEqual(a, b any) bool {
	switch a := a.(type) {
	case *Object:
		other, ok := b.(*Object)
		if !ok || a.Len() != other.Len() {
			return false
		}
		for _, key := range a.Keys() {
			if !other.Has(key) || !rubyEqual(a.Get(key), other.Get(key)) {
				return false
			}
		}
		return true
	case []any:
		other, ok := b.([]any)
		if !ok || len(a) != len(other) {
			return false
		}
		for i := range a {
			if !rubyEqual(a[i], other[i]) {
				return false
			}
		}
		return true
	case Number:
		other, ok := b.(Number)
		if !ok {
			return false
		}
		if !a.Float && !other.Float {
			return a.Text == other.Text
		}
		return a.float() == other.float()
	}
	return a == b
}

// validUTF8 replaces what is not UTF-8, which Postgres would refuse.
func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func sortedMapKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
