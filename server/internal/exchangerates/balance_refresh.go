package exchangerates

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
)

// StoredRate is one of the rates a write newly stored, as
// ExchangeRate::BalanceRefresh takes them: { from:, to:, date:, stored_at: }.
// StoredAt is the row's created_at; Zone is the zone Rails would hold it in
// (Time.zone when it was read), which its job argument carries.
type StoredRate struct {
	From     string
	To       string
	Date     balance.Date
	StoredAt time.Time
	Zone     *time.Location
}

// enqueueBalanceRefresh is ExchangeRate::BalanceRefresh.enqueue: the job is
// queued once every open transaction has committed; a queue that cannot
// take it is written to the debug log, never raised.
func (r *Run) enqueueBalanceRefresh(ctx context.Context, rates []StoredRate, source string) {
	zoned := make([]StoredRate, len(rates))
	for i, rate := range rates {
		rate.Zone = r.location()
		zoned[i] = rate
	}
	timezone := r.zoneName()
	err := r.Conn.AfterCommit(ctx, func(ctx context.Context) error {
		if err := r.Refresher.EnqueueExchangeRateBalanceRefreshJob(ctx, zoned, timezone); err != nil {
			r.reportRefreshNotQueued(ctx, zoned, source, err)
		}
		return nil
	})
	if err != nil {
		slog.Error("queue the balance refresh", "err", err)
	}
}

func (r *Run) reportRefreshNotQueued(ctx context.Context, rates []StoredRate, source string, err error) {
	listed := make([]map[string]string, len(rates))
	for i, rate := range rates {
		listed[i] = map[string]string{"from": rate.From, "to": rate.To, "date": rate.Date.String()}
	}
	r.captureDebugLog(ctx, debugLog{
		level:    "error",
		message:  fmt.Sprintf("Could not queue the balance refresh for newly stored exchange rates: %s - %s", reflect.TypeOf(err), err),
		source:   source,
		metadata: map[string]any{"rates": listed},
	})
}

// AccountRefresh is an account whose balances converted without a rate
// that is now stored, and the earliest date it converted one.
type AccountRefresh struct {
	AccountID string
	Date      balance.Date
}

// BalanceRefreshTargets is ExchangeRate::BalanceRefresh#schedule up to the
// syncs: the visible accounts to refresh, by id, each from its earliest
// affected date. today is Date.current in the job's zone.
func BalanceRefreshTargets(ctx context.Context, db DB, rates []StoredRate, today balance.Date) ([]AccountRefresh, error) {
	earliest, err := earliestDates(ctx, db, rates, today)
	if err != nil || len(earliest) == 0 {
		return nil, err
	}
	ids := make([]string, 0, len(earliest))
	for id := range earliest {
		ids = append(ids, id)
	}
	rows, err := db.Query(ctx, `SELECT "accounts"."id" FROM "accounts"
		WHERE "accounts"."status" IN ('draft', 'active') AND "accounts"."id" = ANY($1::uuid[]) ORDER BY "accounts"."id" ASC`, ids)
	if err != nil {
		return nil, wrap(err, "accounts to refresh")
	}
	defer rows.Close()
	var targets []AccountRefresh
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		targets = append(targets, AccountRefresh{AccountID: id, Date: earliest[id]})
	}
	return targets, rows.Err()
}

type ratePair struct{ from, to string }

// earliestDates is #earliest_dates: { account_id => earliest affected
// date } across every pair the rates belong to.
func earliestDates(ctx context.Context, db DB, rates []StoredRate, today balance.Date) (map[string]balance.Date, error) {
	var pairs []ratePair
	byPair := map[ratePair][]StoredRate{}
	for _, rate := range rates {
		key := ratePair{rate.From, rate.To}
		if _, seen := byPair[key]; !seen {
			pairs = append(pairs, key)
		}
		byPair[key] = append(byPair[key], rate)
	}
	earliest := map[string]balance.Date{}
	for _, pair := range pairs {
		affected, err := affectedAccounts(ctx, db, pair, byPair[pair], today)
		if err != nil {
			return nil, err
		}
		for id, date := range affected {
			if current, ok := earliest[id]; !ok || date < current {
				earliest[id] = date
			}
		}
	}
	return earliest, nil
}

// affectedAccounts is #affected_accounts: accounts in `to` with an entry
// in `from` already applied (through tomorrow) at a date whose lookback
// holds one of the new rates and no usable rate stored before them.
func affectedAccounts(ctx context.Context, db DB, pair ratePair, rates []StoredRate, today balance.Date) (map[string]balance.Date, error) {
	storedAt := rates[0].StoredAt
	var dates []string
	seen := map[balance.Date]bool{}
	first, last := rates[0].Date, rates[0].Date
	for _, rate := range rates {
		if rate.StoredAt.Before(storedAt) {
			storedAt = rate.StoredAt
		}
		if !seen[rate.Date] {
			seen[rate.Date] = true
			dates = append(dates, rate.Date.String())
		}
		first, last = min(first, rate.Date), max(last, rate.Date)
	}
	rows, err := db.Query(ctx, `
		SELECT converted.account_id, MIN(converted.date)
		FROM (
		  SELECT entries.account_id, entries.date FROM entries
		  WHERE entries.currency = $1 AND (entries.amount <> 0 OR entries.entryable_type = 'Valuation')
		    AND entries.date BETWEEN $3::date AND LEAST($4::date, CAST($5::date AS date))
		) converted
		JOIN accounts ON accounts.id = converted.account_id AND accounts.currency = $2
		WHERE EXISTS (SELECT 1 FROM exchange_rates r
		              WHERE r.from_currency = $1 AND r.to_currency = $2 AND r.rate > 0
		                AND r.date BETWEEN converted.date - $6::integer AND converted.date
		                AND r.date = ANY($7::date[]))
		  AND NOT EXISTS (SELECT 1 FROM exchange_rates r
		                  WHERE r.from_currency = $1 AND r.to_currency = $2 AND r.rate > 0
		                    AND r.date BETWEEN converted.date - $6::integer AND converted.date
		                    AND NOT (r.date = ANY($7::date[])) AND r.created_at < $8)
		GROUP BY converted.account_id`,
		pair.from, pair.to, first.String(), (last + nearestRateLookbackDays).String(), (today + 1).String(),
		nearestRateLookbackDays, dates, pgtype.Timestamp{Time: storedAt.UTC(), Valid: true})
	if err != nil {
		return nil, wrap(err, "accounts converted from %s to %s", pair.from, pair.to)
	}
	defer rows.Close()
	affected := map[string]balance.Date{}
	for rows.Next() {
		var id string
		var date pgtype.Date
		if err := rows.Scan(&id, &date); err != nil {
			return nil, err
		}
		affected[id] = balance.DateIn(date.Time, time.UTC)
	}
	return affected, rows.Err()
}

// ExchangeRate::Provided::NEAREST_RATE_LOOKBACK_DAYS.
const nearestRateLookbackDays = 5
