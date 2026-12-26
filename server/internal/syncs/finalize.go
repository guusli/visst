package syncs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

// finalize is Sync#finalize_if_all_children_finalized: under the sync's row
// lock, once no child is pending or syncing, a syncing sync resolves (stale
// when cancellation was requested, failed when a child failed, else
// completed) and post-sync runs unless it is stale. Then the parent.
func (l *lifecycle) finalize(ctx context.Context, syncID string) error {
	var parentID *string
	var resolved *record
	var to string
	err := l.s.transaction(ctx, func() error {
		sync, err := lockRecord(ctx, l.s.db(), syncID)
		if err != nil {
			return err
		}
		parentID = sync.ParentID
		children, err := loadChildren(ctx, l.s.db(), sync.ID)
		if err != nil {
			return err
		}
		if !allFinalized(children) {
			parentID = nil
			return nil
		}
		if sync.syncing() {
			to = resolution(sync, children)
			if err := l.transition(ctx, sync, to); err != nil {
				return err
			}
			if err := l.afterTransition(ctx, sync, to); err != nil {
				return err
			}
			resolved = sync
		}
		if !sync.stale() {
			l.performPostSync(ctx, sync)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if resolved != nil {
		slog.Info("sync finalized", "sync", resolved.ID, "status", to)
	}
	if parentID == nil {
		return nil
	}
	return l.finalize(ctx, *parentID)
}

func allFinalized(children []*record) bool {
	for _, child := range children {
		if child.pending() || child.syncing() {
			return false
		}
	}
	return true
}

func resolution(sync *record, children []*record) string {
	if sync.CancelRequestedAt.Valid {
		return StatusStale
	}
	for _, child := range children {
		if child.Status == StatusFailed {
			return StatusFailed
		}
	}
	return StatusCompleted
}

// performPostSync is Sync#perform_post_sync: the syncer's post-sync, then
// the sync-complete broadcast (Turbo Streams for the Rails UI, not sent
// from Go), errors logged; a requested full resync is queued in any case.
func (l *lifecycle) performPostSync(ctx context.Context, sync *record) {
	slog.Info("performing post-sync", "sync", sync.ID, "syncable", sync.SyncableType+"#"+sync.SyncableID)
	if err := l.postSync(ctx, sync); err != nil {
		slog.Error("post-sync failed", "sync", sync.ID, "syncable", sync.SyncableType+"#"+sync.SyncableID, "err", err)
	}
	l.queueFullResync(ctx, sync)
}

func (l *lifecycle) postSync(ctx context.Context, sync *record) error {
	switch sync.SyncableType {
	case TypeAccount:
		return l.accountPostSync(ctx, sync)
	case TypeFamily:
		return l.familyPostSync(ctx, sync.SyncableID)
	case TypeEnableBankingItem:
		return l.itemPostSync(ctx, sync)
	}
	return fmt.Errorf("no post-sync for %s", sync.SyncableType)
}

// queueFullResync is Sync#queue_full_resync: a full resync requested while
// the sync ran is passed to a running sync of the syncable, or queued.
// Errors are logged, as Rails logs them.
func (l *lifecycle) queueFullResync(ctx context.Context, sync *record) {
	if err := l.queueFullResyncOrFail(ctx, sync); err != nil {
		slog.Error("queue full resync", "sync", sync.ID, "syncable", sync.SyncableType+"#"+sync.SyncableID, "err", err)
	}
}

func (l *lifecycle) queueFullResyncOrFail(ctx context.Context, sync *record) error {
	var requested bool
	err := l.s.db().QueryRow(ctx, `SELECT full_resync_requested FROM syncs WHERE id = $1 LIMIT 1`, sync.ID).Scan(&requested)
	if err != nil {
		return fmt.Errorf("read full resync request: %w", err)
	}
	if !requested {
		return nil
	}
	passed, err := l.passFullResyncToRunningSync(ctx, sync)
	if err != nil {
		return err
	}
	if !passed {
		target, err := l.targetOf(ctx, sync)
		if err != nil {
			return err
		}
		if _, err := l.syncLater(ctx, target, syncRequest{}); err != nil {
			return err
		}
	}
	if _, err := l.s.db().Exec(ctx, `UPDATE syncs SET full_resync_requested = false WHERE id = $1`, sync.ID); err != nil {
		return fmt.Errorf("clear full resync request: %w", err)
	}
	return nil
}

// passFullResyncToRunningSync is syncable.syncs.visible.where(status:
// "syncing").first&.request_full_resync_while_running.
func (l *lifecycle) passFullResyncToRunningSync(ctx context.Context, sync *record) (bool, error) {
	var runningID string
	err := l.s.db().QueryRow(ctx, `SELECT id FROM syncs
		WHERE syncable_type = $1 AND syncable_id = $2 AND status IN ('pending', 'syncing')
		  AND created_at > $3 AND cancel_requested_at IS NULL AND status = 'syncing'
		LIMIT 1`, sync.SyncableType, sync.SyncableID, ts(l.s.now().Add(-visibleFor))).Scan(&runningID)
	if err != nil {
		if isNoRows(err) {
			return false, nil
		}
		return false, fmt.Errorf("find running sync: %w", err)
	}
	return l.requestFullResyncWhileRunning(ctx, runningID)
}

// requestFullResyncWhileRunning is Sync#request_full_resync_while_running.
func (l *lifecycle) requestFullResyncWhileRunning(ctx context.Context, syncID string) (bool, error) {
	flagged := false
	err := l.s.transaction(ctx, func() error {
		var id string
		err := l.s.db().QueryRow(ctx, `SELECT id FROM syncs WHERE id = $1 AND status = 'syncing' LIMIT 1 FOR UPDATE SKIP LOCKED`, syncID).Scan(&id)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("lock running sync: %w", err)
		}
		if _, err := l.s.db().Exec(ctx, `UPDATE syncs SET full_resync_requested = true WHERE id = $1`, syncID); err != nil {
			return fmt.Errorf("flag running sync: %w", err)
		}
		flagged = true
		return nil
	})
	return flagged, err
}

var errNoSyncable = errors.New("the syncable no longer exists")
