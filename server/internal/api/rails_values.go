package api

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"
)

// rubyMoney is BaseController#money: format("%.4f") goes through a Float.
func rubyMoney(numeric string) (string, error) {
	value, err := strconv.ParseFloat(numeric, 64)
	if err != nil {
		return "", fmt.Errorf("money %q: %w", numeric, err)
	}
	return strconv.FormatFloat(value, 'f', 4, 64), nil
}

func numericMoney(value pgtype.Numeric) (*string, error) {
	if !value.Valid {
		return nil, nil
	}
	text, err := numericText(value)
	if err != nil {
		return nil, err
	}
	money, err := rubyMoney(text)
	if err != nil {
		return nil, err
	}
	return &money, nil
}

func numericText(value pgtype.Numeric) (string, error) {
	raw, err := value.Value()
	if err != nil {
		return "", fmt.Errorf("numeric: %w", err)
	}
	text, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("numeric: unexpected %T", raw)
	}
	return text, nil
}

// Money#for_display then #amount.to_f: rounded half away from zero to the
// currency's precision.
func displayAmount(numeric, currency string) (float64, error) {
	amount, err := decimal.NewFromString(numeric)
	if err != nil {
		return 0, fmt.Errorf("amount %q: %w", numeric, err)
	}
	rounded := amount.Round(currencyPrecision(currency)).String()
	return strconv.ParseFloat(rounded, 64)
}

// Money::Currency#default_precision from config/currencies.yml, where every
// currency not listed here has 2.
var currencyPrecisions = map[string]int32{
	"BIF": 0, "BYR": 0, "CLP": 0, "DJF": 0, "GBX": 0, "GNF": 0, "HUF": 0, "ISK": 0, "JPY": 0,
	"KMF": 0, "KRW": 0, "PYG": 0, "RWF": 0, "UGX": 0, "VND": 0, "VUV": 0, "XAF": 0, "XAG": 0,
	"XAU": 0, "XBA": 0, "XBB": 0, "XBC": 0, "XBD": 0, "XDR": 0, "XOF": 0, "XPD": 0, "XPF": 0,
	"XPT": 0, "XTS": 0,
	"MGA": 1, "MRU": 1,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
	"CLF": 4,
	"BTC": 8, "DOGE": 8, "ETH": 8,
}

func currencyPrecision(currency string) int32 {
	if precision, ok := currencyPrecisions[currency]; ok {
		return precision
	}
	return 2
}

// railsTime is how ActiveSupport renders a time in JSON: in the request's
// time zone, to the millisecond, with Z only for a zone called UTC.
func railsTime(value pgtype.Timestamp, location *time.Location) *string {
	if !value.Valid {
		return nil
	}
	local := time.Date(value.Time.Year(), value.Time.Month(), value.Time.Day(), value.Time.Hour(),
		value.Time.Minute(), value.Time.Second(), value.Time.Nanosecond(), time.UTC).In(location)
	formatted := local.Format("2006-01-02T15:04:05.000")
	if zone, _ := local.Zone(); zone == "UTC" || zone == "UCT" {
		formatted += "Z"
	} else {
		formatted += local.Format("-07:00")
	}
	return &formatted
}

func optionalDate(value pgtype.Date) *Date {
	if !value.Valid {
		return nil
	}
	return &Date{value.Time}
}

// rubyBlank is String#blank?: empty or only Unicode white space.
func rubyBlank(s string) bool {
	return strings.TrimFunc(s, unicode.IsSpace) == ""
}

func rubyPresence(s *string) *string {
	if s == nil || rubyBlank(*s) {
		return nil
	}
	return s
}

// rubyStrip is String#strip, which also takes NUL bytes.
func rubyStrip(s string) string {
	return strings.Trim(s, "\x00\t\n\v\f\r ")
}

var (
	urlSchemePrefix = regexp.MustCompile(`\A[a-z][a-z0-9+.-]*://`)
	urlPathStart    = regexp.MustCompile(`[/?#]`)
	trailingPort    = regexp.MustCompile(`:\d+\z`)
)

