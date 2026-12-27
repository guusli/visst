-- IF NOT EXISTS: earlier builds of the server made these tables themselves.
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

CREATE TABLE IF NOT EXISTS go_jobs.schedule (
  name text PRIMARY KEY,
  last_tick timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);
