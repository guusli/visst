package balance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

// syncCache is Balance::SyncCache: the account's entries through today
// (pending ones and split parents left out), converted into the account's
// currency and grouped by date. Loaded on first use, as Rails loads it, so a
// calculation that looks at no day writes no missing-rate log either.
type syncCache struct {
	account   *account
	startDate *Date

	loaded        bool
	byDate        map[Date][]cachedEntry
	unconvertible int
}

type cachedEntry struct {
	entryableType string
	valuationKind *string
	amount        decimal.Decimal
}

func (e cachedEntry) valuation() bool   { return e.entryableType == "Valuation" }
func (e cachedEntry) transaction() bool { return e.entryableType == "Transaction" }

// reconciliation is valuation.entryable.reconciliation?; Rails fails on a
// valuation entry whose valuation row is gone.
func (e cachedEntry) reconciliation() (bool, error) {
	if e.valuationKind == nil {
		return false, errors.New("valuation entry without its valuation")
	}
	return *e.valuationKind == "reconciliation", nil
}

func newSyncCache(a *account, startDate *Date) *syncCache {
	return &syncCache{account: a, startDate: startDate}
}

// valuation is #get_valuation: the day's first valuation entry.
func (c *syncCache) valuation(ctx context.Context, date Date) (*cachedEntry, error) {
	if err := c.load(ctx); err != nil {
		return nil, err
	}
	for i, e := range c.byDate[date] {
		if e.valuation() {
			return &c.byDate[date][i], nil
		}
	}
	return nil, nil
}

// transactionAmounts is #get_entries mapped to amounts.
func (c *syncCache) transactionAmounts(ctx context.Context, date Date) ([]decimal.Decimal, error) {
	if err := c.load(ctx); err != nil {
		return nil, err
	}
	var amounts []decimal.Decimal
	for _, e := range c.byDate[date] {
		if e.transaction() {
			amounts = append(amounts, e.amount)
		}
	}
	return amounts, nil
}

func (c *syncCache) load(ctx context.Context) error {
	if c.loaded {
		return nil
	}
	q := c.account.q
	rows, err := q.SyncCacheEntries(ctx, store.SyncCacheEntriesParams{
		AccountID: c.account.id, Through: pgDate(c.account.today), FromDate: optionalPgDate(c.startDate),
	})
	if err != nil {
		return fmt.Errorf("entries of %s: %w", c.account.id, err)
	}
	kinds, rates, err := c.loadEntryables(ctx, rows)
	if err != nil {
		return err
	}
	conv := converter{q: q, to: c.account.currency, fetch: c.account.fetchRate}
	var missingPairs []string
	c.byDate = map[Date][]cachedEntry{}
	for _, row := range rows {
		date, _, err := fromPgDate(row.Date)
		if err != nil {
			return err
		}
		entry, missing, err := c.convertEntry(ctx, &conv, row, kinds, rates)
		if err != nil {
			return fmt.Errorf("entry %s: %w", row.ID, err)
		}
		if missing != "" {
			c.unconvertible++
			if !containsString(missingPairs, missing) {
				missingPairs = append(missingPairs, missing)
			}
			continue
		}
		c.byDate[date] = append(c.byDate[date], entry)
	}
	c.loaded = true
	if c.unconvertible > 0 {
		return c.reportMissingRates(ctx, missingPairs)
	}
	return nil
}

// loadEntryables is includes(:entryable): the valuations' kinds and the
// transactions' exchange rates.
func (c *syncCache) loadEntryables(ctx context.Context, rows []store.SyncCacheEntriesRow) (map[string]string, map[string]store.TransactionExchangeRatesRow, error) {
	var valuationIDs, transactionIDs []string
	for _, row := range rows {
		if row.EntryableType == nil || row.EntryableID == nil {
			continue
		}
		switch *row.EntryableType {
		case "Valuation":
			valuationIDs = append(valuationIDs, *row.EntryableID)
		case "Transaction":
			transactionIDs = append(transactionIDs, *row.EntryableID)
		default:
			return nil, nil, fmt.Errorf("entry %s has entryable type %q, which Rails cannot load", row.ID, *row.EntryableType)
		}
	}
	kinds := map[string]string{}
	if len(valuationIDs) > 0 {
		found, err := c.account.q.ValuationKinds(ctx, valuationIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("valuations of %s: %w", c.account.id, err)
		}
		for _, v := range found {
			kinds[v.ID] = v.Kind
		}
	}
	rates := map[string]store.TransactionExchangeRatesRow{}
	if len(transactionIDs) > 0 {
		found, err := c.account.q.TransactionExchangeRates(ctx, transactionIDs)
		if err != nil {
			return nil, nil, fmt.Errorf("transactions of %s: %w", c.account.id, err)
		}
		for _, t := range found {
			rates[t.ID] = t
		}
	}
	return kinds, rates, nil
}

