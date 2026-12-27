// Package scheduler is the server's cron: it enqueues the maintenance jobs,
// the daily bank sync and the market data import at their times.
//
// Each tick is enqueued once: a row per job in go_jobs.schedule records the
// last tick enqueued, claimed under its row lock, so a restart does not
// repeat it. A tick missed by more than the grace period is skipped, and only
// the latest missed tick is caught up.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/jobs"
)

const schemaSQL = `
CREATE SCHEMA IF NOT EXISTS go_jobs;
CREATE TABLE IF NOT EXISTS go_jobs.schedule (
  name text PRIMARY KEY,
  last_tick timestamptz,
  updated_at timestamptz NOT NULL DEFAULT now()
);
`

// EnsureSchema creates go_jobs.schedule when it is missing.
func EnsureSchema(ctx context.Context, pool *pgxpool.Pool) error {
	if _, err := pool.Exec(ctx, schemaSQL); err != nil {
		return fmt.Errorf("create go_jobs.schedule: %w", err)
	}
	return nil
}

// Enqueuer queues a job inside the claim's transaction. Pending reports
// whether a job of the class is queued or running, and Wake starts the queued
// jobs once the transaction committed.
type Enqueuer interface {
	EnqueueInTx(ctx context.Context, tx pgx.Tx, job jobs.Job) error
	Pending(ctx context.Context, tx pgx.Tx, class string) (bool, error)
	Wake()
}

type Config struct {
	Pool     *pgxpool.Pool
	Enqueuer Enqueuer
	Settings func(ctx context.Context) (Settings, error)
	ZoneName ZoneName
	// GracePeriod is how late a missed tick is still caught up.
	GracePeriod time.Duration
	// PollInterval is how often due ticks are looked for.
	PollInterval time.Duration
	Clock        func() time.Time
}

type Scheduler struct {
	config Config
}

func New(config Config) *Scheduler {
	if config.GracePeriod <= 0 {
		config.GracePeriod = 600 * time.Second
	}
	if config.PollInterval <= 0 {
		config.PollInterval = 15 * time.Second
	}
	if config.Clock == nil {
		config.Clock = time.Now
	}
	return &Scheduler{config: config}
}

// Run enqueues due ticks until ctx ends.
func (s *Scheduler) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.config.PollInterval)
	defer ticker.Stop()
	slog.Info("scheduler started", "grace_period", s.config.GracePeriod)
	for {
		if err := s.Poll(ctx); err != nil && ctx.Err() == nil {
			slog.Error("scheduler poll", "err", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Poll enqueues every entry whose latest tick is due and not yet enqueued.
func (s *Scheduler) Poll(ctx context.Context) error {
	settings, err := s.config.Settings(ctx)
	if err != nil {
		return fmt.Errorf("read schedule settings: %w", err)
	}
	entries, err := Entries(settings, s.config.ZoneName)
	if err != nil {
		return err
	}
	var errs []error
	now := s.config.Clock()
	for _, entry := range entries {
		if err := s.fire(ctx, entry, now); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", entry.Name, err))
		}
	}
	return errors.Join(errs...)
}

// fire enqueues the entry's latest tick if it is within the grace period
// and not enqueued yet.
func (s *Scheduler) fire(ctx context.Context, entry Entry, now time.Time) error {
	tick, err := entry.Cron.Previous(now)
	if err != nil {
		return err
	}
	if now.Unix()-tick.Unix() > int64(s.config.GracePeriod/time.Second) {
		return nil
	}
	claimed, err := s.claim(ctx, entry, tick)
	if err != nil || !claimed {
		return err
	}
	s.config.Enqueuer.Wake()
	slog.Info("scheduled job enqueued", "name", entry.Name, "class", entry.Class, "tick", tick)
	return nil
}

// claim records the tick and enqueues its job in one transaction. It reports
// false when the tick was enqueued before or its job is still pending.
func (s *Scheduler) claim(ctx context.Context, entry Entry, tick time.Time) (bool, error) {
	tx, err := s.config.Pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(ctx)); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.Error("rollback schedule claim", "err", err)
		}
	}()
	if _, err := tx.Exec(ctx, `INSERT INTO go_jobs.schedule (name) VALUES ($1) ON CONFLICT DO NOTHING`, entry.Name); err != nil {
		return false, fmt.Errorf("schedule row: %w", err)
	}
	var lastTick *time.Time
	if err := tx.QueryRow(ctx, `SELECT last_tick FROM go_jobs.schedule WHERE name = $1 FOR UPDATE`, entry.Name).Scan(&lastTick); err != nil {
		return false, fmt.Errorf("lock schedule row: %w", err)
	}
	if lastTick != nil && !lastTick.Before(tick) {
		return false, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE go_jobs.schedule SET last_tick = $2, updated_at = now() WHERE name = $1`, entry.Name, tick); err != nil {
		return false, fmt.Errorf("record tick: %w", err)
	}
	enqueued, err := s.enqueue(ctx, tx, entry)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("commit tick: %w", err)
	}
	return enqueued, nil
}

func (s *Scheduler) enqueue(ctx context.Context, tx pgx.Tx, entry Entry) (bool, error) {
	if entry.UniqueUntilExecuted {
		pending, err := s.config.Enqueuer.Pending(ctx, tx, entry.Class)
		if err != nil {
			return false, err
		}
		if pending {
			slog.Info("scheduled job skipped: one is still queued or running", "name", entry.Name, "class", entry.Class)
			return false, nil
		}
	}
	if err := s.config.Enqueuer.EnqueueInTx(ctx, tx, jobs.Job{Class: entry.Class, Args: entry.Args, Timezone: "UTC"}); err != nil {
		return false, err
	}
	return true, nil
}
