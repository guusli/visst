package balance

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"
)

// Date is a calendar day, as Ruby's Date: days since 1970-01-01.
type Date int64

func NewDate(year int, month time.Month, day int) Date {
	return Date(time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// DateIn is the calendar day it is at t in location (Date.current under
// Time.use_zone).
func DateIn(t time.Time, location *time.Location) Date {
	local := t.In(location)
	return NewDate(local.Year(), local.Month(), local.Day())
}

func ParseDate(s string) (Date, error) {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return 0, err
	}
	return NewDate(t.Year(), t.Month(), t.Day()), nil
}

func (d Date) Time() time.Time { return time.Unix(int64(d)*86400, 0).UTC() }

func (d Date) String() string { return d.Time().Format(time.DateOnly) }

func pgDate(d Date) pgtype.Date { return pgtype.Date{Time: d.Time(), Valid: true} }

func optionalPgDate(d *Date) pgtype.Date {
	if d == nil {
		return pgtype.Date{}
	}
	return pgDate(*d)
}

var (
	errInfiniteDate = errors.New("infinite date")
	errNaN          = errors.New("NaN")
)

// fromPgDate is the date of a nullable column: ok is false for NULL.
func fromPgDate(d pgtype.Date) (Date, bool, error) {
	if !d.Valid {
		return 0, false, nil
	}
	if d.InfinityModifier != pgtype.Finite {
		return 0, false, errInfiniteDate
	}
	return NewDate(d.Time.Year(), d.Time.Month(), d.Time.Day()), true, nil
}

func minDate(dates ...Date) Date {
	result := dates[0]
	for _, d := range dates[1:] {
		result = min(result, d)
	}
	return result
}

// FromNumeric reads a NUMERIC exactly; ok is false for NULL.
func FromNumeric(n pgtype.Numeric) (decimal.Decimal, bool, error) { return fromNumeric(n) }

// fromNumeric reads a NUMERIC exactly; ok is false for NULL.
func fromNumeric(n pgtype.Numeric) (decimal.Decimal, bool, error) {
	if !n.Valid {
		return decimal.Zero, false, nil
	}
	if n.NaN || n.InfinityModifier != pgtype.Finite {
		return decimal.Zero, false, fmt.Errorf("numeric is not finite")
	}
	return decimal.NewFromBigInt(n.Int, n.Exp), true, nil
}

func toNumeric(d decimal.Decimal) pgtype.Numeric {
	return pgtype.Numeric{Int: d.Coefficient(), Exp: d.Exponent(), Valid: true}
}

// columnValue is what ActiveRecord sends for a decimal(19, 4) column:
// BigDecimal#round(4), half away from zero, as PostgreSQL would round it too.
func columnValue(d decimal.Decimal) pgtype.Numeric {
	return toNumeric(d.Round(4))
}

func pgTimestamp(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

// rubyBlank is String#blank?: empty or only whitespace.
func rubyBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

// FloatToD is Float#to_d, which is also what BigDecimal arithmetic and a
// decimal column make of a Float.
func FloatToD(f float64) (decimal.Decimal, error) { return floatToD(f) }

// floatToD is Float#to_d (bigdecimal 3.1): the shortest representation of
// the float, cut (not rounded) to 16 significant digits.
func floatToD(f float64) (decimal.Decimal, error) {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return decimal.Zero, fmt.Errorf("Float#to_d of %v", f)
	}
	if f == 0 {
		return decimal.Zero, nil
	}
	mantissa, exponent, _ := strings.Cut(strconv.FormatFloat(math.Abs(f), 'e', -1, 64), "e")
	digits := strings.Replace(mantissa, ".", "", 1)
	if len(digits) > 16 {
		digits = digits[:16]
	}
	exp, err := strconv.Atoi(exponent)
	if err != nil {
		return decimal.Zero, err
	}
	coefficient, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return decimal.Zero, fmt.Errorf("float digits %q", digits)
	}
	if f < 0 {
		coefficient.Neg(coefficient)
	}
	return decimal.NewFromBigInt(coefficient, int32(exp-len(digits)+1)), nil
}

// stringToD is String#to_d (BigDecimal.interpret_loosely): leading
// whitespace, a sign, digits with single underscores between them, a
// fraction and an exponent, up to the first character that does not fit;
// zero when nothing does.
func stringToD(s string) (decimal.Decimal, error) {
	text := strings.TrimLeft(s, " \t\n\v\f\r")
	switch strings.TrimRight(text, " \t\n\v\f\r") {
	case "Infinity", "+Infinity", "-Infinity":
		return decimal.Zero, fmt.Errorf("String#to_d of %q is not finite", s)
	case "NaN":
		return decimal.Zero, errNaN
	}
	sign := ""
	if text != "" && (text[0] == '+' || text[0] == '-') {
		sign, text = text[:1], text[1:]
	}
	integer, rest := looseDigits(text)
	fraction := ""
	if strings.HasPrefix(rest, ".") {
		fraction, rest = looseDigits(rest[1:])
	}
	if integer == "" && fraction == "" {
		return decimal.Zero, nil
	}
	number := sign + "0" + integer + "." + fraction + "0"
	if rest != "" && strings.ContainsRune("eEdD", rune(rest[0])) {
		exponent := rest[1:]
		expSign := ""
		if exponent != "" && (exponent[0] == '+' || exponent[0] == '-') {
			expSign, exponent = exponent[:1], exponent[1:]
		}
		if digits, _ := looseDigits(exponent); digits != "" {
			number += "e" + expSign + digits
		}
	}
	return decimal.NewFromString(number)
}

// looseDigits takes the leading digits of s, allowing one underscore between
// two digits.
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

// PrimaryCurrencyCode is Family#primary_currency_code: the family's currency
// as Money::Currency names it, "USD" when it is blank or unknown.
func PrimaryCurrencyCode(currency *string) string {
	if currency == nil {
		return "USD"
	}
	if code, ok := isoCodes[strings.ToLower(*currency)]; ok {
		return code
	}
	return "USD"
}

// RubyError is a failure Rails raises with this message, which a sync
// records as its error (e.message).
type RubyError struct {
	Context string
	Message string
}

func (e *RubyError) Error() string       { return e.Context + ": " + e.Message }
func (e *RubyError) RubyMessage() string { return e.Message }
