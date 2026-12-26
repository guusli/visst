package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

const (
	// Sync::JOINABLE_ATTEMPT_WINDOW and JOINABLE_MAX_AGE.
	syncJoinableAttemptWindow = 5 * time.Minute
	syncJoinableMaxAge        = 23 * time.Hour
)

// syncable names a record that includes Syncable, and the family whose
// latest_sync_activity_at its syncs touch.
type syncable struct {
	Type     string
	ID       string
	FamilyID string
}

func accountSyncable(accountID, familyID string) syncable {
	return syncable{Type: "Account", ID: accountID, FamilyID: familyID}
}

// syncLater is Syncable#sync_later without a parent or an end date, inside
// the caller's transaction: it joins a joinable sync (Sync#take_request:
// widening a pending one's window, flagging a running one that does not
// cover the request for a full resync), or creates a new sync. It returns
// the id of a new sync, whose SyncJob is to be enqueued once the
// transaction commits (enqueueSyncJobs).
func syncLater(ctx context.Context, q *store.Queries, target syncable, windowStart *Date, now time.Time) (string, error) {
	if err := lockSyncable(ctx, q, target); err != nil {
		return "", err
	}
	taken, err := joinSync(ctx, q, target, windowStart, now)
	if err != nil || taken {
		return "", err
	}
	id, err := q.InsertSync(ctx, store.InsertSyncParams{
		SyncableType: target.Type, SyncableID: target.ID, WindowStartDate: optionalPgDate(windowStart), Now: pgTimestamp(now),
	})
	if err != nil {
		return "", fmt.Errorf("create sync of %s %s: %w", target.Type, target.ID, err)
	}
	if err := touchFamilySyncActivity(ctx, q, target, now); err != nil {
		return "", err
	}
	return id, nil
}

// syncAccountFrom is Entry.sync_account_from: a running sync of the account
// is asked for a full resync once it finishes, otherwise the account syncs
// from windowStart (everything when nil).
func syncAccountFrom(ctx context.Context, q *store.Queries, target syncable, windowStart *Date, now time.Time) (string, error) {
	flagged, err := flagRunningSync(ctx, q, target, now)
	if err != nil || flagged {
		return "", err
	}
	return syncLater(ctx, q, target, windowStart, now)
}

