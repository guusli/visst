// Package jobqueue is the Go server's own job queue (GO_JOBS=1): the sync
// jobs Go's write handlers create run here instead of in Rails' Sidekiq.
//
// Jobs are rows of go_jobs.jobs in the app's Postgres database: they survive
// restarts with the database's own durability, a job is claimed with FOR
// UPDATE SKIP LOCKED and held by a lease that a live worker renews (a crashed
// worker's job is taken again once its lease ends), and delays are a run_at
// column. The table lives in its own schema, outside Rails' public schema,
// so Rails' schema dumps and the writecompare snapshots never see it.
package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// Job classes the queue runs.
const (
	SyncJobClass               = "SyncJob"
	EntryScheduledSyncJobClass = "EntryScheduledSyncJob"
)

const schemaSQL = `
CREATE SCHEMA IF NOT EXISTS go_jobs;
CREATE TABLE IF NOT EXISTS go_jobs.jobs (
  id bigserial PRIMARY KEY,
  job_id uuid NOT NULL DEFAULT gen_random_uuid(),
  class text NOT NULL,
  queue text NOT NULL,
  args jsonb NOT NULL,
  timezone text NOT NULL,
  locale text NOT NULL DEFAULT 'en',
  run_at timestamptz NOT NULL,
  scheduled_at timestamptz,
  executions integer NOT NULL DEFAULT 0,
  exception_executions jsonb NOT NULL DEFAULT '{}',
  retry_count integer,
  status text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'dead')),
  locked_by text,
  locked_until timestamptz,
  error_class text,
  error_message text,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS jobs_ready ON go_jobs.jobs (run_at) WHERE status <> 'dead';
`

// DB is a pool, connection or transaction.
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// EnsureSchema creates go_jobs.jobs when it is missing.
func EnsureSchema(ctx context.Context, db DB) error {
	if _, err := db.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("create go_jobs schema: %w", err)
	}
	return nil
}

// Job is a row of go_jobs.jobs.
type Job struct {
	ID                  int64
	JobID               string
	Class               string
	Queue               string
	Args                json.RawMessage
	Timezone            string
	Locale              string
	RunAt               time.Time
	ScheduledAt         *time.Time
	Executions          int
	ExceptionExecutions map[string]int
	RetryCount          *int
	Status              string
	ErrorClass          *string
	ErrorMessage        *string
	CreatedAt           time.Time
}

// SyncJobArgs are SyncJob's arguments: the sync.
type SyncJobArgs struct {
	SyncID string `json:"sync_id"`
}

// EntryScheduledSyncJobArgs are EntryScheduledSyncJob's arguments.
type EntryScheduledSyncJobArgs struct {
	EntryID   string  `json:"entry_id"`
	AccountID *string `json:"account_id"`
}

// NewJob is perform_later of a job: Queue is the class's queue_as,
// Timezone the zone it is enqueued in; a zero RunAt runs it now.
type NewJob struct {
	Class    string
	Queue    string
	Args     any
	Timezone string
	RunAt    time.Time
}

// Enqueue inserts a job.
func Enqueue(ctx context.Context, db DB, job NewJob) (int64, error) {
	args, err := json.Marshal(job.Args)
	if err != nil {
		return 0, fmt.Errorf("encode %s arguments: %w", job.Class, err)
	}
	timezone := job.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	var scheduledAt, runAt any
	if !job.RunAt.IsZero() {
		scheduledAt = job.RunAt
		runAt = job.RunAt
	}
	var id int64
	err = db.QueryRow(ctx, `INSERT INTO go_jobs.jobs (class, queue, args, timezone, run_at, scheduled_at)
		VALUES ($1, $2, $3, $4, COALESCE($5::timestamptz, now()), $6) RETURNING id`, job.Class, job.Queue, args, timezone, runAt, scheduledAt).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("enqueue %s: %w", job.Class, err)
	}
	return id, nil
}

const jobColumns = `id, job_id::text, class, queue, args, timezone, locale, run_at, scheduled_at, executions,
	exception_executions, retry_count, status, error_class, error_message, created_at`

func scanJob(row pgx.Row) (*Job, error) {
	var job Job
	var scheduledAt pgtype.Timestamptz
	var exceptions []byte
	err := row.Scan(&job.ID, &job.JobID, &job.Class, &job.Queue, &job.Args, &job.Timezone, &job.Locale, &job.RunAt,
		&scheduledAt, &job.Executions, &exceptions, &job.RetryCount, &job.Status, &job.ErrorClass, &job.ErrorMessage, &job.CreatedAt)
	if err != nil {
		return nil, err
	}
	if scheduledAt.Valid {
		job.ScheduledAt = &scheduledAt.Time
	}
	if err := json.Unmarshal(exceptions, &job.ExceptionExecutions); err != nil {
		return nil, fmt.Errorf("job %d exception_executions: %w", job.ID, err)
	}
	return &job, nil
}

