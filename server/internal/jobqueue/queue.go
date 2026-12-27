// Package jobqueue runs the server's background jobs.
//
// Jobs are rows of go_jobs.jobs in the app's database: they survive restarts
// with the database's own durability, a job is claimed with FOR UPDATE SKIP
// LOCKED and held by a lease that a live worker renews (a crashed worker's
// job is taken again once its lease ends), and delays are a run_at column.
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

	"github.com/guusli/visst/server/internal/jobs"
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

// insert adds a job, to run now without a RunAt.
func insert(ctx context.Context, db DB, job jobs.Job) (int64, error) {
	arguments := job.Args
	if arguments == nil {
		arguments = struct{}{}
	}
	args, err := json.Marshal(arguments)
	if err != nil {
		return 0, fmt.Errorf("encode %s arguments: %w", job.Class, err)
	}
	timezone := job.Timezone
	if timezone == "" {
		timezone = "UTC"
	}
	var scheduledAt any
	if !job.RunAt.IsZero() {
		scheduledAt = job.RunAt
	}
	var id int64
	err = db.QueryRow(ctx, `INSERT INTO go_jobs.jobs (class, queue, args, timezone, run_at, scheduled_at)
		VALUES ($1, $2, $3, $4, COALESCE($5::timestamptz, now()), $5) RETURNING id`,
		job.Class, jobs.QueueFor(job.Class), args, timezone, scheduledAt).Scan(&id)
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

// finish removes a job that ran or was discarded.
func finish(ctx context.Context, db DB, id int64) error {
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
	_, err = db.Exec(ctx, `UPDATE go_jobs.jobs SET status = 'queued', locked_by = NULL, locked_until = NULL, run_at = $2, scheduled_at = $2,
		executions = $3, exception_executions = $4, retry_count = $5, error_class = $6, error_message = $7, updated_at = now()
		WHERE id = $1`, job.ID, runAt, job.Executions, exceptions, job.RetryCount, errorClass(failure), failure.Error())
	if err != nil {
		return fmt.Errorf("retry job %d: %w", job.ID, err)
	}
	return nil
}

// kill keeps a job that used up its retries, for a look at why.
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
