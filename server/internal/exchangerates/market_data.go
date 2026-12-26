package exchangerates

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
)

// MarketDataImporter::SNAPSHOT_DAYS.
const snapshotDays = 31

// InvalidModeError is MarketDataImporter::InvalidModeError.
type InvalidModeError struct{ Mode string }

func (e *InvalidModeError) Error() string {
	return fmt.Sprintf("Invalid mode for MarketDataImporter, can only be :full or :snapshot, but was %s", e.Mode)
}

// pairStart is a currency pair and the earliest date a rate is needed.
type pairStart struct {
	from, to string
	start    balance.Date
}

// pairDates keeps the pairs in the order Ruby's Hash first saw them.
type pairDates struct {
	order []ratePair
	start map[ratePair]balance.Date
}

func newPairDates() *pairDates { return &pairDates{start: map[ratePair]balance.Date{}} }

func (p *pairDates) add(from, to string, date balance.Date) {
	key := ratePair{from, to}
	current, ok := p.start[key]
	if !ok {
		p.order = append(p.order, key)
		p.start[key] = date
		return
	}
	p.start[key] = min(current, date)
}

func (p *pairDates) list() []pairStart {
	out := make([]pairStart, len(p.order))
	for i, key := range p.order {
		out[i] = pairStart{from: key.from, to: key.to, start: p.start[key]}
	}
	return out
}

// ImportMarketData is MarketDataImporter.new(mode:, clear_cache:)
// .import_exchange_rates, as ImportMarketDataJob runs it: every pair the
// accounts need, from its first entry (full) or the last 31 days
// (snapshot), through today.
func (r *Run) ImportMarketData(ctx context.Context, mode string, clearCache bool) error {
	if mode != "full" && mode != "snapshot" {
		return &InvalidModeError{Mode: mode}
	}
	pairs, err := r.requiredExchangeRatePairs(ctx)
	if err != nil {
		return err
	}
	today := r.today()
	for _, pair := range pairs {
		start := pair.start
		if mode == "snapshot" {
			start = r.defaultStartDate()
		}
		if err := r.ImportProviderRates(ctx, pair.from, pair.to, start, today, clearCache); err != nil {
			return err
		}
	}
	return nil
}

// defaultStartDate is SNAPSHOT_DAYS.days.ago.to_date.
func (r *Run) defaultStartDate() balance.Date {
	now := r.now().In(r.location())
	return balance.DateIn(now.AddDate(0, 0, -snapshotDays), r.location())
}

// requiredExchangeRatePairs is #required_exchange_rate_pairs.
func (r *Run) requiredExchangeRatePairs(ctx context.Context) ([]pairStart, error) {
	pairs := newPairDates()
	if err := r.entryPairs(ctx, pairs); err != nil {
		return nil, err
	}
	if err := r.accountPairs(ctx, pairs); err != nil {
		return nil, err
	}
	return pairs.list(), nil
}

// entryPairs: each entry currency against its account's currency and the
// family's, from its first entry.
func (r *Run) entryPairs(ctx context.Context, pairs *pairDates) error {
	rows, err := r.db().Query(ctx, `SELECT MIN("entries"."date") AS minimum_entries_date, "entries"."currency" AS entries_currency,
		  "accounts"."currency" AS accounts_currency, "families"."currency" AS families_currency
		FROM "entries" INNER JOIN "accounts" ON "accounts"."id" = "entries"."account_id" INNER JOIN "families" ON "families"."id" = "accounts"."family_id"
		WHERE NOT (entries.currency = accounts.currency)
		GROUP BY "entries"."currency", "accounts"."currency", "families"."currency"`)
	if err != nil {
		return wrap(err, "entry currency pairs")
	}
	defer rows.Close()
	for rows.Next() {
		var date pgtype.Date
		var source, accountCurrency, familyCurrency *string
		if err := rows.Scan(&date, &source, &accountCurrency, &familyCurrency); err != nil {
			return err
		}
		first := balance.DateIn(date.Time, time.UTC)
		for _, target := range uniqueStrings(deref(accountCurrency), balance.PrimaryCurrencyCode(familyCurrency)) {
			if target == deref(source) {
				continue
			}
			pairs.add(deref(source), target, first)
		}
	}
	return rows.Err()
}

// accountPairs: each account's currency against its family's, from its
// first entry or 31 days ago, whichever is earlier.
func (r *Run) accountPairs(ctx context.Context, pairs *pairDates) error {
	rows, err := r.db().Query(ctx, `SELECT accounts.id, accounts.currency AS source, families.currency AS family_currency, entry_mins.first_entry_date
		FROM "accounts" INNER JOIN "families" ON "families"."id" = "accounts"."family_id"
		LEFT JOIN (SELECT account_id, MIN(date) AS first_entry_date FROM entries GROUP BY account_id) AS entry_mins ON entry_mins.account_id = accounts.id
		WHERE (families.currency IS DISTINCT FROM accounts.currency)
		ORDER BY "accounts"."id" ASC`)
	if err != nil {
		return wrap(err, "account currency pairs")
	}
	defer rows.Close()
	defaultStart := r.defaultStartDate()
	for rows.Next() {
		var id string
		var source, familyCurrency *string
		var firstEntry pgtype.Date
		if err := rows.Scan(&id, &source, &familyCurrency, &firstEntry); err != nil {
			return err
		}
		target := balance.PrimaryCurrencyCode(familyCurrency)
		if source != nil && target == *source {
			continue
		}
		chosen := defaultStart
		if firstEntry.Valid {
			chosen = min(balance.DateIn(firstEntry.Time, time.UTC), defaultStart)
		}
		pairs.add(deref(source), target, chosen)
	}
	return rows.Err()
}

