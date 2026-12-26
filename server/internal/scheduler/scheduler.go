// Package scheduler is the Go server's cron (GO_JOBS=1): it enqueues the
// jobs of config/schedule.yml and of AutoSyncScheduler and
// MarketDataScheduler (except AccountLogoBackfillJob, which stays on
// sidekiq-cron) at the times sidekiq-cron would, and takes those jobs over
// from sidekiq-cron (handover.go).
//
// Each tick is enqueued once: a row per job in go_jobs.schedule records the
// last tick enqueued, claimed under its row lock, so two Go processes never
// both enqueue it and a restart does not repeat it. The tick is also
// claimed in sidekiq-cron's own sorted set of enqueued ticks, as
// sidekiq-cron's poller claims it, so a sidekiq-cron that still has the job
// enabled (during a handover) cannot enqueue the same tick. As in
// sidekiq-cron, a tick missed by more than the grace period
// (SIDEKIQ_CRON_GRACE_PERIOD_SECONDS) is skipped, and only the latest
// missed tick is caught up.
package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/guusli/visst/server/internal/railsjobs"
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

// Enqueuer is perform_later inside the claim's transaction: a class Go
// runs is inserted with tx; for any other it returns the Sidekiq push to
// run once tx commits. Pending reports whether a job of a class Go runs is
// queued or running (for UniqueUntilExecuted).
type Enqueuer interface {
	EnqueueInTx(ctx context.Context, tx pgx.Tx, job railsjobs.Job) (push func(context.Context) (string, error), err error)
	Pending(ctx context.Context, tx pgx.Tx, class string) (bool, error)
}

type Config struct {
	Pool     *pgxpool.Pool
	Redis    redis.Cmdable
	Enqueuer Enqueuer
	Settings func(ctx context.Context) (Settings, error)
	ZoneName ZoneName
	// GracePeriod is sidekiq-cron's reschedule_grace_period.
	GracePeriod time.Duration
	// PollInterval is how often due ticks are looked for (sidekiq-cron
	// polls every 30 s).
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

// GracePeriodFromEnv is config/initializers/sidekiq.rb:
// Integer(SIDEKIQ_CRON_GRACE_PERIOD_SECONDS) seconds when positive, else
// 600.
func GracePeriodFromEnv(value string) time.Duration {
	if value == "" {
		return 600 * time.Second
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(value), 0, 64)
	if err != nil || seconds <= 0 {
		return 600 * time.Second
	}
	return time.Duration(seconds) * time.Second
}

// Run takes the jobs over from sidekiq-cron and enqueues due ticks until
// ctx ends. Ownership is asserted again on every poll, so a job Rails
// re-creates enabled is disabled within one interval (its ticks are
// claimed in sidekiq-cron's set either way).
func (s *Scheduler) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.config.PollInterval)
	defer ticker.Stop()
	slog.Info("Go scheduler started", "jobs", OwnedNames(), "grace_period", s.config.GracePeriod)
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

// Poll takes the jobs over and enqueues every entry whose latest tick is
// due and not yet enqueued.
func (s *Scheduler) Poll(ctx context.Context) error {
	if disabled, err := Take(ctx, s.config.Redis, OwnedNames()); err != nil {
		slog.Error("take sidekiq-cron jobs", "err", err)
	} else if disabled > 0 {
		slog.Info("sidekiq-cron jobs disabled: Go runs them", "count", disabled)
	}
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
	claimed, push, err := s.claim(ctx, entry, tick)
	if err != nil || !claimed {
		return err
	}
	jid := ""
	if push != nil {
		if jid, err = push(ctx); err != nil {
			return fmt.Errorf("enqueue %s into Sidekiq: %w", entry.Class, err)
		}
	}
	slog.Info("scheduled job enqueued", "name", entry.Name, "class", entry.Class, "tick", tick)
	return s.recordEnqueue(ctx, entry.Name, now, jid)
}