// convertEntry is one step of #converted_entries: the entry in the account's
// currency, or the "FROM->TO" pair whose rate is missing. The converted
// amount is assigned to the entry's decimal(19, 4) attribute, so Rails
// rounds it to 4 places (half away from zero) there.
func (c *syncCache) convertEntry(ctx context.Context, conv *converter, row store.SyncCacheEntriesRow, kinds map[string]string, rates map[string]store.TransactionExchangeRatesRow) (cachedEntry, string, error) {
	entry := cachedEntry{}
	if row.EntryableType != nil {
		entry.entryableType = *row.EntryableType
	}
	customRate := ""
	if row.EntryableID != nil {
		switch entry.entryableType {
		case "Valuation":
			if kind, ok := kinds[*row.EntryableID]; ok {
				entry.valuationKind = &kind
			}
		case "Transaction":
			if t, ok := rates[*row.EntryableID]; ok {
				rate, err := transactionExchangeRate(t)
				if err != nil {
					return entry, "", err
				}
				customRate = rate
			}
		}
	}
	amount, ok, err := fromNumeric(row.Amount)
	if err != nil {
		return entry, "", err
	}
	if !ok {
		return entry, "", errors.New("entry has no amount")
	}
	date, _, err := fromPgDate(row.Date)
	if err != nil {
		return entry, "", err
	}
	converted, missing, err := conv.exchange(ctx, amount, row.Currency, date, customRate)
	if err != nil || missing != "" {
		return entry, missing, err
	}
	entry.amount = converted.Round(4)
	return entry, "", nil
}

func (c *syncCache) reportMissingRates(ctx context.Context, pairs []string) error {
	noun := "entries"
	if c.unconvertible == 1 {
		noun = "entry"
	}
	metadata, err := json.Marshal(map[string]any{
		"account_currency":          c.account.currency,
		"missing_rate_pairs":        pairs,
		"unconvertible_entry_count": c.unconvertible,
	})
	if err != nil {
		return err
	}
	familyID := c.account.familyID
	err = c.account.q.InsertBalanceDebugLogEntry(ctx, store.InsertBalanceDebugLogEntryParams{
		Message:   fmt.Sprintf("Excluded %d %s from balance calculation: no exchange rate available", c.unconvertible, noun),
		Metadata:  metadata,
		FamilyID:  &familyID,
		AccountID: c.account.id,
		Now:       pgTimestamp(c.account.now()),
	})
	if err != nil {
		return fmt.Errorf("debug log entry for %s: %w", c.account.id, err)
	}
	return nil
}

func containsString(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}

// transactionExchangeRate is Transaction#exchange_rate
// (extra&.dig("exchange_rate")) as raw JSON, "" for nil. Rails reads it for
// every transaction entry and fails when extra is not a hash.
func transactionExchangeRate(t store.TransactionExchangeRatesRow) (string, error) {
	switch t.ExtraType {
	case "", "null":
		return "", nil
	case "object":
		if t.ExchangeRate == "null" {
			return "", nil
		}
		return t.ExchangeRate, nil
	}
	return "", fmt.Errorf("transaction %s: extra is a JSON %s, Rails cannot dig into it", t.ID, t.ExtraType)
}

