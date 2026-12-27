package jobqueue

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/exchangerates"
	"github.com/guusli/visst/server/internal/jobs"
	"github.com/guusli/visst/server/internal/memcache"
	"github.com/guusli/visst/server/internal/syncs"
)

// Queue is what the rest of the server enqueues jobs with.
type Queue struct {
	pool   *pgxpool.Pool
	runner *syncs.Runner
	wake   func()
	// zones resolves a job's timezone, as the sync runner does.
	zones syncs.ZoneResolver
}

var _ jobs.Enqueuer = (*Queue)(nil)

// Enqueue puts a job on the queue and wakes the worker.
func (q *Queue) Enqueue(ctx context.Context, job jobs.Job) error {
	if _, err := insert(ctx, q.pool, job); err != nil {
		return err
	}
	q.wake()
	return nil
}

// EnqueueInTx puts a job on the queue once tx commits. The caller wakes the
// worker with Wake after that.
func (q *Queue) EnqueueInTx(ctx context.Context, tx pgx.Tx, job jobs.Job) error {
	_, err := insert(ctx, tx, job)
	return err
}

// Wake makes an idle worker look for jobs now.
func (q *Queue) Wake() { q.wake() }

// Pending reports whether a job of the class is queued or running.
func (q *Queue) Pending(ctx context.Context, tx pgx.Tx, class string) (bool, error) {
	var pending bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM go_jobs.jobs WHERE class = $1 AND status IN ('queued', 'running'))`, class).Scan(&pending)
	if err != nil {
		return false, fmt.Errorf("pending %s: %w", class, err)
	}
	return pending, nil
}

// EnqueueSyncJob runs a sync in the given zone.
func (q *Queue) EnqueueSyncJob(ctx context.Context, syncID, timezone string) error {
	return q.Enqueue(ctx, jobs.Job{Class: jobs.Sync, Args: jobs.SyncArgs{SyncID: syncID}, Timezone: timezone})
}

// CancelSync stops a sync: one that has not started ends now, a running one
// after the step it is on. A sync that has finished is left as it is.
func (q *Queue) CancelSync(ctx context.Context, syncID string) error {
	conn, err := q.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	defer conn.Release()
	_, err = q.runner.RequestCancel(ctx, conn.Conn(), syncID)
	return err
}

// EnqueueExchangeRateBalanceRefreshJob recalculates the balances the rates
// change.
func (q *Queue) EnqueueExchangeRateBalanceRefreshJob(ctx context.Context, rates []exchangerates.StoredRate, timezone string) error {
	return q.Enqueue(ctx, jobs.Job{Class: jobs.RefreshRatedBalances, Args: storedRateArgs(rates), Timezone: timezone})
}

// New builds the queue and its worker. config's enqueuers are set here:
// syncs a run creates go on the same queue.
func New(pool *pgxpool.Pool, config syncs.Config, workerConfig WorkerConfig) (*Queue, *Worker) {
	queue := &Queue{pool: pool, wake: func() {}, zones: config.Zones}
	config.Enqueuer = queue
	config.Jobs = queue
	config.Guards = memcache.New()
	if config.ExchangeRates != nil {
		config.ExchangeRates.Refresher = queue
		config.ExchangeRates.Locks = memcache.New()
	}
	queue.runner = syncs.NewRunner(config)
	return queue, NewWorker(pool, queue.runner, queue, workerConfig)
}

// jobLocation is the zone a job runs in; UTC for an unknown name.
func jobLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return location
}
