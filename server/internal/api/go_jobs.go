package api

import (
	"context"
	"strings"
	"time"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// SyncJobs is Go's own job queue (GO_JOBS=1): it runs the jobs the writes
// enqueue whose class it runs, or hands each one to Rails' Sidekiq when Go
// cannot run it.
type SyncJobs interface {
	// Enqueue is perform_later of any class: Go's queue or Sidekiq.
	Enqueue(ctx context.Context, job railsjobs.Job) (railsjobs.Enqueued, error)
	EnqueueSyncJob(ctx context.Context, syncID, timezone string) error
	EnqueueEntryScheduledSyncJob(ctx context.Context, entryID, accountID string, runAt time.Time, timezone string) error
}

// FamilyZone is family.resolved_time_zone for the job runner: the zone,
// the name jobs enqueued in it carry, and whether ActiveSupport knows it.
func FamilyZone(timezone *string) syncs.Zone {
	known := railsKnowsTimeZone(timezone) || tzinfoKnows(timezone)
	name := "UTC"
	if timezone != nil && !rubyBlank(*timezone) {
		name = *timezone
	}
	if !known {
		return syncs.Zone{Location: time.UTC, Name: "UTC", Known: false}
	}
	return syncs.Zone{Location: familyLocation(timezone), Name: name, Known: true}
}

// tzinfoKnows is whether ActiveSupport::TimeZone[name] finds an IANA zone
// outside its own mapping (it asks TZInfo for any identifier). "Local" is
// Go's, not TZInfo's.
func tzinfoKnows(timezone *string) bool {
	if timezone == nil || *timezone == "Local" || strings.TrimSpace(*timezone) != *timezone {
		return false
	}
	_, err := time.LoadLocation(*timezone)
	return err == nil
}

// BrandFetch is Setting.brand_fetch_client_id and brand_fetch_logo_size,
// for the job runner's logo backfill.
func (s *Server) BrandFetch(ctx context.Context) (string, int, error) {
	settings, err := s.loadBrandfetch(ctx)
	if err != nil {
		return "", 0, err
	}
	return settings.clientID, settings.size, nil
}
