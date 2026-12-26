package categorize

import (
	"encoding/json"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// rubySum is Array#sum over floats: Kahan-Babuska summation, starting from
// the Integer 0, as Ruby sums once it meets a Float.
func rubySum(values []float64) float64 {
	f, c := 0.0, 0.0
	for _, x := range values {
		switch {
		case math.IsNaN(f):
			continue
		case math.IsNaN(x):
			f = x
			continue
		case math.IsInf(x, 0):
			if math.IsInf(f, 0) && math.Signbit(x) != math.Signbit(f) {
				f = math.NaN()
			} else {
				f = x
			}
			continue
		case math.IsInf(f, 0):
			continue
		}
		t := f + x
		if math.Abs(f) >= math.Abs(x) {
			c += (f - t) + x
		} else {
			c += (x - t) + f
		}
		f = t
	}
	return f + c
}

// rubyRound is Float#round(digits) for 0 < digits <= 14: round half up
// with Ruby's correction for values a binary fraction below the half.
func rubyRound(x float64, digits int) float64 {
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	_, binexp := math.Frexp(x)
	limit := binexp / 3
	if binexp > 0 {
		limit = binexp / 4
	} else {
		limit--
	}
	if digits >= 17-limit {
		return x
	}
	s := math.Pow(10, float64(digits))
	xs := float64(x * s)
	f := math.Round(xs)
	if x > 0 {
		if float64(f+0.5)/s <= x {
			f++
		}
	} else if float64(f-0.5)/s >= x {
		f--
	}
	return f / s
}

// rubyFloat is Float#to_s: the shortest digits, fixed notation from 1e-4
// up to below 1e16 (with ".0" when whole), exponent notation otherwise.
func rubyFloat(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		if math.Signbit(f) {
			return "-0.0"
		}
		return "0.0"
	}
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	e := strconv.FormatFloat(f, 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(e, "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	exp, _ := strconv.Atoi(exponent)
	decpt := exp + 1
	switch {
	case decpt > 0 && decpt < 16:
		if len(digits) <= decpt {
			return sign + digits + strings.Repeat("0", decpt-len(digits)) + ".0"
		}
		return sign + digits[:decpt] + "." + digits[decpt:]
	case decpt <= 0 && decpt > -4:
		return sign + "0." + strings.Repeat("0", -decpt) + digits
	}
	rest := digits[1:]
	if rest == "" {
		rest = "0"
	}
	expSign := "+"
	if exp < 0 {
		expSign = "-"
		exp = -exp
	}
	return sign + digits[:1] + "." + rest + "e" + expSign + leftPad(strconv.Itoa(exp), 2)
}

func leftPad(s string, width int) string {
	if len(s) >= width {
		return s
	}
	return strings.Repeat("0", width-len(s)) + s
}

// rubyDowncase is String#downcase: full Unicode lowercase mapping. The one
// unconditional special case is U+0130, which becomes "i" and a combining
// dot; Ruby applies no final-sigma rule.
func rubyDowncase(s string) string {
	if !strings.ContainsRune(s, 'İ') {
		return strings.ToLower(s)
	}
	var b strings.Builder
	for _, r := range s {
		if r == 'İ' {
			b.WriteString("i\u0307")
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// rubyBlank is String#blank?: empty or only whitespace.
func rubyBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// rubyTruncate is String#truncate(length) with the default "...".
func rubyTruncate(s string, length int) string {
	if utf8.RuneCountInString(s) <= length {
		return s
	}
	runes := []rune(s)
	return string(runes[:length-3]) + "..."
}

var (
	canonicalUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	railsUUID     = regexp.MustCompile(`^(?:[a-fA-F0-9]{4}-?){8}$|^\{(?:[a-fA-F0-9]{4}-?){8}\}$`)
)

// castUUID is Active Record's uuid cast: the canonical form, or false for a
// value the column would read as nil.
func castUUID(value string) (string, bool) {
	if canonicalUUID.MatchString(value) {
		return value, true
	}
	if !railsUUID.MatchString(value) {
		return "", false
	}
	hex := strings.ToLower(strings.NewReplacer("{", "", "}", "", "-", "").Replace(value))
	return hex[0:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:], true
}

// rubyToS is #to_s of a value Ruby's JSON parser gave (json.Number for
// numbers): Integer and Float digits as Ruby prints them, Arrays and Hashes
// as #inspect.
func rubyToS(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	}
	return rubyInspect(value)
}

func rubyInspect(value any) string {
	switch v := value.(type) {
	case nil:
		return "nil"
	case bool:
		return strconv.FormatBool(v)
	case json.Number:
		return rubyNumber(v)
	case string:
		return rubyStringInspect(v)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = rubyInspect(item)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case orderedObject:
		if len(v) == 0 {
			return "{}"
		}
		parts := make([]string, len(v))
		for i, member := range v {
			parts[i] = rubyStringInspect(member.key) + " => " + rubyInspect(member.value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	return ""
}

func rubyNumber(n json.Number) string {
	text := string(n)
	if !strings.ContainsAny(text, ".eE") {
		if text == "-0" {
			return "0"
		}
		return text
	}
	f, err := strconv.ParseFloat(text, 64)
	if err != nil {
		if math.IsInf(f, 0) {
			return rubyFloat(f)
		}
		return text
	}
	return rubyFloat(f)
}

func rubyStringInspect(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\t':
			b.WriteString(`\t`)
		case '\r':
			b.WriteString(`\r`)
		case '\f':
			b.WriteString(`\f`)
		case '\v':
			b.WriteString(`\v`)
		case '\a':
			b.WriteString(`\a`)
		case '\b':
			b.WriteString(`\b`)
		case 0x1b:
			b.WriteString(`\e`)
		case '#':
			if next := s[i+1:]; strings.HasPrefix(next, "{") || strings.HasPrefix(next, "$") || strings.HasPrefix(next, "@") {
				b.WriteByte('\\')
			}
			b.WriteRune(r)
		default:
			if unicode.IsPrint(r) {
				b.WriteRune(r)
			} else if r < 0x10000 {
				b.WriteString(`\u` + leftPad(strings.ToUpper(strconv.FormatInt(int64(r), 16)), 4))
			} else {
				b.WriteString(`\u{` + strings.ToUpper(strconv.FormatInt(int64(r), 16)) + `}`)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// rubyPresent is Object#present? for a JSON value.
func rubyPresent(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return !rubyBlank(v)
	case []any:
		return len(v) > 0
	case orderedObject:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}
