package exchangerates

import (
	"context"
	"fmt"
	"math"

	"github.com/guusli/visst/server/internal/balance"
)

const providerClass = "Provider::Frankfurter"

// validFloatRate is ExchangeRate.valid_rate? of a Float: finite and positive.
func validFloatRate(f float64) bool {
	return !math.IsInf(f, 0) && !math.IsNaN(f) && f > 0
}

// fetchExchangeRate is Provider::Frankfurter#fetch_exchange_rate with
// RateValidation: an unusable rate is logged and reported as a failure.
func (r *Run) fetchExchangeRate(ctx context.Context, p *Frankfurter, from, to string, date balance.Date) (Rate, *ProviderError) {
	rate, err := p.FetchExchangeRate(ctx, from, to, date)
	if err != nil {
		return Rate{}, asProviderError(err)
	}
	if validFloatRate(rate.Rate) {
		return rate, nil
	}
	r.reportInvalidRates(ctx, from, to, []Rate{rate})
	return Rate{}, &ProviderError{Message: fmt.Sprintf("%s returned an invalid exchange rate for %s/%s on %s: %s", providerClass, from, to, date, rubyFloatToS(rate.Rate))}
}

// fetchExchangeRates is #fetch_exchange_rates with RateValidation: unusable
// rows are logged and dropped.
func (r *Run) fetchExchangeRates(ctx context.Context, p *Frankfurter, from, to string, start, end balance.Date) ([]Rate, *ProviderError) {
	rates, err := p.FetchExchangeRates(ctx, from, to, start, end)
	if err != nil {
		return nil, asProviderError(err)
	}
	var valid, invalid []Rate
	for _, rate := range rates {
		if validFloatRate(rate.Rate) {
			valid = append(valid, rate)
		} else {
			invalid = append(invalid, rate)
		}
	}
	if len(invalid) == 0 {
		return rates, nil
	}
	r.reportInvalidRates(ctx, from, to, invalid)
	return valid, nil
}

func (r *Run) reportInvalidRates(ctx context.Context, from, to string, rates []Rate) {
	listed := make([]map[string]string, len(rates))
	for i, rate := range rates {
		listed[i] = map[string]string{"date": rate.Date.String(), "rate": rubyFloatToS(rate.Rate)}
	}
	r.captureDebugLog(ctx, debugLog{
		level:    "warn",
		message:  fmt.Sprintf("%s returned %d invalid exchange rate(s) for %s/%s", providerClass, len(rates), from, to),
		source:   providerClass,
		metadata: map[string]any{"from": from, "to": to, "rates": listed},
	})
}

func asProviderError(err error) *ProviderError {
	if providerErr, ok := err.(*ProviderError); ok {
		return providerErr
	}
	return &ProviderError{Message: err.Error()}
}
