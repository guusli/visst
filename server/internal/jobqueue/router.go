package jobqueue

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// Router decides where a sync job runs: on the Go queue, or, for a sync
// whose tree needs something Go does not run (syncs.Runner.HandOffReason),
// in Rails' Sidekiq as the same SyncJob Rails would have enqueued.
type Router struct {
	pool   *pgxpool.Pool
	runner *syncs.Runner
	rails  *railsjobs.Client
	wake   func()
}

// EnqueueSyncJob is SyncJob.perform_later(sync) in the given zone.
func (r *Router) EnqueueSyncJob(ctx context.Context, syncID, timezone string) error {
	reason, err := r.runner.HandOffReason(ctx, r.pool, syncID)
	if err != nil {
		return fmt.Errorf("route SyncJob for sync %s: %w", syncID, err)
	}
	if reason != "" {
		slog.Info("sync handed to Rails", "sync", syncID, "reason", reason)
		return r.EnqueueRailsSyncJob(ctx, syncID, timezone)
	}
	_, err = Enqueue(ctx, r.pool, NewJob{
		Class: SyncJobClass, Queue: "high_priority", Args: SyncJobArgs{SyncID: syncID}, Timezone: timezone,
	})
	if err != nil {
		return err
	}
	r.wake()
	return nil
}

// EnqueueRailsSyncJob enqueues Rails' SyncJob for the sync into Sidekiq.
func (r *Router) EnqueueRailsSyncJob(ctx context.Context, syncID, timezone string) error {
	_, err := r.rails.Enqueue(ctx, railsjobs.Job{
		Class: SyncJobClass, Queue: "high_priority", Args: []any{railsjobs.Record("Sync", syncID)}, Timezone: timezone,
	})
	if err != nil {
		return fmt.Errorf("enqueue Rails SyncJob for sync %s: %w", syncID, err)
	}
	return nil
}

// EnqueueEntryScheduledSyncJob is EntryScheduledSyncJob.set(wait_until:
// runAt).perform_later(entry_id, account_id) on the Go queue: its sync
// is routed when it runs.
func (r *Router) EnqueueEntryScheduledSyncJob(ctx context.Context, entryID, accountID string, runAt time.Time, timezone string) error {
	_, err := Enqueue(ctx, r.pool, NewJob{
		Class: EntryScheduledSyncJobClass, Queue: "low_priority", RunAt: runAt, Timezone: timezone,
		Args: EntryScheduledSyncJobArgs{EntryID: entryID, AccountID: &accountID},
	})
	return err
}

// New builds the runner, its router and a worker. config's Enqueuer and
// RailsJobs are set here: syncs a run creates are routed like the writes'.
func New(pool *pgxpool.Pool, rails *railsjobs.Client, config syncs.Config, workerConfig WorkerConfig) (*Router, *Worker) {
	router := &Router{pool: pool, rails: rails, wake: func() {}}
	config.Enqueuer = router
	config.RailsJobs = rails
	router.runner = syncs.NewRunner(config)
	configureExchangeRates(router, rails, config)
	return router, NewWorker(pool, router.runner, router, workerConfig)
}

// Runner is the sync runner the router checks hand-offs with.
func (r *Router) Runner() *syncs.Runner { return r.runner }