// ImportAccountRates is Account::MarketDataImporter#import_exchange_rates,
// the first step of an account sync: the pairs the account converts
// through, each from the earliest date it needs, through today.
func (r *Run) ImportAccountRates(ctx context.Context, accountID string) error {
	pairs, err := r.AccountPairDates(ctx, accountID)
	if err != nil {
		return err
	}
	today := r.today()
	for _, pair := range pairs {
		if err := r.ImportProviderRates(ctx, pair.from, pair.to, pair.start, today, false); err != nil {
			return err
		}
	}
	return nil
}

// NeedsExchangeRates is Account::MarketDataImporter#needs_exchange_rates?.
func NeedsExchangeRates(ctx context.Context, db DB, accountID string) (bool, error) {
	account, err := loadAccountCurrencies(ctx, db, accountID)
	if err != nil {
		return false, err
	}
	if account.foreign() {
		return true, nil
	}
	return account.hasForeignEntries(ctx, db)
}

// AccountPairDates is #exchange_rate_pair_dates, empty when the account
// needs no rates.
func (r *Run) AccountPairDates(ctx context.Context, accountID string) ([]pairStart, error) {
	needs, err := NeedsExchangeRates(ctx, r.db(), accountID)
	if err != nil || !needs {
		return nil, err
	}
	account, err := loadAccountCurrencies(ctx, r.db(), accountID)
	if err != nil {
		return nil, err
	}
	pairs := newPairDates()
	familyCurrency := balance.PrimaryCurrencyCode(account.familyCurrency)
	rows, err := r.db().Query(ctx, `SELECT MIN("entries"."date") AS minimum_date, "entries"."currency" AS entries_currency FROM "entries"
		WHERE "entries"."account_id" = $1 AND "entries"."currency" != $2 GROUP BY "entries"."currency"`, accountID, deref(account.currency))
	if err != nil {
		return nil, wrap(err, "entry currencies of account %s", accountID)
	}
	for rows.Next() {
		var date pgtype.Date
		var source string
		if err := rows.Scan(&date, &source); err != nil {
			rows.Close()
			return nil, err
		}
		for _, target := range uniqueStrings(deref(account.currency), familyCurrency) {
			if target != source {
				pairs.add(source, target, balance.DateIn(date.Time, time.UTC))
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if account.foreign() {
		start, err := r.accountStartDate(ctx, accountID)
		if err != nil {
			return nil, err
		}
		pairs.add(deref(account.currency), familyCurrency, start)
	}
	return pairs.list(), nil
}

// accountStartDate is Account#start_date: the day before the first entry
// (or before today without one).
func (r *Run) accountStartDate(ctx context.Context, accountID string) (balance.Date, error) {
	var first pgtype.Date
	if err := r.db().QueryRow(ctx, `SELECT MIN("entries"."date") FROM "entries" WHERE "entries"."account_id" = $1`, accountID).Scan(&first); err != nil {
		return 0, wrap(err, "first entry of account %s", accountID)
	}
	if !first.Valid {
		return r.today() - 1, nil
	}
	return balance.DateIn(first.Time, time.UTC) - 1, nil
}

type accountCurrencies struct {
	id             string
	currency       *string
	hasFamily      bool
	familyCurrency *string
}

func loadAccountCurrencies(ctx context.Context, db DB, accountID string) (accountCurrencies, error) {
	account := accountCurrencies{id: accountID}
	var familyID *string
	err := db.QueryRow(ctx, `SELECT a.currency, f.id::text, f.currency FROM accounts a LEFT JOIN families f ON f.id = a.family_id WHERE a.id = $1`,
		accountID).Scan(&account.currency, &familyID, &account.familyCurrency)
	if err != nil {
		return account, wrap(err, "currencies of account %s", accountID)
	}
	account.hasFamily = familyID != nil
	return account, nil
}

// foreign is #foreign_account?: a currency other than the family's.
func (a accountCurrencies) foreign() bool {
	return a.hasFamily && deref(a.currency) != balance.PrimaryCurrencyCode(a.familyCurrency)
}

// hasForeignEntries is #has_multi_currency_entries?.
func (a accountCurrencies) hasForeignEntries(ctx context.Context, db DB) (bool, error) {
	var exists bool
	err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "entries" WHERE "entries"."account_id" = $1 AND "entries"."currency" != $2)`,
		a.id, a.currency).Scan(&exists)
	return exists, wrap(err, "entry currencies of account %s", a.id)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func uniqueStrings(values ...string) []string {
	var out []string
	for _, value := range values {
		duplicate := false
		for _, seen := range out {
			duplicate = duplicate || seen == value
		}
		if !duplicate {
			out = append(out, value)
		}
	}
	return out
}
