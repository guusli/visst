package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

func init() {
	Register(JobType{Class: SyncJobClass, Perform: performSyncJob, RailsArgs: syncJobRailsArgs, RetryOn: retryOnConcurrentSync})
	Register(JobType{Class: EntryScheduledSyncJobClass, Perform: performEntryScheduledSyncJob, RailsArgs: entryScheduledSyncJobRailsArgs})
}

func performSyncJob(ctx context.Context, run *Run) error {
	args, err := decodeArgs[SyncJobArgs](run.Job)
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

func syncJobRailsArgs(raw json.RawMessage) ([]any, error) {
	args, err := decodeRawArgs[SyncJobArgs](SyncJobClass, raw)
	if err != nil {
		return nil, err
	}
	return []any{railsjobs.Record("Sync", args.SyncID)}, nil
}

// retryOnConcurrentSync is SyncJob's retry_on Sync::ConcurrentSyncError,
// wait: 30.seconds, attempts: :unlimited.
func retryOnConcurrentSync(job *Job, err error, now time.Time) (time.Time, bool) {
	if !errors.Is(err, syncs.ErrConcurrentSync) {
		return time.Time{}, false
	}
	runAt, _ := retryOn(job, concurrentSyncKey, concurrentSyncWait, 0, now)
	return runAt, true
}

func performEntryScheduledSyncJob(ctx context.Context, run *Run) error {
	args, err := decodeArgs[EntryScheduledSyncJobArgs](run.Job)
	if err != nil {
		return err
	}
	return run.Runner.PerformEntryScheduledSyncJob(ctx, run.Conn, syncs.EntryScheduledSyncJob{
		EntryID: args.EntryID, AccountID: args.AccountID, Timezone: run.Job.Timezone,
	})
}

func entryScheduledSyncJobRailsArgs(raw json.RawMessage) ([]any, error) {
	args, err := decodeRawArgs[EntryScheduledSyncJobArgs](EntryScheduledSyncJobClass, raw)
	if err != nil {
		return nil, err
	}
	var accountID any
	if args.AccountID != nil {
		accountID = *args.AccountID
	}
	return []any{args.EntryID, accountID}, nil
}
