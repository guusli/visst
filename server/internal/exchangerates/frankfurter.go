package exchangerates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/guusli/visst/server/internal/balance"
)

// DefaultBaseURL is Provider::Frankfurter's base URL when FRANKFURTER_URL
// is blank.
const DefaultBaseURL = "https://api.frankfurter.dev/v2"

// Provider::Frankfurter's defaults: MIN_REQUEST_INTERVAL and the background
// timeout and retries.
const (
	defaultMinRequestInterval = 0.15
	defaultTimeout            = 20 * time.Second
	defaultMaxRetries         = 3
	maxOpenTimeout            = 5 * time.Second
	retryInterval             = 0.5
	retryRandomness           = 0.5
	retryBackoff              = 2
)

// Rate is Provider::ExchangeRateConcept::Rate.
type Rate struct {
	Date balance.Date
	From string
	To   string
	Rate float64
}

// ProviderError is a failed provider response's error (Provider::Error):
// Unreachable is failure_code :unreachable, a request that got no HTTP
// response at all; RateLimited is a 429 (RateLimitError).
type ProviderError struct {
	Message     string
	Unreachable bool
	RateLimited bool
}

func (e *ProviderError) Error() string { return e.Message }

// Frankfurter is Provider::Frankfurter: one instance per
// ExchangeRate.provider call, so its request pacing starts afresh each time.
type Frankfurter struct {
	BaseURL    string
	Timeout    time.Duration
	MaxRetries int
	// LookupEnv reads FRANKFURTER_MIN_REQUEST_INTERVAL; os.LookupEnv when nil.
	LookupEnv func(string) (string, bool)
	// Sleep waits between retries and for the pacing; time.Sleep when nil.
	Sleep func(time.Duration)

	lastRequest time.Time
}

// NewFrankfurter is Provider::Frankfurter.new at baseURL (BaseURLFromEnv),
// with a 20 s timeout and 3 retries.
func NewFrankfurter(baseURL string) *Frankfurter {
	return &Frankfurter{BaseURL: baseURL, Timeout: defaultTimeout, MaxRetries: defaultMaxRetries}
}

// BaseURLFromEnv is #base_url: FRANKFURTER_URL unless blank, else the
// public API.
func BaseURLFromEnv(getenv func(string) string) string {
	if value := getenv("FRANKFURTER_URL"); strings.TrimSpace(value) != "" {
		return value
	}
	return DefaultBaseURL
}

// sanitizeCurrency is code.to_s.upcase.gsub(/[^A-Z]/, "").
func sanitizeCurrency(code string) string {
	return nonLetters.ReplaceAllString(strings.ToUpper(code), "")
}

var nonLetters = regexp.MustCompile(`[^A-Z]`)

// FetchExchangeRate is #fetch_exchange_rate without the rate validation:
// GET /rate/{from}/{to}?date=..., whose date may be an earlier trading day.
func (f *Frankfurter) FetchExchangeRate(ctx context.Context, from, to string, date balance.Date) (Rate, error) {
	from, to = sanitizeCurrency(from), sanitizeCurrency(to)
	if from == to {
		return Rate{Date: date, From: from, To: to, Rate: 1}, nil
	}
	body, err := f.getJSON(ctx, "/rate/"+from+"/"+to, url.Values{"date": {date.String()}})
	if err != nil {
		return Rate{}, err
	}
	object, ok := body.(map[string]any)
	if !ok || !rubyTruthy(object["rate"]) {
		return Rate{}, &ProviderError{Message: "Unexpected Frankfurter response shape"}
	}
	parsed, err := rubyDateParse(rubyToS(object["date"]))
	if err != nil {
		return Rate{}, &ProviderError{Message: "Invalid date in Frankfurter response: " + err.Error()}
	}
	rate, err := rubyToF(object["rate"])
	if err != nil {
		return Rate{}, &ProviderError{Message: err.Error()}
	}
	return Rate{Date: parsed, From: from, To: to, Rate: rate}, nil
}

