package jobqueue

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/maintenance"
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
	// Maintenance runs the clean-up jobs; nil reads its settings from the
	// environment.
	Maintenance *maintenance.Cleaner
	// Env is the environment jobs read (os.Getenv when nil).
	Env func(string) string
	// CheckRequest, when set, may refuse a job's request to an outside
	// service (the comparison tools allow only their fakes).
	CheckRequest func(*http.Request) error
}

func (c WorkerConfig) env() func(string) string {
	if c.Env == nil {
		return os.Getenv
	}
	return c.Env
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
	if c.Maintenance == nil {
		c.Maintenance = maintenance.New(maintenance.ConfigFromEnv(c.env()))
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
	if w.settlesInQueue(transient, performErr) {
		return w.settle(ctx, transient, performErr)
	}
	return performErr
}

// settlesInQueue says whether Active Job handles the outcome of a
// perform_now itself (done, discarded, handed off or retried by the
// class's retry_on) rather than raising it.
func (w *Worker) settlesInQueue(job *Job, err error) bool {
	var handOff *syncs.HandOff
	if err == nil || errors.Is(err, ErrDiscard) || errors.As(err, &handOff) {
		return true
	}
	jobType, typeErr := jobTypeOf(job.Class)
	if typeErr != nil || jobType.RetryOn == nil {
		return false
	}
	probe := *job
	probe.ExceptionExecutions = map[string]int{}
	_, retried := jobType.RetryOn(&probe, err, time.Now())
	return retried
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
	jobType, err := jobTypeOf(job.Class)
	if err != nil {
		return err
	}
	conn, err := w.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("acquire connection: %w", err)
	}
	defer conn.Release()
	return jobType.Perform(ctx, &Run{
		Job: job, Conn: conn.Conn(), Pool: w.pool, Runner: w.runner, Router: w.router, Rails: w.router.rails,
		Maintenance: w.config.Maintenance,
		Env:         w.config.env(), CheckRequest: w.config.CheckRequest,
	})
}

// settle applies the outcome as Active Job and Sidekiq would: done or
// discarded jobs go, a hand-off goes to Sidekiq as the same job, the
// class's retry_on and ApplicationJob's Deadlocked retry reschedule it, any
// other error retries as Sidekiq does and ends in the dead jobs.
func (w *Worker) settle(ctx context.Context, job *Job, err error) error {
	var handOff *syncs.HandOff
	switch {
	case err == nil:
		return finish(ctx, w.pool, job.ID)
	case errors.Is(err, ErrDiscard):
		slog.Warn("job discarded", "job", job.ID, "class", job.Class, "err", err)
		return finish(ctx, w.pool, job.ID)
	case errors.As(err, &handOff):
		slog.Info("job handed to Rails", "class", job.Class, "args", string(job.Args), "reason", handOff.Reason)
		if enqueueErr := w.handToRails(ctx, job); enqueueErr != nil {
			return w.fail(ctx, job, enqueueErr)
		}
		return finish(ctx, w.pool, job.ID)
	}
	if runAt, retried := w.classRetry(job, err); retried {
		return retry(ctx, w.pool, job, runAt, err)
	}
	return w.fail(ctx, job, err)
}

func (w *Worker) classRetry(job *Job, err error) (time.Time, bool) {
	jobType, typeErr := jobTypeOf(job.Class)
	if typeErr != nil || jobType.RetryOn == nil {
		return time.Time{}, false
	}
	return jobType.RetryOn(job, err, time.Now())
}

// handToRails enqueues the job into Sidekiq as Rails would have, now.
func (w *Worker) handToRails(ctx context.Context, job *Job) error {
	railsJob, err := asRailsJob(job)
	if err != nil {
		return err
	}
	railsJob.RunAt = time.Time{}
	if _, err := w.router.rails.Enqueue(ctx, railsJob); err != nil {
		return fmt.Errorf("hand %s to Sidekiq: %w", job.Class, err)
	}
	return nil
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
