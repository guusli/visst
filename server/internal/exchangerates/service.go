// Package exchangerates is the exchange rate side of Rails' market data, as
// its jobs and syncs run it: Provider::Frankfurter (with the rate
// validation of Provider::ExchangeRateConcept), ExchangeRate::Importer and
// its pair bookkeeping (ExchangeRatePair), ExchangeRate.find_or_fetch_rate's
// provider step, ExchangeRate.import_provider_rates with its Rails.cache
// lock, MarketDataImporter, Account::MarketDataImporter and
// ExchangeRate::BalanceRefresh. Rows, debug log entries, the cache lock and
// the requests are Rails'.
package exchangerates

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/balance"
)

// DB is a connection or a transaction.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Conn is the connection a step runs on, as Active Record's in a job: its
// open transaction, if any, and ActiveRecord.after_all_transactions_commit.
type Conn interface {
	DB() DB
	AfterCommit(ctx context.Context, work func(context.Context) error) error
}

// Cache is Rails.cache (the redis_cache_store on REDIS_URL), for the import
// lock.
type Cache interface {
	WriteCacheIfAbsent(ctx context.Context, key, value string, expiresIn time.Duration) (bool, error)
	ReadCacheString(ctx context.Context, key string) (string, bool, error)
	DeleteCache(ctx context.Context, key string) error
}

// Refresher is ExchangeRateBalanceRefreshJob.perform_later(rates) in the
// given zone (Time.zone.name).
type Refresher interface {
	EnqueueExchangeRateBalanceRefreshJob(ctx context.Context, rates []StoredRate, timezone string) error
}

// Service holds what every run shares.
type Service struct {
	// BaseURL is Frankfurter's (BaseURLFromEnv).
	BaseURL string
	// LookupEnv reads FRANKFURTER_MIN_REQUEST_INTERVAL; os.LookupEnv when nil.
	LookupEnv func(string) (string, bool)
	Cache     Cache
	Refresher Refresher
	// Sleep replaces time.Sleep in the provider's retries and pacing.
	Sleep func(time.Duration)
}

// Zone is Time.zone during a run: Location for Date.current and times,
// Name for the jobs it enqueues.
type Zone struct {
	Location *time.Location
	Name     string
}

// Run is one job's or sync's use of the service.
type Run struct {
	*Service
	Conn Conn
	Zone Zone
	// Now is Time.now; time.Now when nil.
	Now func() time.Time
}

// ProviderName is ExchangeRate.provider_name.
const ProviderName = "frankfurter"

func (r *Run) now() time.Time {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	return now().UTC().Truncate(time.Microsecond)
}

// today is Date.current.
func (r *Run) today() balance.Date {
	return balance.DateIn(r.now(), r.location())
}

func (r *Run) location() *time.Location {
	if r.Zone.Location == nil {
		return time.UTC
	}
	return r.Zone.Location
}

func (r *Run) zoneName() string {
	if r.Zone.Name == "" {
		return "UTC"
	}
	return r.Zone.Name
}

func (r *Run) db() DB { return r.Conn.DB() }

// provider is ExchangeRate.provider: a new Provider::Frankfurter.
func (r *Run) provider() *Frankfurter {
	p := NewFrankfurter(r.BaseURL)
	p.LookupEnv = r.LookupEnv
	p.Sleep = r.Sleep
	return p
}

// debugLog is DebugLogEntry.capture(category: "exchange_rates", ...); a
// failure to write it is logged, not raised.
type debugLog struct {
	level, message, source string
	metadata               any
}

func (r *Run) captureDebugLog(ctx context.Context, entry debugLog) {
	metadata, err := json.Marshal(entry.metadata)
	if err == nil {
		now := r.now()
		_, err = r.db().Exec(ctx, `INSERT INTO debug_log_entries
			(category, level, message, source, metadata, family_id, account_id, user_id, account_provider_id, provider_key, created_at, updated_at)
			VALUES ('exchange_rates', $1, $2, $3, $4::jsonb, NULL, NULL, NULL, NULL, $5, $6, $6)`,
			entry.level, entry.message, entry.source, string(metadata), ProviderName, ts(now))
	}
	if err != nil {
		slog.Error("DebugLogEntry.capture failed", "err", err)
	}
}

func ts(t time.Time) pgtype.Timestamp { return pgtype.Timestamp{Time: t.UTC(), Valid: true} }

func wrap(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}