// customRateToD is what Money#exchange_to does with a custom rate: present?
// then to_d. present is false for a blank value (the stored rate is looked
// up instead); usable is false for a rate that is no number (NaN). Values
// without to_d in Ruby (true, a non-empty array or hash) are errors, as the
// whole sync fails there.
func customRateToD(raw string) (value decimal.Decimal, present, usable bool, err error) {
	if raw == "" || raw == "false" || raw == "[]" || raw == "{}" {
		return decimal.Zero, false, false, nil
	}
	switch raw[0] {
	case '"':
		var s string
		if err := json.Unmarshal([]byte(raw), &s); err != nil {
			return decimal.Zero, true, false, err
		}
		if rubyBlank(s) {
			return decimal.Zero, false, false, nil
		}
		value, err := stringToD(s)
		if errors.Is(err, errNaN) {
			return decimal.Zero, true, false, nil
		}
		return value, true, err == nil, err
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		value, err := jsonNumberToD(raw)
		if err != nil {
			return decimal.Zero, true, false, fmt.Errorf("exchange rate %s: %w", raw, err)
		}
		return value, true, true, nil
	}
	return decimal.Zero, true, false, fmt.Errorf("exchange rate %s has no to_d in Ruby", raw)
}

// jsonNumberToD is to_d of the number Ruby's JSON parser makes: an Integer
// when the text has no fraction or exponent, else a Float.
func jsonNumberToD(raw string) (decimal.Decimal, error) {
	if !strings.ContainsAny(raw, ".eE") {
		return decimal.NewFromString(raw)
	}
	var f float64
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return decimal.Zero, err
	}
	return floatToD(f)
}

// converter is Money#exchange_to with ExchangeRate.find_or_fetch_rate as its
// store: the stored rate of the day, else the newest of the five days
// before, else the provider's (fetch), stored as it answers. Without fetch
// a rate that is not stored is missing, as in Rails when the provider does
// not answer.
type converter struct {
	q     *store.Queries
	to    string
	fetch RateFetcher
}

func (c *converter) exchange(ctx context.Context, amount decimal.Decimal, currency *string, date Date, customRate string) (decimal.Decimal, string, error) {
	if currency == nil {
		return decimal.Zero, "", errors.New("entry has no currency (Money::Currency.new(nil) raises)")
	}
	from, ok := isoCodes[strings.ToLower(*currency)]
	if !ok {
		return decimal.Zero, "", fmt.Errorf("unknown currency %q", *currency)
	}
	to, ok := isoCodes[strings.ToLower(c.to)]
	if !ok {
		return decimal.Zero, "", fmt.Errorf("unknown currency %q", c.to)
	}
	if from == to {
		return amount, "", nil
	}
	var rate *decimal.Decimal
	custom, present, usable, err := customRateToD(customRate)
	if err != nil {
		return decimal.Zero, "", err
	}
	if present {
		if usable {
			rate = &custom
		}
	} else {
		stored, err := c.storedRate(ctx, from, to, date)
		if err != nil {
			return decimal.Zero, "", err
		}
		rate = stored
	}
	if rate == nil || !rate.IsPositive() {
		return decimal.Zero, from + "->" + to, nil
	}
	return amount.Mul(*rate), "", nil
}

func (c *converter) storedRate(ctx context.Context, from, to string, date Date) (*decimal.Decimal, error) {
	rate, err := c.q.StoredExchangeRateOn(ctx, store.StoredExchangeRateOnParams{FromCurrency: from, ToCurrency: to, Date: pgDate(date)})
	if errors.Is(err, pgx.ErrNoRows) {
		rate, err = c.q.NearestStoredExchangeRate(ctx, store.NearestStoredExchangeRateParams{
			FromCurrency: from, ToCurrency: to, FromDate: pgDate(date - nearestRateLookbackDays), ToDate: pgDate(date),
		})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return c.fetchRate(ctx, from, to, date)
	}
	if err != nil {
		return nil, fmt.Errorf("exchange rate %s/%s on %s: %w", from, to, date, err)
	}
	value, ok, err := fromNumeric(rate)
	if err != nil || !ok {
		return nil, err
	}
	return &value, nil
}

func (c *converter) fetchRate(ctx context.Context, from, to string, date Date) (*decimal.Decimal, error) {
	if c.fetch == nil {
		return nil, nil
	}
	return c.fetch(ctx, from, to, date)
}

// ExchangeRate::Provided::NEAREST_RATE_LOOKBACK_DAYS
const nearestRateLookbackDays = 5
