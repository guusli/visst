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

// syncLater is Syncable#sync_later without a parent or a window, inside the
// caller's transaction: it joins a joinable sync, widening a pending one's
// window to everything or flagging a running one for a full resync, or
// creates a new sync. It returns the id of a new sync, for which SyncJob
// is to be enqueued once the transaction commits.
func syncLater(ctx context.Context, q *store.Queries, target syncable, now time.Time) (string, error) {
	if err := lockSyncable(ctx, q, target); err != nil {
		return "", err
	}
	taken, err := joinSync(ctx, q, target, now)
	if err != nil || taken {
		return "", err
	}
	id, err := q.InsertSync(ctx, store.InsertSyncParams{
		SyncableType: target.Type, SyncableID: target.ID, Now: pgTimestamp(now),
	})
	if err != nil {
		return "", fmt.Errorf("create sync: %w", err)
	}
	if err := touchFamilySyncActivity(ctx, q, target, now); err != nil {
		return "", err
	}
	return id, nil
}

func lockSyncable(ctx context.Context, q *store.Queries, target syncable) error {
	var err error
	switch target.Type {
	case "Account":
		_, err = q.LockAccountForWrite(ctx, target.ID)
	case "EnableBankingItem":
		_, err = q.LockEnableBankingItem(ctx, target.ID)
	default:
		return fmt.Errorf("lock syncable %s: not ported", target.Type)
	}
	if err != nil {
		return fmt.Errorf("lock %s %s: %w", target.Type, target.ID, err)
	}
	return nil
}

// joinSync is the Sync.joinable lookup and Sync#take_request.
func joinSync(ctx context.Context, q *store.Queries, target syncable, now time.Time) (bool, error) {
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
	hasWindow := claimed.WindowStartDate.Valid || claimed.WindowEndDate.Valid
	if !hasWindow {
		return true, nil
	}
	if deref(claimed.Status) == "pending" {
		return true, widenSyncWindow(ctx, q, target, id, now)
	}
	if err := q.RequestFullResyncColumns(ctx, id); err != nil {
		return false, fmt.Errorf("flag sync for a full resync: %w", err)
	}
	return true, nil
}

// widenSyncWindow is Sync#expand_window_if_needed for a request without a
// window: the pending sync then covers everything.
func widenSyncWindow(ctx context.Context, q *store.Queries, target syncable, id string, now time.Time) error {
	err := q.SetSyncWindow(ctx, store.SetSyncWindowParams{
		ID: id, WindowStartDate: pgtype.Date{}, WindowEndDate: pgtype.Date{}, Now: pgTimestamp(now),
	})
	if err != nil {
		return fmt.Errorf("widen sync window: %w", err)
	}
	return touchFamilySyncActivity(ctx, q, target, now)
}

// touchFamilySyncActivity is Sync's after_commit
// update_family_sync_timestamp, for a sync saved in this transaction.
func touchFamilySyncActivity(ctx context.Context, q *store.Queries, target syncable, now time.Time) error {
	if err := q.TouchFamilySyncActivity(ctx, store.TouchFamilySyncActivityParams{ID: target.FamilyID, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("touch family sync activity: %w", err)
	}
	return nil
}

// enqueueSyncJobs is SyncJob.perform_later for each sync a committed write
// created.
func (s *Server) enqueueSyncJobs(ctx context.Context, current *Current, syncIDs []string) error {
	for _, id := range syncIDs {
		if id == "" {
			continue
		}
		err := s.enqueueJob(ctx, current, "SyncJob", railsjobs.Record("Sync", id))
		if err != nil {
			return fmt.Errorf("enqueue SyncJob for sync %s: %w", id, err)
		}
	}
	return nil
}

// enqueueJob is perform_later of a job class with its queue_as, from a
// request in the family's time zone.
func (s *Server) enqueueJob(ctx context.Context, current *Current, class string, args ...any) error {
	queue, ok := railsjobs.QueueFor(class)
	if !ok {
		return fmt.Errorf("no queue known for %s", class)
	}
	_, err := s.jobs.Enqueue(ctx, railsjobs.Job{Class: class, Queue: queue, Args: args, Timezone: jobTimezone(current)})
	return err
}

// inTx runs fn in one transaction, as Rails runs a write.
func (s *Server) inTx(ctx context.Context, fn func(q *store.Queries) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil && !errors.Is(err, pgx.ErrTxClosed) {
			slog.Error("rollback", "err", err)
		}
	}()
	if err := fn(s.queries.WithTx(tx)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}
