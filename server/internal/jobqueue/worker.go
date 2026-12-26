package jobqueue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/syncs"
)

type WorkerConfig struct {
	// Concurrency is how many jobs run at once (GO_JOBS_CONCURRENCY).
	Concurrency int
	// PollInterval is how often idle workers look for due jobs.
	PollInterval time.Duration
	// Lease is how long a claimed job is held without renewal before
	// another worker may take it.
	Lease time.Duration
	// ShutdownTimeout is how long Run waits for running jobs once its
	// context ends, as Sidekiq's shutdown timeout.
	ShutdownTimeout time.Duration
}

func (c WorkerConfig) withDefaults() WorkerConfig {
	if c.Concurrency <= 0 {
		c.Concurrency = 2
	}
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.Lease <= 0 {
		c.Lease = 5 * time.Minute
	}
	if c.ShutdownTimeout <= 0 {
		c.ShutdownTimeout = 25 * time.Second
	}
	return c
}

// Worker runs the queue's jobs.
type Worker struct {
	pool   *pgxpool.Pool
	runner *syncs.Runner
	router *Router
	config WorkerConfig
	id     string
	wake   chan struct{}
}

func NewWorker(pool *pgxpool.Pool, runner *syncs.Runner, router *Router, config WorkerConfig) *Worker {
	w := &Worker{pool: pool, runner: runner, router: router, config: config.withDefaults(), id: workerID(), wake: make(chan struct{}, 1)}
	router.wake = w.Wake
	return w
}

func workerID() string {
	host, err := os.Hostname()
	if err != nil {
		host = "go"
	}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return host
	}
	return host + ":" + hex.EncodeToString(suffix)
}

// Wake makes an idle worker look for jobs now.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Run works the queue until ctx ends, then waits up to the shutdown timeout
// for running jobs. Jobs run on a context that the shutdown does not cancel,
// so a sync is never failed half way by it; one still running when Run
// returns keeps its lease and runs again after it ends.
func (w *Worker) Run(ctx context.Context) error {
	var running sync.WaitGroup
	slots := make(chan struct{}, w.config.Concurrency)
	ticker := time.NewTicker(w.config.PollInterval)
	defer ticker.Stop()
	slog.Info("Go job runner started", "worker", w.id, "concurrency", w.config.Concurrency)
	for ctx.Err() == nil {
		claimed := w.fill(ctx, slots, &running)
		if claimed {
			continue
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		case <-w.wake:
		}
	}
	return w.drain(&running)
}

// fill claims due jobs while a slot is free; it reports whether it claimed
// any.
func (w *Worker) fill(ctx context.Context, slots chan struct{}, running *sync.WaitGroup) bool {
	claimedAny := false
	for ctx.Err() == nil {
		select {
		case slots <- struct{}{}:
		default:
			return claimedAny
		}
		job, err := claim(ctx, w.pool, w.id, w.config.Lease)
		if err != nil || job == nil {
			<-slots
			if err != nil && ctx.Err() == nil {
				slog.Error("claim job", "err", err)
			}
			return claimedAny
		}
		claimedAny = true
		running.Add(1)
		go func() {
			defer running.Done()
			defer func() { <-slots }()
			w.execute(context.WithoutCancel(ctx), job)
		}()
	}
	return claimedAny
}

func (w *Worker) drain(running *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() {
		running.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-time.After(w.config.ShutdownTimeout):
		return fmt.Errorf("jobs still running after %s; they run again once their lease ends", w.config.ShutdownTimeout)
	}
}

// RunReady runs every due job, one at a time, until none is left (jobs a
// run schedules for later stay). For tests and the comparison tools.
func (w *Worker) RunReady(ctx context.Context) (int, error) {
	ran := 0
	for {
		job, err := claim(ctx, w.pool, w.id, w.config.Lease)
		if err != nil {
			return ran, err
		}
		if job == nil {
			return ran, nil
		}
		w.execute(ctx, job)
		ran++
	}
}

