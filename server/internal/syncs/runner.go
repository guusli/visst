// Package syncs runs Sync records as Rails' SyncJob does: Sync#perform with
// its states, the execution lock Rails takes (so a Rails and a Go run of the
// same syncable never overlap), window handling, parent and child syncs,
// finalization, cancellation and the post-sync steps of Family::Syncer and
// Account::Syncer. Balances come from internal/balance.
//
// A sync whose tree needs something not ported (see HandOffReason) is not
// run here: the caller enqueues Rails' SyncJob for it instead.
package syncs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/railsjobs"
)

// Enqueuer is SyncJob.perform_later for a sync a run created (a child, a
// full resync): the Go queue or Rails' Sidekiq, whichever runs it.
type Enqueuer interface {
	EnqueueSyncJob(ctx context.Context, syncID, timezone string) error
}

// RailsJobs enqueues the jobs Rails' worker runs (CategorizeTransactionsJob,
// AutoMatchTransfersJob) and reads and writes Sidekiq's Redis as Rails does.
type RailsJobs interface {
	Enqueue(ctx context.Context, job railsjobs.Job) (railsjobs.Enqueued, error)
	SetIfAbsent(ctx context.Context, key, value string, ttl time.Duration) (bool, error)
}

// Zone is a family's time zone as Rails resolves it.
type Zone struct {
	// Location is Time.zone inside Time.use_zone(family.resolved_time_zone).
	Location *time.Location
	// Name is Time.zone.name, which jobs enqueued in the zone carry.
	Name string
	// Known is false for a zone ActiveSupport does not know, which Rails
	// logs (a DebugLogEntry) and replaces by Time.zone.
	Known bool
}

// ZoneResolver resolves families.timezone.
type ZoneResolver func(timezone *string) Zone

type Config struct {
	Enqueuer  Enqueuer
	RailsJobs RailsJobs
	Zones     ZoneResolver
	// ItemImporter imports Enable Banking items. Nil until the importer is
	// wired: syncs of Enable Banking items, and family syncs that have
	// any, are then handed to Rails.
	ItemImporter ItemImporter
	// ExchangeRates fetches and stores exchange rates for account syncs and
	// the market data jobs. Nil until wired: an account sync that needs
	// rates is then handed to Rails.
	ExchangeRates *exchangerates.Service
	// ExchangeRateTolerance is Family::AutoTransferMatchable.exchange_rate_tolerance
	// (TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE); ExchangeRateToleranceFromEnv reads it.
	ExchangeRateTolerance float64
	// BrandFetch reads the Brandfetch settings for the logo backfill; nil
	// leaves logos alone.
	BrandFetch BrandFetch
	Clock      func() time.Time
}

type Runner struct {
	config Config
}

func NewRunner(config Config) *Runner {
	if config.Clock == nil {
		config.Clock = time.Now
	}
	return &Runner{config: config}
}

// ErrConcurrentSync is Sync::ConcurrentSyncError: another process holds the
// syncable's execution lock. SyncJob retries on it every 30 s, without limit.
var ErrConcurrentSync = errors.New("another sync of the syncable is running")

// HandOff says the sync must run in Rails; Reason says why.
type HandOff struct{ Reason string }

func (h *HandOff) Error() string { return "hand off to Rails: " + h.Reason }

// SyncJob is one execution of a SyncJob.
type SyncJob struct {
	SyncID string
	// Executions is Active Job's executions during this run: 1 on the first.
	Executions int
	// Timezone is the job's timezone (Time.zone.name when it was enqueued),
	// the zone the run starts in.
	Timezone string
}

// PerformSyncJob is SyncJob#perform on conn, which it must have to itself
// (the execution lock is held on it). It returns ErrSyncNotFound for a sync
// that is gone (discarded), *HandOff for a sync Rails must run (checked
// before anything is written), ErrConcurrentSync to retry later, and any
// other error as the job's failure. The sync's own failures are recorded on
// it, as Rails records them, and return nil.
func (r *Runner) PerformSyncJob(ctx context.Context, conn *pgx.Conn, job SyncJob) error {
	l := r.newLifecycle(conn)
	if job.Timezone != "" {
		l.zone = r.config.Zones(&job.Timezone)
	}
	sync, err := loadRecord(ctx, l.s.db(), job.SyncID)
	if err != nil {
		return err
	}
	reason, err := l.handOffReason(ctx, sync)
	if err != nil {
		return err
	}
	if reason != "" {
		return &HandOff{Reason: reason}
	}
	if sync.pending() {
		if _, err := conn.Exec(ctx, `UPDATE syncs SET last_attempted_at = $2 WHERE id = $1`, sync.ID, ts(l.s.now())); err != nil {
			return fmt.Errorf("heartbeat of sync %s: %w", sync.ID, err)
		}
	}
	err = l.perform(ctx, sync)
	if errors.Is(err, ErrConcurrentSync) {
		if reportErr := l.reportLongWait(ctx, sync, job.Executions); reportErr != nil {
			slog.Error("report long sync wait", "sync", sync.ID, "err", reportErr)
		}
	}
	return err
}

// HandOffReason says whether Rails must run the sync, and why; "" when Go
// runs it.
func (r *Runner) HandOffReason(ctx context.Context, db DB, syncID string) (string, error) {
	l := r.newLifecycle(db)
	sync, err := loadRecord(ctx, db, syncID)
	if err != nil {
		return "", err
	}
	return l.handOffReason(ctx, sync)
}

func (r *Runner) newLifecycle(conn DB) *lifecycle {
	return &lifecycle{
		config:   r.config,
		s:        newSession(conn, r.config.Clock),
		families: map[string]familyRow{},
		zone:     Zone{Location: time.UTC, Name: "UTC", Known: true},
	}
}

// lifecycle is one job's run: its connection, the families it has read and
// the zone it runs in.
type lifecycle struct {
	config   Config
	s        *session
	families map[string]familyRow
	zone     Zone
	// lockLost is set when the connection must not go back to the pool.
	lockLost bool
}

// EntryScheduledSyncJob is one execution of an EntryScheduledSyncJob.
type EntryScheduledSyncJob struct {
	EntryID   string
	AccountID *string
	Timezone  string
}

// PerformEntryScheduledSyncJob is EntryScheduledSyncJob#perform: the
// entry's account syncs (sync_later), or, when the entry is gone, the
// account it was scheduled for.
func (r *Runner) PerformEntryScheduledSyncJob(ctx context.Context, conn DB, job EntryScheduledSyncJob) error {
	l := r.newLifecycle(conn)
	if job.Timezone != "" {
		l.zone = r.config.Zones(&job.Timezone)
	}
	var accountID string
	err := conn.QueryRow(ctx, `SELECT account_id FROM entries WHERE id = $1 LIMIT 1`, job.EntryID).Scan(&accountID)
	if isNoRows(err) {
		if job.AccountID == nil {
			return nil
		}
		err = conn.QueryRow(ctx, `SELECT id FROM accounts WHERE id = $1 LIMIT 1`, *job.AccountID).Scan(&accountID)
		if isNoRows(err) {
			return nil
		}
	}
	if err != nil {
		return fmt.Errorf("account to sync for entry %s: %w", job.EntryID, err)
	}
	_, err = l.syncLater(ctx, target{Type: TypeAccount, ID: accountID}, syncRequest{})
	return err
}
