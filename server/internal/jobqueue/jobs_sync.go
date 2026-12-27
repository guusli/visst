package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/guusli/visst/server/internal/jobs"
	"github.com/guusli/visst/server/internal/syncs"
)

func init() {
	Register(JobType{Class: jobs.Sync, Perform: performSync, RetryOn: retryOnConcurrentSync})
	Register(JobType{Class: jobs.EntryScheduledSync, Perform: performEntryScheduledSync})
}

func performSync(ctx context.Context, run *Run) error {
	args, err := decodeArgs[jobs.SyncArgs](run.Job)
	if err != nil {
		return err
	}
	err = run.Runner.PerformSyncJob(ctx, run.Conn, syncs.SyncJob{
		SyncID: args.SyncID, Executions: run.Job.Executions + 1, Timezone: run.Job.Timezone,
	})
	if errors.Is(err, syncs.ErrSyncNotFound) {
		return fmt.Errorf("%w: %w", ErrDiscard, err)
	}
	return err
}

// retryOnConcurrentSync waits for the other sync of the same thing, however
// long it takes.
func retryOnConcurrentSync(job *Job, err error, now time.Time) (time.Time, bool) {
	if !errors.Is(err, syncs.ErrConcurrentSync) {
		return time.Time{}, false
	}
	runAt, _ := retryOn(job, concurrentSyncKey, concurrentSyncWait, 0, now)
	return runAt, true
}

func performEntryScheduledSync(ctx context.Context, run *Run) error {
	args, err := decodeArgs[jobs.EntryScheduledSyncArgs](run.Job)
	if err != nil {
		return err
	}
	return run.Runner.PerformEntryScheduledSyncJob(ctx, run.Conn, syncs.EntryScheduledSyncJob{
		EntryID: args.EntryID, AccountID: args.AccountID, Timezone: run.Job.Timezone,
	})
}