// claim takes the tick under the entry's row lock: recorded as the last
// tick, claimed in sidekiq-cron's set and the job enqueued, in one
// transaction. It reports false when the tick was enqueued before (by Go
// or by sidekiq-cron).
func (s *Scheduler) claim(ctx context.Context, entry Entry, tick time.Time) (bool, func(context.Context) (string, error), error) {
	tx, err := s.config.Pool.Begin(ctx)
	if err != nil {
		return false, nil, fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err := tx.Rollback(context.WithoutCancel(ctx)); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.Error("rollback schedule claim", "err", err)
		}
	}()
	if _, err := tx.Exec(ctx, `INSERT INTO go_jobs.schedule (name) VALUES ($1) ON CONFLICT DO NOTHING`, entry.Name); err != nil {
		return false, nil, fmt.Errorf("schedule row: %w", err)
	}
	var lastTick *time.Time
	if err := tx.QueryRow(ctx, `SELECT last_tick FROM go_jobs.schedule WHERE name = $1 FOR UPDATE`, entry.Name).Scan(&lastTick); err != nil {
		return false, nil, fmt.Errorf("lock schedule row: %w", err)
	}
	if lastTick != nil && !lastTick.Before(tick) {
		return false, nil, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE go_jobs.schedule SET last_tick = $2, updated_at = now() WHERE name = $1`, entry.Name, tick); err != nil {
		return false, nil, fmt.Errorf("record tick: %w", err)
	}
	claimed, err := s.claimInSidekiqCron(ctx, entry.Name, tick)
	if err != nil {
		return false, nil, err
	}
	if !claimed {
		return false, nil, commit(ctx, tx)
	}
	committed := false
	defer func() {
		if !committed {
			s.unclaimInSidekiqCron(context.WithoutCancel(ctx), entry.Name, tick)
		}
	}()
	push, err := s.enqueue(ctx, tx, entry)
	if err != nil {
		return false, nil, err
	}
	if err := commit(ctx, tx); err != nil {
		return false, nil, err
	}
	committed = true
	return true, push, nil
}

func commit(ctx context.Context, tx pgx.Tx) error {
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit tick: %w", err)
	}
	return nil
}

// unclaimInSidekiqCron gives a tick back when its job could not be
// enqueued, so the next poll tries it again.
func (s *Scheduler) unclaimInSidekiqCron(ctx context.Context, name string, tick time.Time) {
	if err := s.config.Redis.ZRem(ctx, enqueuedKey(name), tickMember(tick)).Err(); err != nil {
		slog.Error("give back sidekiq-cron tick", "name", name, "tick", tick, "err", err)
	}
}

func tickMember(tick time.Time) string { return tick.UTC().Format("2006-01-02T15:04:05Z") }

// claimInSidekiqCron is sidekiq-cron's should_enqueue? claim: ZADD of the
// tick to the job's set of enqueued ticks; false when it was there.
func (s *Scheduler) claimInSidekiqCron(ctx context.Context, name string, tick time.Time) (bool, error) {
	added, err := s.config.Redis.ZAdd(ctx, enqueuedKey(name), redis.Z{
		Score:  float64(tick.Unix()),
		Member: tickMember(tick),
	}).Result()
	if err != nil {
		return false, fmt.Errorf("claim tick in sidekiq-cron: %w", err)
	}
	return added == 1, nil
}

func (s *Scheduler) enqueue(ctx context.Context, tx pgx.Tx, entry Entry) (func(context.Context) (string, error), error) {
	if entry.UniqueUntilExecuted {
		pending, err := s.config.Enqueuer.Pending(ctx, tx, entry.Class)
		if err != nil {
			return nil, err
		}
		if pending {
			slog.Info("scheduled job skipped: one is still queued or running", "name", entry.Name, "class", entry.Class)
			return nil, nil
		}
	}
	return s.config.Enqueuer.EnqueueInTx(ctx, tx, railsjobs.Job{
		Class: entry.Class, Queue: entry.Queue, Args: entry.Args, Timezone: "UTC",
	})
}

// recordEnqueue is sidekiq-cron's bookkeeping after an enqueue, on the job
// sidekiq-cron has (none when it has no such job): last_enqueue_time, the
// jid history (10 entries) and the pruning of ticks older than a day.
func (s *Scheduler) recordEnqueue(ctx context.Context, name string, now time.Time, jid string) error {
	exists, err := s.config.Redis.Exists(ctx, cronJobKey(name)).Result()
	if err != nil {
		return fmt.Errorf("sidekiq-cron job %s: %w", name, err)
	}
	if exists == 0 {
		return nil
	}
	history, err := json.Marshal(map[string]any{"jid": nilIfEmpty(jid), "enqueued": now.UTC().Format("2006-01-02T15:04:05.000Z")})
	if err != nil {
		return err
	}
	_, err = s.config.Redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.HSet(ctx, cronJobKey(name), "last_enqueue_time", now.UTC().Format("2006-01-02 15:04:05 -0700"))
		pipe.LPush(ctx, jidHistoryKey(name), history)
		pipe.LTrim(ctx, jidHistoryKey(name), 0, 9)
		pipe.ZRemRangeByScore(ctx, enqueuedKey(name), "0", "("+strconv.FormatFloat(float64(now.Unix())-86400, 'f', -1, 64))
		return nil
	})
	if err != nil {
		return fmt.Errorf("sidekiq-cron bookkeeping of %s: %w", name, err)
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
