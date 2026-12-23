package api

import (
	"encoding/json"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// jsonParams is a JSON request body as Rails' params see it; numbers stay
// json.Number so they can be spelled as Ruby would.
type jsonParams map[string]any

func (p jsonParams) has(name string) bool {
	_, ok := p[name]
	return ok
}

// text is BaseController#text_param.
func (p jsonParams) text(name string) (string, error) {
	value, ok := p[name].(string)
	if !ok {
		return "", invalidParam(name)
	}
	return value, nil
}

// boolean is BaseController#boolean_param.
func (p jsonParams) boolean(name string) (bool, error) {
	value, ok := p[name].(bool)
	if !ok {
		return false, invalidParam(name)
	}
	return value, nil
}

var amountPattern = regexp.MustCompile(`\A-?[0-9]{1,15}(\.[0-9]{1,4})?\z`)

// amount is BaseController#amount_param: the value's to_s must look like
// an amount, which a JSON number can too.
func (p jsonParams) amount(name string) (decimal.Decimal, error) {
	text, ok := rubyScalarToS(p[name])
	if !ok || !amountPattern.MatchString(text) {
		return decimal.Decimal{}, invalidParam(name)
	}
	value, err := decimal.NewFromString(text)
	if err != nil {
		return decimal.Decimal{}, invalidParam(name)
	}
	return value, nil
}

// rubyScalarToS is #to_s of a parsed JSON value. ok is false for arrays
// and objects, whose Ruby spelling never looks like a number anyway.
func rubyScalarToS(value any) (string, bool) {
	switch v := value.(type) {
	case nil:
		return "", true
	case string:
		return v, true
	case bool:
		return strconv.FormatBool(v), true
	case json.Number:
		return rubyNumberToS(v.String()), true
	}
	return "", false
}

// rubyNumberToS spells a JSON number as Ruby's JSON parser makes it: an
// Integer, or a Float whose to_s always has a decimal point. Floats Ruby
// writes with an exponent are too long or too small to be amounts, and
// come out too long here as well.
func rubyNumberToS(number string) string {
	if !strings.ContainsAny(number, ".eE") {
		if n, ok := new(big.Int).SetString(number, 10); ok {
			return n.String()
		}
		return number
	}
	f, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return "Infinity"
	}
	text := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(text, ".") {
		text += ".0"
	}
	return text
}

var isoDatePattern = regexp.MustCompile(`\A[0-9]{4}-[0-9]{2}-[0-9]{2}\z`)

// isoDate is BaseController#date_param for a value that must be there:
// Date.iso8601 of a present string. Ruby takes more forms than YYYY-MM-DD
// (week dates, ordinal dates, times) and dates before the Gregorian reform
// by the Julian calendar; those go to Rails.
func (p jsonParams) isoDate(name string) (Date, error) {
	text, ok := p[name].(string)
	if !ok || rubyBlank(text) || !strings.ContainsAny(text, "0123456789") {
		return Date{}, invalidParam(name)
	}
	if !isoDatePattern.MatchString(text) {
		return Date{}, errLeaveToRails
	}
	parsed, err := time.Parse(time.DateOnly, text)
	if err != nil {
		return Date{}, invalidParam(name)
	}
	if parsed.Year() < 1583 {
		return Date{}, errLeaveToRails
	}
	return Date{parsed}, nil
}

// pastDate is BalanceUpdatesController#past_date.
func (p jsonParams) pastDate(name string, current *Current) (Date, error) {
	date, err := p.isoDate(name)
	if err != nil {
		return Date{}, err
	}
	if date.After(today(current.Location).Time) {
		return Date{}, invalidParam(name)
	}
	return date, nil
}
