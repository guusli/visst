package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/guusli/visst/server/internal/jobs"
	"github.com/guusli/visst/server/internal/maintenance"
	"github.com/guusli/visst/server/internal/syncs"
)

func init() {
	for class, perform := range map[string]func(ctx context.Context, run *Run) error{
		jobs.SyncAll: func(ctx context.Context, run *Run) error {
			return run.Runner.SyncAll(ctx, run.Conn, run.Job.Timezone)
		},
		jobs.SyncScheduledItems: func(ctx context.Context, run *Run) error {
			return run.Runner.SyncScheduledItems(ctx, run.Conn, run.Job.Timezone)
		},
		jobs.CleanSyncs: func(ctx context.Context, run *Run) error {
			return run.Runner.CleanSyncs(ctx, run.Conn, run.Job.Timezone)
		},
		jobs.CleanData:     maintenanceJob((*maintenance.Cleaner).DataCleaner),
		jobs.CleanDebugLog: maintenanceJob((*maintenance.Cleaner).DebugLogCleanup),
		jobs.CleanSessions: maintenanceJob((*maintenance.Cleaner).SessionCleaner),
	} {
		Register(JobType{Class: class, Perform: perform})
	}
	Register(JobType{
		Class: jobs.AutoMatchTransfers,
		Perform: familyJob(func(ctx context.Context, run *Run, familyID string) error {
			return run.Runner.AutoMatchTransfers(ctx, run.Conn, familyID, run.Job.Timezone)
		}),
	})
	Register(JobType{
		Class: jobs.ClearDataCache,
		Perform: familyJob(func(ctx context.Context, run *Run, familyID string) error {
			return run.Runner.ClearDataCache(ctx, run.Conn, familyID, run.Job.Timezone)
		}),
	})
}

type maintenanceBody func(c *maintenance.Cleaner, ctx context.Context, db maintenance.DB, zone *time.Location) error

func maintenanceJob(body maintenanceBody) func(ctx context.Context, run *Run) error {
	return func(ctx context.Context, run *Run) error {
		return body(run.Maintenance, ctx, run.Conn, jobLocation(run.Job.Timezone))
	}
}

// familyJob decodes the family argument; a family that is gone discards
// the job.
func familyJob(body func(ctx context.Context, run *Run, familyID string) error) func(ctx context.Context, run *Run) error {
	return func(ctx context.Context, run *Run) error {
		args, err := decodeArgs[jobs.FamilyArgs](run.Job)
		if err != nil {
			return err
		}
		err = body(ctx, run, args.FamilyID)
		if errors.Is(err, syncs.ErrRecordNotFound) {
			return fmt.Errorf("%w: %w", ErrDiscard, err)
		}
		return err
	}
}
