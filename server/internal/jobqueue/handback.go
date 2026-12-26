package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/railsjobs"
)

// HandBack moves the jobs left on Go's queue to Rails' Sidekiq, for a
// server started with GO_JOBS off: without it a sync queued while GO_JOBS
// was on would wait as pending until Rails' stale cleaner. A job keeps its
// class, queue, arguments, zone and run time; Active Job's retry counters
// start again. Running jobs whose lease has not run out (another server
// still has GO_JOBS on) and dead ones stay. It does nothing when the queue
// was never created.
func HandBack(ctx context.Context, pool *pgxpool.Pool, rails *railsjobs.Client) (int, error) {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass('go_jobs.jobs') IS NOT NULL`).Scan(&exists); err != nil {
		return 0, fmt.Errorf("look for Go's job queue: %w", err)
	}
	if !exists {
		return 0, nil
	}
	moved := 0
	for {
		handed, err := handBackOne(ctx, pool, rails)
		if err != nil || !handed {
			return moved, err
		}
		moved++
	}
}

func handBackOne(ctx context.Context, pool *pgxpool.Pool, rails *railsjobs.Client) (bool, error) {
	tx, err := pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	job, err := scanJob(tx.QueryRow(ctx, `SELECT `+jobColumns+` FROM go_jobs.jobs
		WHERE status = 'queued' OR (status = 'running' AND locked_until < now())
		ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED`))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read Go's job queue: %w", err)
	}
	railsJob, err := asRailsJob(job)
	if err != nil {
		return false, err
	}
	if _, err := rails.Enqueue(ctx, railsJob); err != nil {
		return false, fmt.Errorf("hand job %d to Sidekiq: %w", job.ID, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM go_jobs.jobs WHERE id = $1`, job.ID); err != nil {
		return false, fmt.Errorf("remove handed-back job %d: %w", job.ID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("remove handed-back job %d: %w", job.ID, err)
	}
	slog.Info("Go job handed to Sidekiq", "class", job.Class, "args", string(job.Args), "run_at", job.RunAt)
	return true, nil
}

func asRailsJob(job *Job) (railsjobs.Job, error) {
	railsJob := railsjobs.Job{Class: job.Class, Queue: job.Queue, Timezone: job.Timezone, Locale: job.Locale}
	if job.RunAt.After(time.Now()) {
		railsJob.RunAt = job.RunAt
	}
	switch job.Class {
	case SyncJobClass:
		var args SyncJobArgs
		if err := json.Unmarshal(job.Args, &args); err != nil {
			return railsJob, fmt.Errorf("job %d arguments: %w", job.ID, err)
		}
		railsJob.Args = []any{railsjobs.Record("Sync", args.SyncID)}
	case EntryScheduledSyncJobClass:
		var args EntryScheduledSyncJobArgs
		if err := json.Unmarshal(job.Args, &args); err != nil {
			return railsJob, fmt.Errorf("job %d arguments: %w", job.ID, err)
		}
		var accountID any
		if args.AccountID != nil {
			accountID = *args.AccountID
		}
		railsJob.Args = []any{args.EntryID, accountID}
	default:
		return railsJob, fmt.Errorf("job %d: unknown class %s", job.ID, job.Class)
	}
	return railsJob, nil
}
