package exchangerates

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/balance"
)

// importLockTTL is the Rails.cache lock's expires_in.
const importLockTTL = 5 * time.Minute

// ImportProviderRates is ExchangeRate.import_provider_rates: the
// importer, unless another worker holds the pair's lock for the same start
// date (exchange_rate_import:FROM:TO:START in Rails.cache, an owner token
// released only by its owner).
func (r *Run) ImportProviderRates(ctx context.Context, from, to string, start, end balance.Date, clearCache bool) error {
	key := fmt.Sprintf("exchange_rate_import:%s:%s:%s", from, to, start)
	token := newUUID()
	acquired := false
	if r.Cache != nil {
		var err error
		acquired, err = r.Cache.WriteCacheIfAbsent(ctx, key, token, importLockTTL)
		if err != nil {
			slog.Error("Rails.cache write failed", "key", key, "err", err)
		}
	}
	if !acquired {
		slog.Info("Skipping exchange rate import: already in progress", "from", from, "to", to, "start", start)
		return nil
	}
	defer r.releaseImportLock(context.WithoutCancel(ctx), key, token)
	return r.newImporter(from, to, start, end, clearCache).importProviderRates(ctx)
}

func (r *Run) releaseImportLock(ctx context.Context, key, token string) {
	held, ok, err := r.Cache.ReadCacheString(ctx, key)
	if err != nil {
		slog.Error("Rails.cache read failed", "key", key, "err", err)
		return
	}
	if !ok || held != token {
		return
	}
	if err := r.Cache.DeleteCache(ctx, key); err != nil {
		slog.Error("Rails.cache delete failed", "key", key, "err", err)
	}
}

// newUUID is SecureRandom.uuid (version 4).
func newUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// FetchRate is ExchangeRate.find_or_fetch_rate past the stored lookups (no
// usable rate on the day or the five days before), as a job runs it: the
// provider's rate, stored under the date it answers for (an earlier trading
// day, say), the balance refresh queued for it, and the rate Money
// multiplies by (the provider's Float, as BigDecimal arithmetic takes it).
// Nil when the provider has no usable rate.
func (r *Run) FetchRate(ctx context.Context, from, to string, date balance.Date) (*decimal.Decimal, error) {
	rate, providerErr := r.fetchExchangeRate(ctx, r.provider(), from, to, date)
	if providerErr != nil {
		slog.Warn("exchange rate provider failed", "from", from, "to", to, "date", date, "err", providerErr.Message)
		return nil, nil
	}
	stored, created, err := r.findOrCreateRate(ctx, rate)
	if err != nil {
		return nil, err
	}
	if !created && !stored.existing {
		if stored.rate.IsPositive() {
			return &stored.rate, nil
		}
		return floatRate(rate.Rate)
	}
	r.enqueueBalanceRefresh(ctx, []StoredRate{{From: stored.from, To: stored.to, Date: stored.date, StoredAt: stored.createdAt}}, "ExchangeRate.find_or_fetch_rate")
	return floatRate(rate.Rate)
}

func floatRate(f float64) (*decimal.Decimal, error) {
	value, err := balance.FloatToD(f)
	if err != nil {
		return nil, err
	}
	return &value, nil
}

type storedRate struct {
	from, to  string
	date      balance.Date
	rate      decimal.Decimal
	createdAt time.Time
	// existing is a row find_by found; a row another process inserted
	// between the lookup and the insert (the race rescue) has it false
	// and created false.
	existing bool
}

// findOrCreateRate is ExchangeRate.find_or_create_by!(from, to, date) {
// rate }. created is false both for a row that was there and for one a
// concurrent insert won (stored.existing tells them apart).
func (r *Run) findOrCreateRate(ctx context.Context, rate Rate) (storedRate, bool, error) {
	stored, err := r.findRate(ctx, rate.From, rate.To, rate.Date)
	if err == nil {
		stored.existing = true
		return stored, false, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return stored, false, err
	}
	value, err := balance.FloatToD(rate.Rate)
	if err != nil {
		return stored, false, err
	}
	now := r.now()
	var createdAt pgtype.Timestamp
	err = r.db().QueryRow(ctx, `INSERT INTO "exchange_rates" ("created_at", "date", "from_currency", "rate", "to_currency", "updated_at")
		VALUES ($1, $2::date, $3, $4::numeric, $5, $1) ON CONFLICT ("from_currency","to_currency","date") DO NOTHING RETURNING "created_at"`,
		ts(now), rate.Date.String(), rate.From, columnText(value), rate.To).Scan(&createdAt)
	if errors.Is(err, pgx.ErrNoRows) {
		stored, err = r.findRate(ctx, rate.From, rate.To, rate.Date)
		return stored, false, err
	}
	if err != nil {
		return stored, false, wrap(err, "store exchange rate %s/%s on %s", rate.From, rate.To, rate.Date)
	}
	return storedRate{from: rate.From, to: rate.To, date: rate.Date, rate: value, createdAt: createdAt.Time.UTC()}, true, nil
}

func (r *Run) findRate(ctx context.Context, from, to string, date balance.Date) (storedRate, error) {
	stored := storedRate{from: from, to: to, date: date}
	var rate pgtype.Numeric
	var createdAt pgtype.Timestamp
	err := r.db().QueryRow(ctx, `SELECT "exchange_rates"."rate", "exchange_rates"."created_at" FROM "exchange_rates"
		WHERE "exchange_rates"."from_currency" = $1 AND "exchange_rates"."to_currency" = $2 AND "exchange_rates"."date" = $3::date LIMIT 1`,
		from, to, date.String()).Scan(&rate, &createdAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return stored, err
		}
		return stored, wrap(err, "exchange rate %s/%s on %s", from, to, date)
	}
	value, ok, err := balance.FromNumeric(rate)
	if err != nil || !ok {
		return stored, fmt.Errorf("exchange rate %s/%s on %s: unreadable rate", from, to, date)
	}
	stored.rate, stored.createdAt = value, createdAt.Time.UTC()
	return stored, nil
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
