package exchangerates

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
)

const (
	// ExchangeRate::Importer::PROVISIONAL_LOOKBACK_DAYS.
	provisionalLookbackDays = 5
	upsertBatchSize         = 200
)

// importer is ExchangeRate::Importer: the pair's rates from the provider
// for the range, gaps carried forward from the last rate (LOCF), stored
// with their inverses.
type importer struct {
	run        *Run
	provider   *Frankfurter
	from, to   string
	start, end balance.Date
	clearCache bool

	pair          *pairRow
	dbRates       map[balance.Date]Value
	dbRateDates   []balance.Date
	providerRates map[balance.Date]Rate
	inserted      []StoredRate
}

type rateRow struct {
	from, to string
	date     balance.Date
	rate     Value
}

func (r *Run) newImporter(from, to string, start, end balance.Date, clearCache bool) *importer {
	return &importer{
		run: r, provider: r.provider(), from: from, to: to, start: start,
		end: min(end, r.today()), clearCache: clearCache,
	}
}

// importProviderRates is #import_provider_rates. The balance refresh for
// rates it inserted is queued on every way out.
func (im *importer) importProviderRates(ctx context.Context) (err error) {
	defer func() { im.refreshBalances(ctx) }()
	if !im.clearCache {
		exist, err := im.allRatesExist(ctx)
		if err != nil {
			return err
		}
		if exist {
			return im.backfillInverseRatesIfNeeded(ctx)
		}
	}
	providerRates, err := im.loadProviderRates(ctx)
	if err != nil || len(providerRates) == 0 {
		return err
	}
	return im.storeGapfilledRates(ctx)
}

func (im *importer) storeGapfilledRates(ctx context.Context) error {
	prev, havePrev, err := im.startRateValue(ctx)
	if err != nil {
		return err
	}
	earliest, haveEarliest := im.earliestValidProviderDate()
	loopStart, err := im.fillStartDate(ctx)
	if err != nil {
		return err
	}
	if !havePrev && haveEarliest {
		prev, havePrev = FloatValue(im.providerRates[earliest].Rate), true
		loopStart = earliest
	}
	if !havePrev {
		slog.Error("Could not find a start rate", "from", im.from, "to", im.to, "start", im.start, "end", im.end)
		return nil
	}
	dbRates, err := im.loadDBRates(ctx)
	if err != nil {
		return err
	}
	var rows []rateRow
	for date := loopStart; date <= im.end; date++ {
		replace := im.clearCache && haveEarliest && date >= earliest
		chosen := prev
		if provided, ok := im.providerRates[date]; ok && provided.Rate > 0 {
			chosen = FloatValue(provided.Rate)
		} else if stored, ok := dbRates[date]; ok && !replace && stored.Positive() {
			chosen = stored
		}
		prev = chosen
		rows = append(rows, rateRow{from: im.from, to: im.to, date: date, rate: chosen})
	}
	if err := im.upsertRows(ctx, rows); err != nil {
		return err
	}
	if err := im.upsertRows(ctx, inverseRows(rows, nil)); err != nil {
		return err
	}
	if err := im.backfillInverseRatesIfNeeded(ctx); err != nil {
		return err
	}
	if haveEarliest {
		return im.run.recordFirstProviderRateOn(ctx, im.from, im.to, earliest)
	}
	return nil
}

// inverseRows are the reverse direction's rows (EUR→USD from USD→EUR),
// leaving out dates in skip and rates whose inverse rounds to zero.
func inverseRows(rows []rateRow, skip map[balance.Date]bool) []rateRow {
	var inverses []rateRow
	for _, row := range rows {
		if skip[row.date] || !row.rate.Positive() {
			continue
		}
		inverse, ok, err := inverseRate(row.rate)
		if err != nil || !ok {
			continue
		}
		inverses = append(inverses, rateRow{from: row.to, to: row.from, date: row.date, rate: DecimalValue(inverse)})
	}
	return inverses
}

