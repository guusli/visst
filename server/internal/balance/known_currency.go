package balance

import "strings"

// KnownCurrency is Money::Currency.new(code): the currency's iso_code, and
// false for a code Money does not know.
func KnownCurrency(code string) (string, bool) {
	iso, ok := isoCodes[strings.ToLower(code)]
	return iso, ok
}