// FetchExchangeRates is #fetch_exchange_rates without the rate validation:
// GET /rates?base=&quotes=&from=&to=, the entries quoting `to` with a rate,
// by date.
func (f *Frankfurter) FetchExchangeRates(ctx context.Context, from, to string, start, end balance.Date) ([]Rate, error) {
	from, to = sanitizeCurrency(from), sanitizeCurrency(to)
	if from == to {
		var rates []Rate
		for d := start; d <= end; d++ {
			rates = append(rates, Rate{Date: d, From: from, To: to, Rate: 1})
		}
		return rates, nil
	}
	body, err := f.getJSON(ctx, "/rates", url.Values{"base": {from}, "quotes": {to}, "from": {start.String()}, "to": {end.String()}})
	if err != nil {
		return nil, err
	}
	entries, ok := body.([]any)
	if !ok {
		return nil, &ProviderError{Message: "Unexpected Frankfurter response shape (expected an array)"}
	}
	var rates []Rate
	for _, raw := range entries {
		entry, ok := raw.(map[string]any)
		if !ok || entry["quote"] != to {
			continue
		}
		value, present := entry["rate"]
		if !present || value == nil {
			continue
		}
		date, err := rubyDateParse(rubyToS(entry["date"]))
		if err != nil {
			return nil, &ProviderError{Message: "Invalid date in Frankfurter response: " + err.Error()}
		}
		rate, err := rubyToF(value)
		if err != nil {
			return nil, &ProviderError{Message: err.Error()}
		}
		rates = append(rates, Rate{Date: date, From: from, To: to, Rate: rate})
	}
	sort.SliceStable(rates, func(i, j int) bool { return rates[i].Date < rates[j].Date })
	return rates, nil
}

// getJSON is #get_json: the pacing, then a GET through Faraday's retry
// (timeouts and failed connections, 3 times, 0.5 s doubling plus up to
// half an interval at random) and raise_error (any 4xx or 5xx fails), and
// JSON.parse of the body.
func (f *Frankfurter) getJSON(ctx context.Context, path string, params url.Values) (any, error) {
	if err := f.throttle(); err != nil {
		return nil, &ProviderError{Message: err.Error()}
	}
	target := f.BaseURL + path
	if encoded := params.Encode(); encoded != "" {
		target += "?" + encoded
	}
	body, err := f.getWithRetries(ctx, target)
	if err != nil {
		return nil, err
	}
	value, err := parseRubyJSON(body)
	if err != nil {
		return nil, &ProviderError{Message: "Invalid Frankfurter response: " + err.Error()}
	}
	return value, nil
}

func (f *Frankfurter) getWithRetries(ctx context.Context, target string) ([]byte, error) {
	retries := f.MaxRetries
	for {
		body, err := f.get(ctx, target)
		if err == nil || !err.Unreachable || retries <= 0 {
			if err != nil {
				return nil, err
			}
			return body, nil
		}
		retryIndex := f.MaxRetries - retries
		interval := retryInterval*math.Pow(retryBackoff, float64(retryIndex)) + rand.Float64()*retryRandomness*retryInterval
		f.sleep(time.Duration(interval * float64(time.Second)))
		retries--
	}
}

// get is one attempt. An error without an HTTP response (a timeout, a
// connection that failed or broke) is Unreachable, which Faraday retries.
func (f *Frankfurter) get(ctx context.Context, target string) ([]byte, *ProviderError) {
	openTimeout := min(maxOpenTimeout, f.Timeout)
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: openTimeout}).DialContext,
			TLSHandshakeTimeout:   openTimeout,
			ResponseHeaderTimeout: f.Timeout,
			DisableKeepAlives:     true,
		},
		Timeout: openTimeout + 2*f.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, &ProviderError{Message: err.Error()}
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Faraday v2.15.1")
	response, err := client.Do(request)
	if err != nil {
		return nil, &ProviderError{Message: err.Error(), Unreachable: true}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, &ProviderError{Message: err.Error(), Unreachable: true}
	}
	switch {
	case response.StatusCode == http.StatusTooManyRequests:
		return nil, &ProviderError{Message: "Frankfurter rate limit exceeded", RateLimited: true}
	case response.StatusCode >= 400:
		return nil, &ProviderError{Message: fmt.Sprintf("the server responded with status %d for GET %s", response.StatusCode, target)}
	}
	return body, nil
}