func (im *importer) earliestValidProviderDate() (balance.Date, bool) {
	var earliest balance.Date
	found := false
	for date, rate := range im.providerRates {
		if rate.Rate > 0 && (!found || date < earliest) {
			earliest, found = date, true
		}
	}
	return earliest, found
}

// startRateValue is #start_rate_value: the rate to carry into the first
// day of the fill.
func (im *importer) startRateValue(ctx context.Context) (Value, bool, error) {
	fillStart, err := im.fillStartDate(ctx)
	if err != nil {
		return Value{}, false, err
	}
	if fillStart == im.start {
		if rate, ok := im.latestValidProviderRate(im.start, true); ok {
			return FloatValue(rate), true, nil
		}
		dbRates, err := im.loadDBRates(ctx)
		if err != nil {
			return Value{}, false, err
		}
		if stored, ok := dbRates[im.start]; ok && stored.Positive() {
			return stored, true, nil
		}
		return Value{}, false, nil
	}
	if rate, ok := im.latestValidProviderRate(fillStart, false); ok {
		return FloatValue(rate), true, nil
	}
	var stored pgtype.Numeric
	err = im.run.db().QueryRow(ctx, `SELECT "exchange_rates"."rate" FROM "exchange_rates"
		WHERE "exchange_rates"."from_currency" = $1 AND "exchange_rates"."to_currency" = $2 AND (date < $3::date) AND (rate > 0)
		ORDER BY "exchange_rates"."date" DESC LIMIT 1`, im.from, im.to, fillStart.String()).Scan(&stored)
	if isNoRows(err) {
		return Value{}, false, nil
	}
	if err != nil {
		return Value{}, false, wrap(err, "start rate of %s/%s", im.from, im.to)
	}
	value, err := numericValue(stored)
	return value, err == nil, err
}

// latestValidProviderRate is the newest positive provider rate on or
// before (inclusive) or before the cutoff.
func (im *importer) latestValidProviderRate(cutoff balance.Date, inclusive bool) (float64, bool) {
	var best Rate
	found := false
	for date, rate := range im.providerRates {
		if date > cutoff || (!inclusive && date == cutoff) || !(rate.Rate > 0) {
			continue
		}
		if !found || date > best.Date {
			best, found = rate, true
		}
	}
	return best.Rate, found
}

func (im *importer) exchangeRatePair(ctx context.Context) (*pairRow, error) {
	if im.pair == nil {
		pair, err := im.run.forPair(ctx, im.from, im.to)
		if err != nil {
			return nil, err
		}
		im.pair = &pair
	}
	return im.pair, nil
}

// clampedStartDate is the start, moved up to the first date the provider
// is known to have.
func (im *importer) clampedStartDate(ctx context.Context) (balance.Date, error) {
	pair, err := im.exchangeRatePair(ctx)
	if err != nil {
		return 0, err
	}
	if pair.firstProviderRateOn != nil && *pair.firstProviderRateOn > im.start {
		return *pair.firstProviderRateOn, nil
	}
	return im.start, nil
}

func (im *importer) fillStartDate(ctx context.Context) (balance.Date, error) {
	effective, err := im.effectiveStartDate(ctx)
	if err != nil {
		return 0, err
	}
	return max(effective-provisionalLookbackDays, effective), nil
}

func (im *importer) providerFetchStartDate(ctx context.Context) (balance.Date, error) {
	effective, err := im.effectiveStartDate(ctx)
	return effective - provisionalLookbackDays, err
}

// effectiveStartDate is the first day from the clamped start without a
// stored rate (the end when there is none), or the start for a cache clear.
func (im *importer) effectiveStartDate(ctx context.Context) (balance.Date, error) {
	if im.clearCache {
		return im.start, nil
	}
	clamped, err := im.clampedStartDate(ctx)
	if err != nil {
		return 0, err
	}
	dbRates, err := im.loadDBRates(ctx)
	if err != nil {
		return 0, err
	}
	for date := clamped; date <= im.end; date++ {
		if _, ok := dbRates[date]; !ok {
			return date, nil
		}
	}
	return im.end, nil
}

