package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/guusli/visst/server/internal/maintenance"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// The scheduled jobs (config/schedule.yml, AutoSyncScheduler) and the
// family jobs Go's writes and syncs enqueue.
const (
	SyncAllJobClass            = "SyncAllJob"
	SyncScheduledItemsJobClass = "SyncScheduledItemsJob"
	SyncCleanerJobClass        = "SyncCleanerJob"
	DataCleanerJobClass        = "DataCleanerJob"
	DebugLogCleanupJobClass    = "DebugLogCleanupJob"
	SessionCleanerJobClass     = "SessionCleanerJob"
	AutoMatchTransfersJobClass = "AutoMatchTransfersJob"
	DataCacheClearJobClass     = "DataCacheClearJob"
)

func init() {
	for class, perform := range map[string]func(ctx context.Context, run *Run) error{
		SyncAllJobClass: func(ctx context.Context, run *Run) error {
			return run.Runner.SyncAll(ctx, run.Conn, run.Job.Timezone)
		},
		SyncScheduledItemsJobClass: func(ctx context.Context, run *Run) error {
			return run.Runner.SyncScheduledItems(ctx, run.Conn, run.Job.Timezone)
		},
		SyncCleanerJobClass: func(ctx context.Context, run *Run) error {
			return run.Runner.CleanSyncs(ctx, run.Conn, run.Job.Timezone)
		},
		DataCleanerJobClass:     maintenanceJob((*maintenance.Cleaner).DataCleaner),
		DebugLogCleanupJobClass: maintenanceJob((*maintenance.Cleaner).DebugLogCleanup),
		SessionCleanerJobClass:  maintenanceJob((*maintenance.Cleaner).SessionCleaner),
	} {
		Register(JobType{Class: class, Perform: perform, RailsArgs: noRailsArgs, FromRails: noArgs})
	}
	Register(JobType{
		Class: AutoMatchTransfersJobClass, RailsArgs: familyRailsArgs(AutoMatchTransfersJobClass), FromRails: familyFromRails,
		Perform: familyJob(func(ctx context.Context, run *Run, familyID string) error {
			return run.Runner.AutoMatchTransfers(ctx, run.Conn, familyID, run.Job.Timezone)
		}),
	})
	Register(JobType{
		Class: DataCacheClearJobClass, RailsArgs: familyRailsArgs(DataCacheClearJobClass), FromRails: familyFromRails,
		Perform: familyJob(func(ctx context.Context, run *Run, familyID string) error {
			return run.Runner.ClearDataCache(ctx, run.Conn, familyID, run.Job.Timezone)
		}),
	})
}

func noArgs([]any) (any, error) { return []any{}, nil }

func noRailsArgs(json.RawMessage) ([]any, error) { return []any{}, nil }

type maintenanceBody func(c *maintenance.Cleaner, ctx context.Context, db maintenance.DB, zone *time.Location) error

func maintenanceJob(body maintenanceBody) func(ctx context.Context, run *Run) error {
	return func(ctx context.Context, run *Run) error {
		return body(run.Maintenance, ctx, run.Conn, jobLocation(run.Job.Timezone))
	}
}

// jobLocation is the zone a job runs in (Time.zone); UTC for a name Go's
// tzdata does not have.
func jobLocation(name string) *time.Location {
	location, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return location
}

// FamilyJobArgs are the arguments of a job that takes a family.
type FamilyJobArgs struct {
	FamilyID string `json:"family_id"`
}

func familyFromRails(args []any) (any, error) {
	id, err := RecordID(args, 0, "Family")
	if err != nil {
		return nil, err
	}
	return FamilyJobArgs{FamilyID: id}, nil
}

func familyRailsArgs(class string) func(json.RawMessage) ([]any, error) {
	return func(raw json.RawMessage) ([]any, error) {
		args, err := decodeRawArgs[FamilyJobArgs](class, raw)
		if err != nil {
			return nil, err
		}
		return []any{railsjobs.Record("Family", args.FamilyID)}, nil
	}
}

// familyJob decodes the family argument; a family that is gone discards
// the job, as Active Job's DeserializationError does.
func familyJob(body func(ctx context.Context, run *Run, familyID string) error) func(ctx context.Context, run *Run) error {
	return func(ctx context.Context, run *Run) error {
		args, err := decodeArgs[FamilyJobArgs](run.Job)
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