// PerformNow is perform_now of a job that is not on the queue: a retry is
// enqueued as Active Job's retry_job does, and an error that would go to
// Sidekiq's retries is returned (perform_now raises it).
func (w *Worker) PerformNow(ctx context.Context, job NewJob) error {
	args, err := json.Marshal(job.Args)
	if err != nil {
		return err
	}
	transient := &Job{Class: job.Class, Queue: job.Queue, Args: args, Timezone: job.Timezone, Locale: "en", ExceptionExecutions: map[string]int{}}
	if transient.Timezone == "" {
		transient.Timezone = "UTC"
	}
	performErr := w.perform(ctx, transient)
	var handOff *syncs.HandOff
	if performErr == nil || errors.Is(performErr, syncs.ErrSyncNotFound) || errors.As(performErr, &handOff) ||
		errors.Is(performErr, syncs.ErrConcurrentSync) {
		return w.settle(ctx, transient, performErr)
	}
	return performErr
}

// execute runs a claimed job and settles it: finished, retried or dead.
func (w *Worker) execute(ctx context.Context, job *Job) {
	stop := w.keepLease(ctx, job.ID)
	err := w.perform(ctx, job)
	stop()
	if err := w.settle(ctx, job, err); err != nil {
		slog.Error("settle job", "job", job.ID, "class", job.Class, "err", err)
	}
}

func (w *Worker) keepLease(ctx context.Context, id int64) func() {
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(w.config.Lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := renewLease(ctx, w.pool, id, w.id, w.config.Lease); err != nil {
					slog.Error("renew job lease", "job", id, "err", err)
				}
			}
		}
	}()
	return func() { close(done) }
}

func (w *Worker) perform(ctx context.Context, job *Job) error {
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	defer conn.Release()
	switch job.Class {
	case SyncJobClass:
		var args SyncJobArgs
		if err := json.Unmarshal(job.Args, &args); err != nil {
			return fmt.Errorf("SyncJob arguments: %w", err)
		}
		return w.runner.PerformSyncJob(ctx, conn.Conn(), syncs.SyncJob{
			SyncID: args.SyncID, Executions: job.Executions + 1, Timezone: job.Timezone,
		})
	case EntryScheduledSyncJobClass:
		var args EntryScheduledSyncJobArgs
		if err := json.Unmarshal(job.Args, &args); err != nil {
			return fmt.Errorf("EntryScheduledSyncJob arguments: %w", err)
		}
		return w.runner.PerformEntryScheduledSyncJob(ctx, conn.Conn(), syncs.EntryScheduledSyncJob{
			EntryID: args.EntryID, AccountID: args.AccountID, Timezone: job.Timezone,
		})
	}
	return fmt.Errorf("no handler for job class %s", job.Class)
}

// settle applies the outcome as Active Job and Sidekiq would: done or
// discarded jobs go, a hand-off becomes Rails' SyncJob, ConcurrentSyncError
// and Deadlocked retry per their retry_on, any other error retries as
// Sidekiq does and ends in the dead jobs.
func (w *Worker) settle(ctx context.Context, job *Job, err error) error {
	var handOff *syncs.HandOff
	switch {
	case err == nil:
		return finish(ctx, w.pool, job.ID)
	case errors.Is(err, syncs.ErrSyncNotFound):
		slog.Warn("job discarded: its sync no longer exists", "job", job.ID)
		return finish(ctx, w.pool, job.ID)
	case errors.As(err, &handOff):
		var args SyncJobArgs
		if decodeErr := json.Unmarshal(job.Args, &args); decodeErr != nil {
			return fmt.Errorf("SyncJob arguments: %w", decodeErr)
		}
		slog.Info("sync handed to Rails", "sync", args.SyncID, "reason", handOff.Reason)
		if enqueueErr := w.router.EnqueueRailsSyncJob(ctx, args.SyncID, job.Timezone); enqueueErr != nil {
			return w.fail(ctx, job, enqueueErr)
		}
		return finish(ctx, w.pool, job.ID)
	case errors.Is(err, syncs.ErrConcurrentSync):
		runAt, _ := retryOn(job, concurrentSyncKey, concurrentSyncWait, 0, time.Now())
		return retry(ctx, w.pool, job, runAt, err)
	}
	return w.fail(ctx, job, err)
}

func (w *Worker) fail(ctx context.Context, job *Job, err error) error {
	slog.Error("job failed", "job", job.ID, "class", job.Class, "err", err)
	if pgCode(err) == "40P01" {
		if runAt, ok := retryOn(job, deadlockedKey, deadlockedWait, deadlockedAttempts, time.Now()); ok {
			return retry(ctx, w.pool, job, runAt, err)
		}
	}
	runAt, ok := sidekiqRetry(job, time.Now())
	if !ok {
		return kill(ctx, w.pool, job, err)
	}
	return retry(ctx, w.pool, job, runAt, err)
}
