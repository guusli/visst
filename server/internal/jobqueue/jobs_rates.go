package jobqueue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// Exchange rate job classes.
const (
	ImportMarketDataJobClass           = "ImportMarketDataJob"
	ExchangeRateBalanceRefreshJobClass = "ExchangeRateBalanceRefreshJob"
)

// ImportMarketDataJobArgs are ImportMarketDataJob's options hash, as the
// market data schedule passes it ({ "mode" => "full", "clear_cache" => false }).
type ImportMarketDataJobArgs struct {
	Mode       string `json:"mode"`
	ClearCache bool   `json:"clear_cache"`
}

// ExchangeRateBalanceRefreshJobArgs are the rates ExchangeRate::BalanceRefresh
// was given.
type ExchangeRateBalanceRefreshJobArgs struct {
	Rates []StoredRateArg `json:"rates"`
}

// StoredRateArg is one { from:, to:, date:, stored_at: } hash; TimeZone is
// the zone stored_at is held in (its TimeWithZone's).
type StoredRateArg struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	Date     string    `json:"date"`
	StoredAt time.Time `json:"stored_at"`
	TimeZone string    `json:"time_zone"`
}

func init() {
	Register(JobType{
		Class: ImportMarketDataJobClass, Perform: performImportMarketData,
		RailsArgs: importMarketDataRailsArgs, FromRails: importMarketDataFromRails,
	})
	Register(JobType{
		Class: ExchangeRateBalanceRefreshJobClass, Perform: performBalanceRefresh,
		RailsArgs: balanceRefreshRailsArgs, FromRails: balanceRefreshFromRails,
	})
}

// configureExchangeRates points the exchange rate service's balance
// refreshes at the router and its import lock at Rails' cache.
func configureExchangeRates(router *Router, rails *railsjobs.Client, config syncs.Config) {
	if config.ExchangeRates == nil {
		return
	}
	config.ExchangeRates.Refresher = router
	if config.ExchangeRates.Cache == nil && rails != nil {
		config.ExchangeRates.Cache = rails
	}
}

// EnqueueImportMarketDataJob is ImportMarketDataJob.perform_later(opts) on
// Go's queue.
func (r *Router) EnqueueImportMarketDataJob(ctx context.Context, args ImportMarketDataJobArgs, timezone string) error {
	queue, _ := railsjobs.QueueFor(ImportMarketDataJobClass)
	if _, err := Enqueue(ctx, r.pool, NewJob{Class: ImportMarketDataJobClass, Queue: queue, Args: args, Timezone: timezone}); err != nil {
		return err
	}
	r.wake()
	return nil
}

// EnqueueExchangeRateBalanceRefreshJob is ExchangeRateBalanceRefreshJob.perform_later(rates)
// on Go's queue.
func (r *Router) EnqueueExchangeRateBalanceRefreshJob(ctx context.Context, rates []exchangerates.StoredRate, timezone string) error {
	args := ExchangeRateBalanceRefreshJobArgs{Rates: make([]StoredRateArg, len(rates))}
	for i, rate := range rates {
		zone := "UTC"
		if rate.Zone != nil {
			zone = rate.Zone.String()
		}
		args.Rates[i] = StoredRateArg{From: rate.From, To: rate.To, Date: rate.Date.String(), StoredAt: rate.StoredAt.UTC(), TimeZone: zone}
	}
	queue, _ := railsjobs.QueueFor(ExchangeRateBalanceRefreshJobClass)
	if _, err := Enqueue(ctx, r.pool, NewJob{Class: ExchangeRateBalanceRefreshJobClass, Queue: queue, Args: args, Timezone: timezone}); err != nil {
		return err
	}
	r.wake()
	return nil
}

func performImportMarketData(ctx context.Context, run *Run) error {
	args, err := decodeImportMarketDataArgs(run.Job.Args)
	if err != nil {
		return err
	}
	return run.Runner.PerformImportMarketDataJob(ctx, run.Conn, syncs.ImportMarketDataJob{
		Mode: args.Mode, ClearCache: args.ClearCache, Timezone: run.Job.Timezone,
	})
}

func performBalanceRefresh(ctx context.Context, run *Run) error {
	rates, err := decodeStoredRates(run.Job.Args)
	if err != nil {
		return err
	}
	return run.Runner.PerformExchangeRateBalanceRefreshJob(ctx, run.Conn, syncs.ExchangeRateBalanceRefreshJob{Rates: rates, Timezone: run.Job.Timezone})
}

func decodeImportMarketDataArgs(raw json.RawMessage) (ImportMarketDataJobArgs, error) {
	args := ImportMarketDataJobArgs{Mode: "full"}
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, fmt.Errorf("ImportMarketDataJob arguments: %w", err)
	}
	return args, nil
}

func decodeStoredRates(raw json.RawMessage) ([]exchangerates.StoredRate, error) {
	var args ExchangeRateBalanceRefreshJobArgs
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("ExchangeRateBalanceRefreshJob arguments: %w", err)
	}
	rates := make([]exchangerates.StoredRate, len(args.Rates))
	for i, arg := range args.Rates {
		date, err := balance.ParseDate(arg.Date)
		if err != nil {
			return nil, fmt.Errorf("ExchangeRateBalanceRefreshJob date %q: %w", arg.Date, err)
		}
		zone, err := time.LoadLocation(arg.TimeZone)
		if err != nil {
			return nil, fmt.Errorf("ExchangeRateBalanceRefreshJob zone %q: %w", arg.TimeZone, err)
		}
		rates[i] = exchangerates.StoredRate{From: arg.From, To: arg.To, Date: date, StoredAt: arg.StoredAt, Zone: zone}
	}
	return rates, nil
}

