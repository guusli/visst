package syncs

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
)

// perform is Sync#perform.
func (l *lifecycle) perform(ctx context.Context, sync *record) error {
	familyID, err := l.familyOf(ctx, sync)
	if err != nil {
		return err
	}
	if err := l.useFamilyZone(ctx, familyID); err != nil {
		return err
	}
	if !sync.pending() {
		slog.Warn("sync is not in a valid state to start; skipping", "sync", sync.ID, "status", sync.Status)
		return nil
	}
	return l.withExecutionLock(ctx, sync, func() error {
		return l.performLocked(ctx, sync.ID)
	})
}

func (l *lifecycle) performLocked(ctx context.Context, syncID string) error {
	sync, err := loadRecord(ctx, l.s.db(), syncID)
	if err != nil {
		return err
	}
	if !sync.pending() {
		slog.Warn("sync is no longer startable after acquiring the lock; skipping", "sync", sync.ID, "status", sync.Status)
		return nil
	}
	state, err := l.loadSyncable(ctx, sync)
	if err != nil {
		return err
	}
	if !state.exists {
		return l.startDeletedSyncable(ctx, sync)
	}
	if state.scheduledForDeletion {
		return l.failBeforeStart(ctx, sync, "Syncable record is scheduled for deletion")
	}
	started, err := l.startWithCurrentWindow(ctx, sync)
	if err != nil || !started {
		if err == nil {
			slog.Warn("sync was cancelled or resolved before it could start; skipping", "sync", sync.ID)
		}
		return err
	}
	syncErr := l.performSync(ctx, sync)
	if syncErr != nil {
		if err := l.recordFailure(ctx, sync, syncErr); err != nil {
			return errors.Join(err, l.finalize(ctx, sync.ID))
		}
	}
	return l.finalize(ctx, sync.ID)
}

// startDeletedSyncable is the guard for a syncable deleted while the job
// waited, as it behaves in Rails: start! commits, then its after_commit
// (report_warnings) fails on the missing syncable, so the sync stays
// syncing and the job fails. The hand-off normally keeps such syncs in
// Rails; this is the race where the syncable goes after that check.
func (l *lifecycle) startDeletedSyncable(ctx context.Context, sync *record) error {
	err := l.s.transaction(ctx, func() error { return l.transition(ctx, sync, StatusSyncing) })
	if err != nil {
		return err
	}
	return fmt.Errorf("undefined method 'syncs' for nil")
}

// failBeforeStart is start!, fail! and update(error:) for a syncable that
// is scheduled for deletion.
func (l *lifecycle) failBeforeStart(ctx context.Context, sync *record, message string) error {
	slog.Warn("syncable is scheduled for deletion; skipping sync", "sync", sync.ID)
	for _, to := range []string{StatusSyncing, StatusFailed} {
		if err := l.s.transaction(ctx, func() error { return l.transition(ctx, sync, to) }); err != nil {
			return err
		}
		if err := l.afterTransition(ctx, sync, to); err != nil {
			return err
		}
	}
	return l.saveError(ctx, sync, message)
}

// startWithCurrentWindow is start_with_current_window!: the status and
// window read again under the row lock, then start!.
func (l *lifecycle) startWithCurrentWindow(ctx context.Context, sync *record) (bool, error) {
	started := false
	err := l.s.transaction(ctx, func() error {
		var status *string
		err := l.s.db().QueryRow(ctx, `SELECT status, window_start_date, window_end_date FROM syncs WHERE id = $1 LIMIT 1 FOR UPDATE`, sync.ID).
			Scan(&status, &sync.WindowStart, &sync.WindowEnd)
		if err != nil {
			return fmt.Errorf("lock sync %s to start: %w", sync.ID, err)
		}
		if status == nil || *status != StatusPending {
			return nil
		}
		started = true
		return l.transition(ctx, sync, StatusSyncing)
	})
	return started, err
}

// recordFailure is the rescue of Sync#perform: fail! under the row lock if
// the sync is still syncing (it may have been marked stale meanwhile), then
// update(error: e.message).
func (l *lifecycle) recordFailure(ctx context.Context, sync *record, syncErr error) error {
	slog.Error("sync failed", "sync", sync.ID, "syncable", sync.SyncableType+"#"+sync.SyncableID, "err", syncErr)
	failed := false
	err := l.s.transaction(ctx, func() error {
		current, err := lockRecord(ctx, l.s.db(), sync.ID)
		if err != nil {
			return err
		}
		*sync = *current
		if !sync.syncing() {
			return nil
		}
		failed = true
		return l.transition(ctx, sync, StatusFailed)
	})
	if err != nil {
		return err
	}
	if failed {
		if err := l.afterTransition(ctx, sync, StatusFailed); err != nil {
			return err
		}
	}
	return l.saveError(ctx, sync, RubyMessage(syncErr))
}

// performSync is syncable.perform_sync(sync).
func (l *lifecycle) performSync(ctx context.Context, sync *record) error {
	switch sync.SyncableType {
	case TypeAccount:
		return l.performAccountSync(ctx, sync)
	case TypeFamily:
		return l.performFamilySync(ctx, sync)
	case TypeEnableBankingItem:
		return l.performItemSync(ctx, sync)
	}
	return fmt.Errorf("no syncer for %s", sync.SyncableType)
}

// afterTransition runs the AASM event's after_commit callback once the
// transition has committed: complete touches the family's
// latest_sync_completed_at, mark_stale queues a requested full resync.
func (l *lifecycle) afterTransition(ctx context.Context, sync *record, to string) error {
	switch to {
	case StatusCompleted:
		familyID, err := l.familyOf(ctx, sync)
		if err != nil || familyID == "" {
			return err
		}
		return l.s.afterCommitOnce(ctx, "completed:"+sync.ID, func(ctx context.Context) error {
			return touchFamily(ctx, l.s, familyID, "latest_sync_completed_at")
		})
	case StatusStale:
		return l.s.afterCommitOnce(ctx, "stale:"+sync.ID, func(ctx context.Context) error {
			l.queueFullResync(ctx, sync)
			return nil
		})
	}
	return nil
}