func (im *importer) loadProviderRates(ctx context.Context) (map[balance.Date]Rate, error) {
	if im.providerRates != nil {
		return im.providerRates, nil
	}
	fetchStart, err := im.providerFetchStartDate(ctx)
	if err != nil {
		return nil, err
	}
	rates, providerErr := im.run.fetchExchangeRates(ctx, im.provider, im.from, im.to, fetchStart, im.end)
	im.providerRates = map[balance.Date]Rate{}
	if providerErr != nil {
		slog.Warn("could not fetch exchange rates", "from", im.from, "to", im.to, "err", providerErr.Message)
		return im.providerRates, nil
	}
	for _, rate := range rates {
		im.providerRates[rate.Date] = rate
	}
	return im.providerRates, nil
}

// loadDBRates is #db_rates: the stored rates from start to end, read once.
func (im *importer) loadDBRates(ctx context.Context) (map[balance.Date]Value, error) {
	if im.dbRates != nil {
		return im.dbRates, nil
	}
	rows, err := im.run.db().Query(ctx, `SELECT "exchange_rates"."date", "exchange_rates"."rate" FROM "exchange_rates"
		WHERE "exchange_rates"."from_currency" = $1 AND "exchange_rates"."to_currency" = $2 AND "exchange_rates"."date" BETWEEN $3::date AND $4::date
		ORDER BY "exchange_rates"."date" ASC`, im.from, im.to, im.start.String(), im.end.String())
	if err != nil {
		return nil, wrap(err, "stored rates of %s/%s", im.from, im.to)
	}
	defer rows.Close()
	im.dbRates = map[balance.Date]Value{}
	for rows.Next() {
		var date pgtype.Date
		var rate pgtype.Numeric
		if err := rows.Scan(&date, &rate); err != nil {
			return nil, err
		}
		value, err := numericValue(rate)
		if err != nil {
			return nil, err
		}
		day := balance.DateIn(date.Time, time.UTC)
		if _, seen := im.dbRates[day]; !seen {
			im.dbRateDates = append(im.dbRateDates, day)
		}
		im.dbRates[day] = value
	}
	return im.dbRates, rows.Err()
}

