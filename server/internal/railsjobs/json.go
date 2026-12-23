package railsjobs

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode/utf8"
)

// object is a JSON object whose keys keep their order, as a Ruby Hash does.
type object []member

type member struct {
	key   string
	value any
}

// encodeJSON writes value as Ruby's JSON.generate (json 2.21, what
// Sidekiq.dump_json uses) does: no HTML escaping, U+2028 and U+2029 left as
// they are, control characters as \uXXXX in lowercase hex, and floats in the
// gem's own short format.
func encodeJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeJSON(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeJSON(buf *bytes.Buffer, value any) error {
	switch v := value.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		buf.WriteString(strconv.FormatBool(v))
	case string:
		return writeJSONString(buf, v)
	case int:
		buf.WriteString(strconv.Itoa(v))
	case int64:
		buf.WriteString(strconv.FormatInt(v, 10))
	case *big.Int:
		buf.WriteString(v.String())
	case float64:
		text, err := rubyJSONFloat(v)
		if err != nil {
			return err
		}
		buf.WriteString(text)
	case []any:
		return writeJSONArray(buf, v)
	case object:
		return writeJSONObject(buf, v)
	default:
		return fmt.Errorf("railsjobs: cannot encode %T as JSON", value)
	}
	return nil
}

func writeJSONArray(buf *bytes.Buffer, values []any) error {
	buf.WriteByte('[')
	for i, item := range values {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeJSON(buf, item); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}

func writeJSONObject(buf *bytes.Buffer, members object) error {
	buf.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeJSONString(buf, m.key); err != nil {
			return err
		}
		buf.WriteByte(':')
		if err := writeJSON(buf, m.value); err != nil {
			return err
		}
	}
	buf.WriteByte('}')
	return nil
}

const lowerHex = "0123456789abcdef"

func writeJSONString(buf *bytes.Buffer, s string) error {
	if !utf8.ValidString(s) {
		return fmt.Errorf("railsjobs: string is not valid UTF-8: %q", s)
	}
	buf.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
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
		default:
			if c < 0x20 {
				buf.WriteString(`\u00`)
				buf.WriteByte(lowerHex[c>>4])
				buf.WriteByte(lowerHex[c&0xf])
			} else {
				buf.WriteByte(c)
			}
		}
	}
	buf.WriteByte('"')
	return nil
}

// rubyJSONFloat formats a float as the json gem's fpconv_dtoa does: the
// shortest digits that read back the same, written plainly with a trailing
// ".0" for whole numbers below 1e15, plainly for fractions unless very
// small, and otherwise in exponent form without padding (1e+15, 5e-324).
func rubyJSONFloat(v float64) (string, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "", fmt.Errorf("railsjobs: %v is not allowed in JSON", v)
	}
	sign := ""
	if math.Signbit(v) {
		sign = "-"
	}
	if v == 0 {
		return sign + "0.0", nil
	}
	digits, exp10 := shortestDigits(math.Abs(v))
	nd := len(digits)
	k := exp10 - nd + 1
	switch {
	case k >= 0 && exp10 < 15:
		return sign + digits + strings.Repeat("0", k) + ".0", nil
	case k < 0 && (k > -7 || abs(exp10) < 10):
		offset := nd + k
		if offset <= 0 {
			return sign + "0." + strings.Repeat("0", -offset) + digits, nil
		}
		return sign + digits[:offset] + "." + digits[offset:], nil
	}
	mantissa := digits[:1]
	if nd > 1 {
		mantissa += "." + digits[1:]
	}
	expSign := "+"
	if exp10 < 0 {
		expSign = "-"
	}
	return sign + mantissa + "e" + expSign + strconv.Itoa(abs(exp10)), nil
}

// shortestDigits returns the shortest decimal digits of v and the decimal
// exponent of the first one: 1234.5 gives "12345", 3.
func shortestDigits(v float64) (string, int) {
	formatted := strconv.FormatFloat(v, 'e', -1, 64)
	mantissa, exponent, _ := strings.Cut(formatted, "e")
	exp10, _ := strconv.Atoi(exponent)
	return strings.Replace(mantissa, ".", "", 1), exp10
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
