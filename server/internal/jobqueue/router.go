package jobqueue

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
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
	// zones resolves a job's timezone, as the sync runner does.
	zones syncs.ZoneResolver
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

// Enqueue is perform_later of any job class: on Go's queue when Go runs
// the class (it registered FromRails), into Sidekiq as Rails would push it
// otherwise. SyncJob is routed as EnqueueSyncJob routes it. An empty queue
// is the class's queue_as.
func (r *Router) Enqueue(ctx context.Context, job railsjobs.Job) (railsjobs.Enqueued, error) {
	if job.Queue == "" {
		queue, ok := railsjobs.QueueFor(job.Class)
		if !ok {
			return railsjobs.Enqueued{}, fmt.Errorf("no queue known for %s", job.Class)
		}
		job.Queue = queue
	}
	if job.Class == SyncJobClass {
		syncID, err := RecordID(job.Args, 0, "Sync")
		if err != nil {
			return railsjobs.Enqueued{}, fmt.Errorf("SyncJob: %w", err)
		}
		return railsjobs.Enqueued{}, r.EnqueueSyncJob(ctx, syncID, job.Timezone)
	}
	jobType, ok := runsInGo(job.Class)
	if !ok {
		return r.rails.Enqueue(ctx, job)
	}
	args, err := jobType.FromRails(job.Args)
	if err != nil {
		return railsjobs.Enqueued{}, fmt.Errorf("%s arguments: %w", job.Class, err)
	}
	if _, err := Enqueue(ctx, r.pool, NewJob{Class: job.Class, Queue: job.Queue, Args: args, Timezone: job.Timezone, RunAt: job.RunAt}); err != nil {
		return railsjobs.Enqueued{}, err
	}
	r.wake()
	return railsjobs.Enqueued{}, nil
}

// EnqueueInTx is perform_later for the scheduler, inside its claim's
// transaction: a class Go runs is inserted with tx and runs once tx
// commits; for any other class the Sidekiq push is returned, to run after
// the commit (it returns the Sidekiq jid).
func (r *Router) EnqueueInTx(ctx context.Context, tx pgx.Tx, job railsjobs.Job) (func(context.Context) (string, error), error) {
	jobType, ok := runsInGo(job.Class)
	if !ok {
		return func(ctx context.Context) (string, error) {
			enqueued, err := r.rails.Enqueue(ctx, job)
			return enqueued.JID, err
		}, nil
	}
	args, err := jobType.FromRails(job.Args)
	if err != nil {
		return nil, fmt.Errorf("%s arguments: %w", job.Class, err)
	}
	if _, err := Enqueue(ctx, tx, NewJob{Class: job.Class, Queue: job.Queue, Args: args, Timezone: job.Timezone, RunAt: job.RunAt}); err != nil {
		return nil, err
	}
	return func(context.Context) (string, error) {
		r.wake()
		return "", nil
	}, nil
}

// Pending reports whether a job of the class is queued or running on Go's
// queue (sidekiq-unique-jobs' until_executed lock).
func (r *Router) Pending(ctx context.Context, tx pgx.Tx, class string) (bool, error) {
	var pending bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM go_jobs.jobs WHERE class = $1 AND status IN ('queued', 'running'))`, class).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("pending %s: %w", class, err)
	}
	return pending, nil
}

// SetIfAbsent is the Sidekiq Redis guard Rails code takes (SET NX EX).
func (r *Router) SetIfAbsent(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	return r.rails.SetIfAbsent(ctx, key, value, ttl)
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
	router := &Router{pool: pool, rails: rails, wake: func() {}, zones: config.Zones}
	config.Enqueuer = router
	config.RailsJobs = router
	router.runner = syncs.NewRunner(config)
	configureExchangeRates(router, rails, config)
	return router, NewWorker(pool, router.runner, router, workerConfig)
}

// Runner is the sync runner the router checks hand-offs with.
func (r *Router) Runner() *syncs.Runner { return r.runner }