// List is every job in the queue, dead ones included, oldest first.
func List(ctx context.Context, db DB) ([]*Job, error) {
	rows, err := db.Query(ctx, `SELECT `+jobColumns+` FROM go_jobs.jobs ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list jobs: %w", err)
	}
	defer rows.Close()
	var jobs []*Job
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}

// claim takes the next due job (higher priority queues first) under a lease.
func claim(ctx context.Context, db DB, worker string, lease time.Duration) (*Job, error) {
	job, err := scanJob(db.QueryRow(ctx, `
		UPDATE go_jobs.jobs SET status = 'running', locked_by = $1, locked_until = now() + $2::interval, updated_at = now()
		WHERE id = (
		  SELECT id FROM go_jobs.jobs
		  WHERE run_at <= now() AND (status = 'queued' OR (status = 'running' AND locked_until < now()))
		  ORDER BY CASE queue WHEN 'high_priority' THEN 0 WHEN 'medium_priority' THEN 1 ELSE 2 END, run_at, id
		  LIMIT 1 FOR UPDATE SKIP LOCKED
		)
		RETURNING `+jobColumns, worker, fmt.Sprintf("%d milliseconds", lease.Milliseconds())))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claim job: %w", err)
	}
	return job, nil
}

func renewLease(ctx context.Context, db DB, id int64, worker string, lease time.Duration) error {
	_, err := db.Exec(ctx, `UPDATE go_jobs.jobs SET locked_until = now() + $3::interval WHERE id = $1 AND locked_by = $2 AND status = 'running'`,
		id, worker, fmt.Sprintf("%d milliseconds", lease.Milliseconds()))
	if err != nil {
		return fmt.Errorf("renew lease of job %d: %w", id, err)
	}
	return nil
}

// finish removes a job that ran, was discarded or was handed to Rails.
func finish(ctx context.Context, db DB, id int64) error {
	if id == 0 {
		return nil
	}
	if _, err := db.Exec(ctx, `DELETE FROM go_jobs.jobs WHERE id = $1`, id); err != nil {
		return fmt.Errorf("finish job %d: %w", id, err)
	}
	return nil
}

// retry puts the job back for runAt with its new counters and the error.
func retry(ctx context.Context, db DB, job *Job, runAt time.Time, failure error) error {
	exceptions, err := json.Marshal(job.ExceptionExecutions)
	if err != nil {
		return err
	}
	if job.ID == 0 {
		_, err = db.Exec(ctx, `INSERT INTO go_jobs.jobs (class, queue, args, timezone, locale, run_at, scheduled_at, executions,
			exception_executions, retry_count, error_class, error_message)
			VALUES ($1, $2, $3, $4, $5, $6, $6, $7, $8, $9, $10, $11)`, job.Class, job.Queue, job.Args, job.Timezone, job.Locale,
			runAt, job.Executions, exceptions, job.RetryCount, errorClass(failure), failure.Error())
		if err != nil {
			return fmt.Errorf("enqueue retry of %s: %w", job.Class, err)
		}
		return nil
	}
	_, err = db.Exec(ctx, `UPDATE go_jobs.jobs SET status = 'queued', locked_by = NULL, locked_until = NULL, run_at = $2, scheduled_at = $2,
		executions = $3, exception_executions = $4, retry_count = $5, error_class = $6, error_message = $7, updated_at = now()
		WHERE id = $1`, job.ID, runAt, job.Executions, exceptions, job.RetryCount, errorClass(failure), failure.Error())
	if err != nil {
		return fmt.Errorf("retry job %d: %w", job.ID, err)
	}
	return nil
}

// kill moves a job that used up its retries to the dead jobs, as Sidekiq's
// dead set keeps them.
func kill(ctx context.Context, db DB, job *Job, failure error) error {
	_, err := db.Exec(ctx, `UPDATE go_jobs.jobs SET status = 'dead', locked_by = NULL, locked_until = NULL,
		retry_count = $2, error_class = $3, error_message = $4, updated_at = now() WHERE id = $1`,
		job.ID, job.RetryCount, errorClass(failure), failure.Error())
	if err != nil {
		return fmt.Errorf("kill job %d: %w", job.ID, err)
	}
	return nil
}

func errorClass(err error) string {
	return fmt.Sprintf("%T", err)
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}