// importMarketDataRailsArgs: sidekiq-cron enqueues the schedule's options
// as a Hash with string keys.
func importMarketDataRailsArgs(raw json.RawMessage) ([]any, error) {
	args, err := decodeImportMarketDataArgs(raw)
	if err != nil {
		return nil, err
	}
	return []any{railsjobs.Hash{
		{Key: "mode", Value: args.Mode, StringKey: true},
		{Key: "clear_cache", Value: args.ClearCache, StringKey: true},
	}}, nil
}

// balanceRefreshRailsArgs: one argument, the array of
// { from:, to:, date: Date, stored_at: TimeWithZone } hashes.
func balanceRefreshRailsArgs(raw json.RawMessage) ([]any, error) {
	rates, err := decodeStoredRates(raw)
	if err != nil {
		return nil, err
	}
	hashes := make([]any, len(rates))
	for i, rate := range rates {
		hashes[i] = railsjobs.Hash{
			{Key: "from", Value: rate.From},
			{Key: "to", Value: rate.To},
			{Key: "date", Value: railsjobs.DateOf(rate.Date.Time())},
			{Key: "stored_at", Value: railsjobs.TimeWithZone{Time: rate.StoredAt.In(rate.Zone)}},
		}
	}
	return []any{hashes}, nil
}

// importMarketDataFromRails reads perform_later's options hash, with string
// keys (sidekiq-cron's) or symbol keys, as opts.symbolize_keys does; mode
// may be a String or a Symbol, and defaults to full.
func importMarketDataFromRails(args []any) (any, error) {
	result := ImportMarketDataJobArgs{Mode: "full"}
	if len(args) != 1 {
		return nil, fmt.Errorf("ImportMarketDataJob takes one argument, got %d", len(args))
	}
	opts, ok := args[0].(railsjobs.Hash)
	if !ok {
		return nil, fmt.Errorf("ImportMarketDataJob argument is %T, not a Hash", args[0])
	}
	for _, pair := range opts {
		switch pair.Key {
		case "mode":
			mode, err := rubyName(pair.Value)
			if err != nil {
				return nil, fmt.Errorf("ImportMarketDataJob mode: %w", err)
			}
			result.Mode = mode
		case "clear_cache":
			clearCache, ok := pair.Value.(bool)
			if !ok {
				return nil, fmt.Errorf("ImportMarketDataJob clear_cache is %T, not a boolean", pair.Value)
			}
			result.ClearCache = clearCache
		}
	}
	return result, nil
}

func rubyName(value any) (string, error) {
	switch v := value.(type) {
	case string:
		return v, nil
	case railsjobs.Symbol:
		return string(v), nil
	}
	return "", fmt.Errorf("%T is not a String or Symbol", value)
}

// balanceRefreshFromRails reads ExchangeRate::BalanceRefresh's argument: an
// array of { from:, to:, date: Date, stored_at: TimeWithZone } hashes.
func balanceRefreshFromRails(args []any) (any, error) {
	if len(args) != 1 {
		return nil, fmt.Errorf("ExchangeRateBalanceRefreshJob takes one argument, got %d", len(args))
	}
	hashes, ok := args[0].([]any)
	if !ok {
		return nil, fmt.Errorf("ExchangeRateBalanceRefreshJob argument is %T, not an Array", args[0])
	}
	result := ExchangeRateBalanceRefreshJobArgs{Rates: make([]StoredRateArg, len(hashes))}
	for i, value := range hashes {
		rate, err := storedRateFromRails(value)
		if err != nil {
			return nil, fmt.Errorf("ExchangeRateBalanceRefreshJob rate %d: %w", i, err)
		}
		result.Rates[i] = rate
	}
	return result, nil
}

func storedRateFromRails(value any) (StoredRateArg, error) {
	hash, ok := value.(railsjobs.Hash)
	if !ok {
		return StoredRateArg{}, fmt.Errorf("%T is not a Hash", value)
	}
	var rate StoredRateArg
	for _, pair := range hash {
		switch pair.Key {
		case "from", "to":
			text, ok := pair.Value.(string)
			if !ok {
				return StoredRateArg{}, fmt.Errorf("%s is %T, not a String", pair.Key, pair.Value)
			}
			if pair.Key == "from" {
				rate.From = text
			} else {
				rate.To = text
			}
		case "date":
			date, ok := pair.Value.(railsjobs.Date)
			if !ok {
				return StoredRateArg{}, fmt.Errorf("date is %T, not a Date", pair.Value)
			}
			rate.Date = fmt.Sprintf("%04d-%02d-%02d", date.Year, date.Month, date.Day)
		case "stored_at":
			storedAt, ok := pair.Value.(railsjobs.TimeWithZone)
			if !ok {
				return StoredRateArg{}, fmt.Errorf("stored_at is %T, not a TimeWithZone", pair.Value)
			}
			rate.StoredAt = storedAt.Time.UTC()
			rate.TimeZone = storedAt.Time.Location().String()
		}
	}
	return rate, nil
}