// flagRunningSync is the running.with_lock { running.syncing? &&
// running.update!(full_resync_requested: true) } of Entry.sync_account_from.
// The update runs the sync's after_commit, which touches the family, even
// when the flag was set already.
func flagRunningSync(ctx context.Context, q *store.Queries, target syncable, now time.Time) (bool, error) {
	id, err := q.FindRunningAccountSync(ctx, store.FindRunningAccountSyncParams{
		AccountID: target.ID, VisibleAfter: pgTimestamp(now.Add(-syncVisibleFor)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find running sync: %w", err)
	}
	running, err := q.LockSyncForFlag(ctx, id)
	if err != nil {
		return false, fmt.Errorf("lock running sync: %w", err)
	}
	if deref(running.Status) != "syncing" {
		return false, nil
	}
	if !running.FullResyncRequested {
		if err := q.RequestFullResync(ctx, store.RequestFullResyncParams{ID: id, Now: pgTimestamp(now)}); err != nil {
			return false, fmt.Errorf("flag running sync: %w", err)
		}
	}
	return true, touchFamilySyncActivity(ctx, q, target, now)
}

func lockSyncable(ctx context.Context, q *store.Queries, target syncable) error {
	var err error
	switch target.Type {
	case "Account":
		_, err = q.LockAccountForWrite(ctx, target.ID)
	case "EnableBankingItem":
		_, err = q.LockEnableBankingItem(ctx, target.ID)
	case "Family":
		err = q.LockFamily(ctx, target.ID)
	default:
		return fmt.Errorf("lock syncable %s: not ported", target.Type)
	}
	if err != nil {
		return fmt.Errorf("lock %s %s: %w", target.Type, target.ID, err)
	}
	return nil
}

// joinSync is the Sync.joinable lookup and Sync#take_request.
func joinSync(ctx context.Context, q *store.Queries, target syncable, windowStart *Date, now time.Time) (bool, error) {
	id, err := q.FindJoinableSync(ctx, store.FindJoinableSyncParams{
		SyncableType:   target.Type,
		SyncableID:     target.ID,
		VisibleAfter:   pgTimestamp(now.Add(-syncVisibleFor)),
		AttemptedAfter: pgTimestamp(now.Add(-syncJoinableAttemptWindow)),
		CreatedAfter:   pgTimestamp(now.Add(-syncJoinableMaxAge)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find joinable sync: %w", err)
	}
	claimed, err := q.ClaimSync(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("claim sync: %w", err)
	}
	if deref(claimed.Status) == "pending" {
		return true, expandSyncWindow(ctx, q, target, claimed, windowStart, now)
	}
	if !windowCovers(claimed, windowStart) {
		if err := q.RequestFullResyncColumns(ctx, id); err != nil {
			return false, fmt.Errorf("flag sync for a full resync: %w", err)
		}
	}
	return true, nil
}

// expandSyncWindow is Sync#expand_window_if_needed for a request without an
// end date. Its update runs the sync's after_commit, which touches the
// family, even when nothing changed; a sync already covering everything is
// not updated at all.
func expandSyncWindow(ctx context.Context, q *store.Queries, target syncable, sync store.ClaimSyncRow, windowStart *Date, now time.Time) error {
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
		err := q.SetSyncWindow(ctx, store.SetSyncWindowParams{ID: sync.ID, WindowStartDate: start, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("widen sync window: %w", err)
		}
	}
	return touchFamilySyncActivity(ctx, q, target, now)
}

// Sync#window_covers? for a request without an end date.
func windowCovers(sync store.ClaimSyncRow, windowStart *Date) bool {
	startsInside := !sync.WindowStartDate.Valid || (windowStart != nil && !windowStart.Before(sync.WindowStartDate.Time))
	return startsInside && !sync.WindowEndDate.Valid
}

// touchFamilySyncActivity is Sync's after_commit
// update_family_sync_timestamp, for a sync saved in this transaction.
func touchFamilySyncActivity(ctx context.Context, q *store.Queries, target syncable, now time.Time) error {
	if err := q.TouchFamilySyncActivity(ctx, store.TouchFamilySyncActivityParams{ID: target.FamilyID, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("touch family sync activity: %w", err)
	}
	return nil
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

// enqueueSyncJobs is SyncJob.perform_later for each sync a committed write
// created.
func (s *Server) enqueueSyncJobs(ctx context.Context, current *Current, syncIDs []string) error {
	for _, id := range syncIDs {
		if id == "" {
			continue
		}
		if s.config.SyncJobs != nil {
			if err := s.config.SyncJobs.EnqueueSyncJob(ctx, id, jobTimezone(current)); err != nil {
				return fmt.Errorf("enqueue SyncJob for sync %s: %w", id, err)
			}
			continue
		}
		if err := s.enqueueJob(ctx, current, "SyncJob", railsjobs.Record("Sync", id)); err != nil {
			return fmt.Errorf("enqueue SyncJob for sync %s: %w", id, err)
		}
	}
	return nil
}

// enqueueJob is perform_later of a job class with its queue_as.
func (s *Server) enqueueJob(ctx context.Context, current *Current, class string, args ...any) error {
	return s.enqueue(ctx, current, railsjobs.Job{Class: class, Args: args})
}

// enqueue is perform_later from a request in the family's time zone; the
// queue is the class's queue_as unless the job names one.
func (s *Server) enqueue(ctx context.Context, current *Current, job railsjobs.Job) error {
	if job.Queue == "" {
		queue, ok := railsjobs.QueueFor(job.Class)
		if !ok {
			return fmt.Errorf("no queue known for %s", job.Class)
		}
		job.Queue = queue
	}
	job.Timezone = jobTimezone(current)
	if _, err := s.enqueueJobAnywhere(ctx, job); err != nil {
		return fmt.Errorf("enqueue %s: %w", job.Class, err)
	}
	return nil
}

// enqueueJobAnywhere is perform_later: on Go's queue for the classes it
// runs when GO_JOBS is on, else into Sidekiq.
func (s *Server) enqueueJobAnywhere(ctx context.Context, job railsjobs.Job) (railsjobs.Enqueued, error) {
	if s.config.SyncJobs != nil {
		return s.config.SyncJobs.Enqueue(ctx, job)
	}
	return s.jobs.Enqueue(ctx, job)
}

// inTx runs work in one transaction, as Rails runs a write.
func (s *Server) inTx(ctx context.Context, work func(q *store.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.Error("rollback", "err", err)
		}
	}()
	if err := work(s.queries.WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