func (f *Frankfurter) sleep(d time.Duration) {
	if d <= 0 {
		return
	}
	if f.Sleep != nil {
		f.Sleep(d)
		return
	}
	time.Sleep(d)
}

// throttle is RateLimitable#throttle_request: at least the minimum interval
// (FRANKFURTER_MIN_REQUEST_INTERVAL, strict) since this instance's last
// request.
func (f *Frankfurter) throttle() error {
	interval, err := f.minRequestInterval()
	if err != nil {
		return err
	}
	elapsed := time.Since(f.lastRequest).Seconds()
	f.sleep(time.Duration((interval - elapsed) * float64(time.Second)))
	f.lastRequest = time.Now()
	return nil
}

func (f *Frankfurter) minRequestInterval() (float64, error) {
	const key = "FRANKFURTER_MIN_REQUEST_INTERVAL"
	lookup := f.LookupEnv
	if lookup == nil {
		lookup = os.LookupEnv
	}
	raw, set := lookup(key)
	if !set {
		return defaultMinRequestInterval, nil
	}
	interval, err := rubyStrictFloat(raw)
	if err != nil || math.IsInf(interval, 0) || math.IsNaN(interval) || interval <= 0 {
		return 0, fmt.Errorf("%s must be a positive number of seconds, got %q", key, raw)
	}
	return interval, nil
}

// rubyStrictFloat is Float(value, exception: false) on a String.
func rubyStrictFloat(s string) (float64, error) {
	text := strings.TrimSpace(s)
	if text == "" || strings.Contains(text, "__") || strings.HasPrefix(text, "_") || strings.HasSuffix(text, "_") {
		return 0, fmt.Errorf("invalid value for Float(): %q", s)
	}
	return strconv.ParseFloat(strings.ReplaceAll(text, "_", ""), 64)
}

// parseRubyJSON is JSON.parse: numbers kept as their text.
func parseRubyJSON(body []byte) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(string(body)))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("unexpected token after the JSON value")
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected token after the JSON value")
	}
	return value, nil
}

func rubyTruthy(v any) bool {
	return v != nil && v != false
}

// rubyToF is #to_f on a parsed JSON value; true, arrays and hashes have
// none (NoMethodError).
func rubyToF(v any) (float64, error) {
	switch v := v.(type) {
	case json.Number:
		return jsonNumberToF(string(v))
	case string:
		return rubyStringToF(v), nil
	case nil:
		return 0, nil
	}
	return 0, fmt.Errorf("undefined method 'to_f' for %v", v)
}

// rubyToS is #to_s on a parsed JSON value, for Date.parse.
func rubyToS(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		if strings.ContainsAny(string(v), ".eE") {
			f, _ := jsonNumberToF(string(v))
			return rubyFloatToS(f)
		}
		return string(v)
	case bool:
		return strconv.FormatBool(v)
	}
	return fmt.Sprint(v)
}

var (
	isoDate     = regexp.MustCompile(`^\s*([+-]?\d{4,})-(\d{1,2})-(\d{1,2})(?:[T\s].*)?\s*$`)
	compactDate = regexp.MustCompile(`^\s*(\d{4})(\d{2})(\d{2})(?:[T\s].*)?\s*$`)
)

// rubyDateParse is Date.parse for the forms a date API answers with
// (2026-01-02, with or without a time after it, and 20260102); anything
// else fails as Date::Error does.
func rubyDateParse(s string) (balance.Date, error) {
	match := isoDate.FindStringSubmatch(s)
	if match == nil {
		match = compactDate.FindStringSubmatch(s)
	}
	if match == nil {
		return 0, errors.New("invalid date")
	}
	year, _ := strconv.Atoi(match[1])
	month, _ := strconv.Atoi(match[2])
	day, _ := strconv.Atoi(match[3])
	date := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if date.Year() != year || int(date.Month()) != month || date.Day() != day {
		return 0, errors.New("invalid date")
	}
	return balance.NewDate(year, time.Month(month), day), nil
}
