package exchangerates

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"unicode"

	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/balance"
)

// Value is a rate as Ruby holds it: a Float from the provider or a
// BigDecimal read from the table. The two print differently (Float#to_s
// against BigDecimal#to_s) and a Float is stored as Float#to_d.
type Value struct {
	float   float64
	decimal decimal.Decimal
	isFloat bool
}

func FloatValue(f float64) Value           { return Value{float: f, isFloat: true} }
func DecimalValue(d decimal.Decimal) Value { return Value{decimal: d} }
func (v Value) IsFloat() bool              { return v.isFloat }
func (v Value) Float() float64             { return v.float }

// Positive is rate.to_f > 0.
func (v Value) Positive() bool {
	if v.isFloat {
		return v.float > 0
	}
	return v.decimal.IsPositive()
}

// Decimal is what a decimal column or BigDecimal arithmetic makes of the
// rate (Float#to_d for a Float).
func (v Value) Decimal() (decimal.Decimal, error) {
	if v.isFloat {
		return balance.FloatToD(v.float)
	}
	return v.decimal, nil
}

// text is rate.to_s, which BigDecimal() reads back exactly.
func (v Value) text() string {
	if v.isFloat {
		return rubyFloatToS(v.float)
	}
	return v.decimal.String()
}

// inverseScale is the 12 places ExchangeRate::Importer#inverse_rate rounds to.
const inverseScale = 12

// inverseRate is (BigDecimal("1") / BigDecimal(rate.to_s)).round(12), or
// false when that is not a usable rate (it rounds to zero).
func inverseRate(rate Value) (decimal.Decimal, bool, error) {
	value, err := decimal.NewFromString(rate.text())
	if err != nil {
		return decimal.Zero, false, fmt.Errorf("BigDecimal(%q): %w", rate.text(), err)
	}
	if value.IsZero() {
		return decimal.Zero, false, fmt.Errorf("divided by 0")
	}
	quotient := decimal.NewFromInt(1).DivRound(value, inverseScale+40)
	inverse := quotient.Round(inverseScale)
	return inverse, inverse.IsPositive(), nil
}

// columnText is how Active Record sends a BigDecimal to Postgres
// (BigDecimal#to_s("F")): plain digits, no trailing zeros, ".0" for a whole
// number.
func columnText(d decimal.Decimal) string {
	text := d.String()
	if strings.Contains(text, ".") {
		text = strings.TrimRight(strings.TrimRight(text, "0"), ".")
	}
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

// columnTextOf is the text the rate is stored as.
func columnTextOf(v Value) (string, error) {
	d, err := v.Decimal()
	if err != nil {
		return "", err
	}
	return columnText(d), nil
}

// rubyFloatToS is Float#to_s (and Float#inspect).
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
	sign := ""
	if f < 0 {
		sign = "-"
		f = -f
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(f, 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	exp, _ := strconv.Atoi(exponent)
	point := exp + 1
	switch {
	case point > 0 && (point <= 15 || point < len(digits)):
		if point >= len(digits) {
			return sign + digits + strings.Repeat("0", point-len(digits)) + ".0"
		}
		return sign + digits[:point] + "." + digits[point:]
	case point <= 0 && point > -4:
		return sign + "0." + strings.Repeat("0", -point) + digits
	}
	head := digits[:1] + "."
	if len(digits) > 1 {
		head += digits[1:]
	} else {
		head += "0"
	}
	expSign := "+"
	if point-1 < 0 {
		expSign = "-"
	}
	return fmt.Sprintf("%s%se%s%02d", sign, head, expSign, abs(point-1))
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// rubyStringToF is String#to_f: the longest leading decimal number
// (whitespace first, a sign, digits with single underscores between them,
// a fraction, an exponent), 0.0 when there is none.
func rubyStringToF(s string) float64 {
	text := strings.TrimLeftFunc(s, unicode.IsSpace)
	var b strings.Builder
	if text != "" && (text[0] == '+' || text[0] == '-') {
		b.WriteByte(text[0])
		text = text[1:]
	}
	integer, rest := looseDigits(text)
	b.WriteString("0" + integer)
	hasDigits := integer != ""
	if strings.HasPrefix(rest, ".") {
		if fraction, after := looseDigits(rest[1:]); fraction != "" {
			b.WriteString("." + fraction)
			rest = after
			hasDigits = true
		}
	}
	if !hasDigits {
		return 0
	}
	if rest != "" && (rest[0] == 'e' || rest[0] == 'E') {
		exponent := rest[1:]
		expSign := ""
		if exponent != "" && (exponent[0] == '+' || exponent[0] == '-') {
			expSign, exponent = exponent[:1], exponent[1:]
		}
		if digits, _ := looseDigits(exponent); digits != "" {
			b.WriteString("e" + expSign + digits)
		}
	}
	f, err := strconv.ParseFloat(b.String(), 64)
	if err != nil && !isRangeError(err) {
		return 0
	}
	return f
}

func isRangeError(err error) bool {
	numErr, ok := err.(*strconv.NumError)
	return ok && numErr.Err == strconv.ErrRange
}

func looseDigits(s string) (string, string) {
	var b strings.Builder
	i := 0
	for i < len(s) {
		c := s[i]
		if c >= '0' && c <= '9' {
			b.WriteByte(c)
			i++
			continue
		}
		if c == '_' && b.Len() > 0 && i+1 < len(s) && s[i+1] >= '0' && s[i+1] <= '9' {
			i++
			continue
		}
		break
	}
	return b.String(), s[i:]
}

// jsonNumberToF is #to_f of a number Ruby's JSON parser read: an Integer
// (however big) or a Float, both the nearest double, infinite past its range.
func jsonNumberToF(text string) (float64, error) {
	f, err := strconv.ParseFloat(text, 64)
	if err != nil && !isRangeError(err) {
		if n, ok := new(big.Int).SetString(text, 10); ok {
			f, _ = new(big.Float).SetInt(n).Float64()
			return f, nil
		}
		return 0, err
	}
	return f, nil
}