// backfillInverseRatesIfNeeded stores the inverse of every stored rate
// whose inverse is missing, unless every day of the range has one.
func (im *importer) backfillInverseRatesIfNeeded(ctx context.Context) error {
	clamped, err := im.clampedStartDate(ctx)
	if err != nil {
		return err
	}
	rows, err := im.run.db().Query(ctx, `SELECT "exchange_rates"."date" FROM "exchange_rates"
		WHERE "exchange_rates"."from_currency" = $1 AND "exchange_rates"."to_currency" = $2 AND "exchange_rates"."date" BETWEEN $3::date AND $4::date`,
		im.to, im.from, clamped.String(), im.end.String())
	if err != nil {
		return wrap(err, "inverse rates of %s/%s", im.from, im.to)
	}
	existing := map[balance.Date]bool{}
	for rows.Next() {
		var date pgtype.Date
		if err := rows.Scan(&date); err != nil {
			rows.Close()
			return err
		}
		existing[balance.DateIn(date.Time, time.UTC)] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(existing) >= expectedCount(clamped, im.end) {
		return nil
	}
	dbRates, err := im.loadDBRates(ctx)
	if err != nil {
		return err
	}
	stored := make([]rateRow, 0, len(im.dbRateDates))
	for _, date := range im.dbRateDates {
		stored = append(stored, rateRow{from: im.from, to: im.to, date: date, rate: dbRates[date]})
	}
	return im.upsertRows(ctx, inverseRows(stored, existing))
}

func expectedCount(from, to balance.Date) int {
	if to < from {
		return 0
	}
	return int(to - from + 1)
}

func (im *importer) allRatesExist(ctx context.Context) (bool, error) {
	clamped, err := im.clampedStartDate(ctx)
	if err != nil {
		return false, err
	}
	var count int
	err = im.run.db().QueryRow(ctx, `SELECT COUNT(*) FROM "exchange_rates"
		WHERE "exchange_rates"."from_currency" = $1 AND "exchange_rates"."to_currency" = $2 AND "exchange_rates"."date" BETWEEN $3::date AND $4::date`,
		im.from, im.to, clamped.String(), im.end.String()).Scan(&count)
	if err != nil {
		return false, wrap(err, "count rates of %s/%s", im.from, im.to)
	}
	return count == expectedCount(clamped, im.end), nil
}

// upsertRows is ExchangeRate.upsert_all in batches of 200, keeping the
// rows it inserted (xmax = 0) for the balance refresh.
func (im *importer) upsertRows(ctx context.Context, rows []rateRow) error {
	for start := 0; start < len(rows); start += upsertBatchSize {
		if err := im.upsertBatch(ctx, rows[start:min(start+upsertBatchSize, len(rows))]); err != nil {
			return err
		}
	}
	return nil
}

func (im *importer) upsertBatch(ctx context.Context, batch []rateRow) error {
	values := make([]string, len(batch))
	args := make([]any, 0, 4*len(batch))
	for i, row := range batch {
		rate, err := columnTextOf(row.rate)
		if err != nil {
			return err
		}
		n := 4 * i
		values[i] = fmt.Sprintf("($%d, $%d, $%d::date, $%d::numeric, (CURRENT_TIMESTAMP AT TIME ZONE 'UTC'), (CURRENT_TIMESTAMP AT TIME ZONE 'UTC'))", n+1, n+2, n+3, n+4)
		args = append(args, row.from, row.to, row.date.String(), rate)
	}
	result, err := im.run.db().Query(ctx, `INSERT INTO "exchange_rates" ("from_currency","to_currency","date","rate","created_at","updated_at")
		VALUES `+strings.Join(values, ", ")+`
		ON CONFLICT ("from_currency","to_currency","date") DO UPDATE SET
		  updated_at=(CASE WHEN ("exchange_rates"."rate" IS NOT DISTINCT FROM excluded."rate") THEN "exchange_rates".updated_at ELSE (CURRENT_TIMESTAMP AT TIME ZONE 'UTC') END),
		  "rate"=excluded."rate"
		RETURNING from_currency, to_currency, date, created_at, (xmax = 0) AS inserted`, args...)
	if err != nil {
		return wrap(err, "upsert exchange rates")
	}
	defer result.Close()
	for result.Next() {
		var stored StoredRate
		var date pgtype.Date
		var createdAt pgtype.Timestamp
		var inserted bool
		if err := result.Scan(&stored.From, &stored.To, &date, &createdAt, &inserted); err != nil {
			return err
		}
		if !inserted {
			continue
		}
		stored.Date = balance.DateIn(date.Time, time.UTC)
		stored.StoredAt = createdAt.Time.UTC()
		im.inserted = append(im.inserted, stored)
	}
	return wrap(result.Err(), "upsert exchange rates")
}

// refreshBalances queues the balance refresh for the rates this import
// inserted: a rate stored where there was none is one a balance may have
// had to do without.
func (im *importer) refreshBalances(ctx context.Context) {
	if len(im.inserted) == 0 {
		return
	}
	im.run.enqueueBalanceRefresh(ctx, im.inserted, "ExchangeRate::Importer")
}

func numericValue(n pgtype.Numeric) (Value, error) {
	value, ok, err := balance.FromNumeric(n)
	if err != nil {
		return Value{}, err
	}
	if !ok {
		return Value{}, fmt.Errorf("exchange rate is NULL")
	}
	return DecimalValue(value), nil
}