// Account.normalize_institution_domain
func normalizeInstitutionDomain(value *string) *string {
	host := ""
	if value != nil {
		host = strings.ToLower(rubyStrip(*value))
	}
	host = urlSchemePrefix.ReplaceAllString(host, "")
	host = urlPathStart.Split(host, 2)[0]
	host = trailingPort.ReplaceAllString(host, "")
	host = strings.TrimPrefix(host, "www.")
	return rubyPresence(&host)
}

// rackParam reads a query parameter as Rack does: the last of repeated
// values wins, and name[]= or name[key]= make it an array or a hash.
func rackParam(query url.Values, name string) (value string, isString, present bool) {
	for key := range query {
		if strings.HasPrefix(key, name+"[") {
			return "", false, true
		}
	}
	values, ok := query[name]
	if !ok || len(values) == 0 {
		return "", false, false
	}
	return values[len(values)-1], true, true
}

var rubyIntegerPattern = regexp.MustCompile(`\A[ \t\n\v\f\r]*([+-]?)(?:0[dD])?([0-9]+(?:_[0-9]+)*)[ \t\n\v\f\r]*\z`)

// rubyPositiveIntParam is BaseController#positive_integer_param, which
// parses with Integer(value, 10). Numbers too big for an int become
// math.MaxInt: Ruby accepts them, and they only ever name a page.
func rubyPositiveIntParam(query url.Values, name string, fallback int) (int, error) {
	raw, isString, present := rackParam(query, name)
	if !present || (isString && rubyBlank(raw)) {
		return fallback, nil
	}
	if !isString {
		return 0, invalidParam(name)
	}
	match := rubyIntegerPattern.FindStringSubmatch(raw)
	if match == nil || match[1] == "-" {
		return 0, invalidParam(name)
	}
	digits := strings.TrimLeft(strings.ReplaceAll(match[2], "_", ""), "0")
	if digits == "" {
		return 0, invalidParam(name)
	}
	value, err := strconv.Atoi(digits)
	if err != nil {
		return math.MaxInt, nil
	}
	return value, nil
}

// railsBaseURL is request.base_url, which url helpers such as
// enable_banking_callback_url start with. Go forwards the Host and the
// X-Forwarded headers to Rails, so both see the same request. A Forwarded
// header is not read here: callers leave such requests to Rails.
func railsBaseURL(r *http.Request, assumeSSL bool) string {
	https := assumeSSL || rackScheme(r) == "https"
	hostWithPort := r.Host
	if forwarded := strings.Join(r.Header.Values("X-Forwarded-Host"), ", "); !rubyBlank(forwarded) {
		hostWithPort = lastOf(rubySplit(forwardedHostSeparator, forwarded))
	}
	host := trailingPort.ReplaceAllString(hostWithPort, "")
	standardPort, scheme := 80, "http://"
	if https {
		standardPort, scheme = 443, "https://"
	}
	port := standardPort
	if match := portSuffix.FindStringSubmatch(hostWithPort); match != nil {
		if parsed, err := strconv.Atoi(match[1]); err == nil {
			port = parsed
		}
	}
	if port == standardPort {
		return scheme + host
	}
	return scheme + host + ":" + strconv.Itoa(port)
}

var (
	forwardedHostSeparator = regexp.MustCompile(`,[ \t\r\n\f\v]?`)
	schemeSeparator        = regexp.MustCompile(`[, \t]+`)
	portSuffix             = regexp.MustCompile(`:(\d+)\z`)
	allowedSchemes         = []string{"https", "http", "wss", "ws"}
)

// rackScheme is Rack::Request#scheme without the Forwarded header.
func rackScheme(r *http.Request) string {
	if r.Header.Get("X-Forwarded-Ssl") == "on" {
		return "https"
	}
	for _, header := range []string{"X-Forwarded-Proto", "X-Forwarded-Scheme"} {
		value := rubyStrip(strings.Join(r.Header.Values(header), ", "))
		schemes := rubySplit(schemeSeparator, value)
		for i := len(schemes) - 1; i >= 0; i-- {
			if slices.Contains(allowedSchemes, schemes[i]) {
				return schemes[i]
			}
		}
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// rubySplit is String#split with a pattern, which drops trailing empty
// strings.
func rubySplit(pattern *regexp.Regexp, s string) []string {
	parts := pattern.Split(s, -1)
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}

func lastOf(parts []string) string {
	if len(parts) == 0 {
		return ""
	}
	return parts[len(parts)-1]
}
