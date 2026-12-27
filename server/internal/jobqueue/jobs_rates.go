package jobqueue

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/guusli/visst/server/internal/balance"
	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/jobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// balanceRefreshArgs are the rates that were stored.
type balanceRefreshArgs struct {
	Rates []storedRateArg `json:"rates"`
}

// storedRateArg is one of them. TimeZone is the zone StoredAt is held in.
type storedRateArg struct {
	From     string    `json:"from"`
	To       string    `json:"to"`
	Date     string    `json:"date"`
	StoredAt time.Time `json:"stored_at"`
	TimeZone string    `json:"time_zone"`
}

func init() {
	Register(JobType{Class: jobs.ImportMarketData, Perform: performImportMarketData})
	Register(JobType{Class: jobs.RefreshRatedBalances, Perform: performBalanceRefresh})
}

func storedRateArgs(rates []exchangerates.StoredRate) balanceRefreshArgs {
	args := balanceRefreshArgs{Rates: make([]storedRateArg, len(rates))}
	for i, rate := range rates {
		zone := "UTC"
		if rate.Zone != nil {
			zone = rate.Zone.String()
		}
		args.Rates[i] = storedRateArg{From: rate.From, To: rate.To, Date: rate.Date.String(), StoredAt: rate.StoredAt.UTC(), TimeZone: zone}
	}
	return args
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

func decodeImportMarketDataArgs(raw json.RawMessage) (jobs.ImportMarketDataArgs, error) {
	args := jobs.ImportMarketDataArgs{Mode: "full"}
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, fmt.Errorf("ImportMarketDataJob arguments: %w", err)
	}
	return args, nil
}

func decodeStoredRates(raw json.RawMessage) ([]exchangerates.StoredRate, error) {
	var args balanceRefreshArgs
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
