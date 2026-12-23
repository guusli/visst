package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

const (
	syncJoinableAttemptAfter = 5 * time.Minute
	syncJoinableMaxAge       = 23 * time.Hour
)

// accountSyncs queues the account syncs a write asks for once it has
// committed, in the order Rails runs them, and enqueues their jobs.
type accountSyncs struct {
	server  *Server
	current *Current
}

// syncFrom is Entry.sync_account_from: a running sync is asked for a full
// resync once it finishes, otherwise the account syncs from windowStart.
func (a accountSyncs) syncFrom(ctx context.Context, accountID string, windowStart *Date) error {
	flagged, err := a.flagRunningSync(ctx, accountID)
	if err != nil || flagged {
		return err
	}
	return a.syncLater(ctx, accountID, windowStart)
}

func (a accountSyncs) flagRunningSync(ctx context.Context, accountID string) (bool, error) {
	now := time.Now()
	running, err := a.server.queries.RunningAccountSync(ctx, store.RunningAccountSyncParams{
		AccountID: accountID, VisibleSince: pgTimestamp(now.Add(-syncVisibleFor)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("running sync of account %s: %w", accountID, err)
	}
	flagged := false
	err = pgx.BeginFunc(ctx, a.server.pool, func(tx pgx.Tx) error {
		queries := a.server.queries.WithTx(tx)
		status, err := queries.LockSyncStatus(ctx, running)
		if err != nil {
			return fmt.Errorf("lock sync %s: %w", running, err)
		}
		if deref(status.Status) != "syncing" {
			return nil
		}
		flagged = true
		if !status.FullResyncRequested {
			if err := queries.RequestFullResync(ctx, store.RequestFullResyncParams{ID: running, Now: pgTimestamp(time.Now())}); err != nil {
				return fmt.Errorf("flag sync %s: %w", running, err)
			}
		}
		return a.touchFamily(ctx, queries)
	})
	return flagged, err
}

// syncLater is Syncable#sync_later for an account: a joinable sync takes the
// request, or a new sync is created and its SyncJob enqueued.
func (a accountSyncs) syncLater(ctx context.Context, accountID string, windowStart *Date) error {
	var createdID string
	err := pgx.BeginFunc(ctx, a.server.pool, func(tx pgx.Tx) error {
		queries := a.server.queries.WithTx(tx)
		if err := queries.LockAccount(ctx, accountID); err != nil {
			return fmt.Errorf("lock account %s: %w", accountID, err)
		}
		taken, err := a.joinSync(ctx, queries, accountID, windowStart)
		if err != nil || taken {
			return err
		}
		now := time.Now()
		createdID, err = queries.InsertAccountSync(ctx, store.InsertAccountSyncParams{
			AccountID: accountID, WindowStartDate: optionalPgDate(windowStart), Now: pgTimestamp(now),
		})
		if err != nil {
			return fmt.Errorf("create sync of account %s: %w", accountID, err)
		}
		return a.touchFamily(ctx, queries)
	})
	if err != nil || createdID == "" {
		return err
	}
	return a.enqueue(ctx, railsjobs.Job{Class: "SyncJob", Queue: "high_priority", Args: []any{railsjobs.Record("Sync", createdID)}})
}

// joinSync finds the sync Syncable#sync_later joins and lets it take the
// request (Sync#take_request).
func (a accountSyncs) joinSync(ctx context.Context, queries *store.Queries, accountID string, windowStart *Date) (bool, error) {
	syncID, err := a.joinableSync(ctx, queries, accountID)
	if err != nil || syncID == "" {
		return false, err
	}
	sync, err := queries.TakeSyncRequest(ctx, syncID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("take request on sync %s: %w", syncID, err)
	}
	if deref(sync.Status) == "pending" {
		return true, a.expandWindow(ctx, queries, syncID, sync, windowStart)
	}
	if !windowCovers(sync, windowStart) {
		if err := queries.RequestFullResyncColumns(ctx, syncID); err != nil {
			return false, fmt.Errorf("flag sync %s: %w", syncID, err)
		}
	}
	return true, nil
}

func (a accountSyncs) joinableSync(ctx context.Context, queries *store.Queries, accountID string) (string, error) {
	now := time.Now()
	params := store.JoinableAccountSyncParams{
		AccountID:      accountID,
		VisibleSince:   pgTimestamp(now.Add(-syncVisibleFor)),
		AttemptedSince: pgTimestamp(now.Add(-syncJoinableAttemptAfter)),
		MaxAgeSince:    pgTimestamp(now.Add(-syncJoinableMaxAge)),
		WithoutParent:  true,
	}
	for _, visibleOnly := range []bool{false, true} {
		params.WithoutParent, params.VisibleOnly = !visibleOnly, visibleOnly
		id, err := queries.JoinableAccountSync(ctx, params)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("joinable sync of account %s: %w", accountID, err)
		}
		return id, nil
	}
	return "", nil
}

// expandWindow is Sync#expand_window_if_needed. Its update runs the
// sync's after_commit, which touches the family, even when nothing changed.
func (a accountSyncs) expandWindow(ctx context.Context, queries *store.Queries, syncID string, sync store.TakeSyncRequestRow, windowStart *Date) error {
	if !sync.WindowStartDate.Valid && !sync.WindowEndDate.Valid {
		return nil
	}
	start := pgtype.Date{}
	if sync.WindowStartDate.Valid && windowStart != nil {
		start = sync.WindowStartDate
		if windowStart.Before(sync.WindowStartDate.Time) {
			start = windowStart.pg()
		}
	}
	if !samePgDate(start, sync.WindowStartDate) || sync.WindowEndDate.Valid {
		err := queries.SetSyncWindow(ctx, store.SetSyncWindowParams{ID: syncID, WindowStartDate: start, Now: pgTimestamp(time.Now())})
		if err != nil {
			return fmt.Errorf("widen sync %s: %w", syncID, err)
		}
	}
	return a.touchFamily(ctx, queries)
}

// Sync#window_covers? for a request without an end date.
func windowCovers(sync store.TakeSyncRequestRow, windowStart *Date) bool {
	startsInside := !sync.WindowStartDate.Valid || (windowStart != nil && !windowStart.Before(sync.WindowStartDate.Time))
	return startsInside && !sync.WindowEndDate.Valid
}

// Sync#update_family_sync_timestamp
func (a accountSyncs) touchFamily(ctx context.Context, queries *store.Queries) error {
	err := queries.TouchFamilySyncActivity(ctx, store.TouchFamilySyncActivityParams{ID: a.current.Family.ID, Now: pgTimestamp(time.Now())})
	if err != nil {
		return fmt.Errorf("touch family sync activity: %w", err)
	}
	return nil
}

// scheduleEntrySync is EntryScheduledSyncJob.schedule_for: an entry dated
// after today in the family's zone syncs its account a few minutes into
// that day.
func (a accountSyncs) scheduleEntrySync(ctx context.Context, entryID, accountID string, date Date) error {
	location := a.current.Location
	if !date.After(today(location).Time) {
		return nil
	}
	runAt := time.Date(date.Year(), date.Month(), date.Day(), 0, 5, 0, 0, location)
	return a.enqueue(ctx, railsjobs.Job{
		Class: "EntryScheduledSyncJob", Queue: "low_priority", Args: []any{entryID, accountID}, RunAt: runAt,
	})
}

func (a accountSyncs) enqueue(ctx context.Context, job railsjobs.Job) error {
	job.Timezone = familyZoneName(a.current.Family.Timezone)
	if _, err := a.server.jobs.Enqueue(ctx, job); err != nil {
		return fmt.Errorf("enqueue %s: %w", job.Class, err)
	}
	return nil
}

// Time.zone.name inside Localize#switch_timezone: the family's zone as
// stored when Rails knows it, else the app's UTC.
func familyZoneName(timezone *string) string {
	if timezone == nil || *timezone == "" || (familyLocation(timezone) == time.UTC && *timezone != "UTC") {
		return "UTC"
	}
	return *timezone
}

func samePgDate(a, b pgtype.Date) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Time.Format(time.DateOnly) == b.Time.Format(time.DateOnly))
}

func optionalPgDate(date *Date) pgtype.Date {
	if date == nil {
		return pgtype.Date{}
	}
	return date.pg()
}
