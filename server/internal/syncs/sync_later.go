package syncs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const (
	// Sync::VISIBLE_FOR, JOINABLE_ATTEMPT_WINDOW and JOINABLE_MAX_AGE.
	visibleFor              = 5 * time.Minute
	joinableAttemptWindow   = 5 * time.Minute
	joinableMaxAge          = 23 * time.Hour
	syncJobTimezoneFallback = "UTC"
)

// target is a syncable.
type target struct {
	Type string
	ID   string
}

func (l *lifecycle) targetOf(ctx context.Context, sync *record) (target, error) {
	state, err := l.loadSyncable(ctx, sync)
	if err != nil {
		return target{}, err
	}
	if !state.exists {
		return target{}, errNoSyncable
	}
	return target{Type: sync.SyncableType, ID: sync.SyncableID}, nil
}

// syncRequest is sync_later's keyword arguments.
type syncRequest struct {
	ParentID    *string
	WindowStart pgtype.Date
	WindowEnd   pgtype.Date
}

// syncLater is Syncable#sync_later: under the syncable's row lock, a
// joinable sync takes the request (Sync#take_request), preferring one with
// the same parent, or a new sync is created and its SyncJob enqueued once
// the transaction commits. It returns the sync's id.
func (l *lifecycle) syncLater(ctx context.Context, t target, request syncRequest) (string, error) {
	var syncID string
	err := l.s.transaction(ctx, func() error {
		if err := l.lockSyncable(ctx, t); err != nil {
			return err
		}
		joined, err := l.joinSync(ctx, t, request)
		if err != nil {
			return err
		}
		if joined != "" {
			syncID = joined
			return nil
		}
		syncID, err = l.createSync(ctx, t, request)
		return err
	})
	return syncID, err
}

func (l *lifecycle) lockSyncable(ctx context.Context, t target) error {
	var table string
	switch t.Type {
	case TypeAccount:
		table = "accounts"
	case TypeFamily:
		table = "families"
	case TypeEnableBankingItem:
		table = "enable_banking_items"
	default:
		return fmt.Errorf("lock syncable %s: not ported", t.Type)
	}
	var id string
	err := l.s.db().QueryRow(ctx, `SELECT id FROM `+table+` WHERE id = $1 LIMIT 1 FOR UPDATE`, t.ID).Scan(&id)
	if err != nil {
		return fmt.Errorf("lock %s %s: %w", t.Type, t.ID, err)
	}
	return nil
}

// joinSync is the joinable lookup and Sync#take_request; it returns the
// id of the sync that took the request, or "".
func (l *lifecycle) joinSync(ctx context.Context, t target, request syncRequest) (string, error) {
	now := l.s.now()
	var id string
	err := l.s.db().QueryRow(ctx, `
		SELECT id FROM syncs
		WHERE syncable_type = $1 AND syncable_id = $2
		  AND COALESCE((data ->> 'balances_only')::boolean, false) = false
		  AND (
		    (status IN ('pending', 'syncing') AND created_at > $3 AND cancel_requested_at IS NULL)
		    OR (status = 'pending' AND cancel_requested_at IS NULL AND last_attempted_at > $4 AND created_at > $5)
		  )
		  AND (parent_id IS NOT DISTINCT FROM $6::uuid
		    OR (status IN ('pending', 'syncing') AND created_at > $3 AND cancel_requested_at IS NULL))
		ORDER BY (parent_id IS NOT DISTINCT FROM $6::uuid) DESC, created_at DESC, id DESC
		LIMIT 1`,
		t.Type, t.ID, ts(now.Add(-visibleFor)), ts(now.Add(-joinableAttemptWindow)), ts(now.Add(-joinableMaxAge)), request.ParentID,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("find joinable sync: %w", err)
	}
	taken, err := l.takeRequest(ctx, id, request)
	if err != nil || !taken {
		return "", err
	}
	if request.ParentID != nil {
		if err := l.adoptBy(ctx, id, *request.ParentID); err != nil {
			return "", err
		}
	}
	return id, nil
}

// takeRequest is Sync#take_request.
func (l *lifecycle) takeRequest(ctx context.Context, id string, request syncRequest) (bool, error) {
	taken := false
	err := l.s.transaction(ctx, func() error {
		current, err := scanRecord(l.s.db().QueryRow(ctx, `SELECT `+recordColumns+` FROM syncs
			WHERE id = $1 AND status IN ('pending', 'syncing') LIMIT 1 FOR UPDATE SKIP LOCKED`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claim sync %s: %w", id, err)
		}
		taken = true
		if current.pending() {
			return l.expandWindow(ctx, current, request)
		}
		if !windowCovers(current, request) {
			_, err := l.s.db().Exec(ctx, `UPDATE syncs SET full_resync_requested = true WHERE id = $1`, id)
			if err != nil {
				return fmt.Errorf("flag sync %s for a full resync: %w", id, err)
			}
		}
		return nil
	})
	return taken, err
}

// expandWindow is Sync#expand_window_if_needed. Its update runs the sync's
// after_commit even when nothing changed.
func (l *lifecycle) expandWindow(ctx context.Context, sync *record, request syncRequest) error {
	if !sync.WindowStart.Valid && !sync.WindowEnd.Valid {
		return nil
	}
	start := pgtype.Date{}
	if sync.WindowStart.Valid && request.WindowStart.Valid {
		start = sync.WindowStart
		if request.WindowStart.Time.Before(start.Time) {
			start = request.WindowStart
		}
	}
	end := pgtype.Date{}
	if sync.WindowEnd.Valid && request.WindowEnd.Valid {
		end = sync.WindowEnd
		if request.WindowEnd.Time.After(end.Time) {
			end = request.WindowEnd
		}
	}
	if !sameDate(start, sync.WindowStart) || !sameDate(end, sync.WindowEnd) {
		_, err := l.s.db().Exec(ctx, `UPDATE syncs SET window_start_date = $2, window_end_date = $3, updated_at = $4 WHERE id = $1`,
			sync.ID, dateOrNil(start), dateOrNil(end), ts(l.s.now()))
		if err != nil {
			return fmt.Errorf("widen sync window: %w", err)
		}
	}
	return l.syncSaved(ctx, sync)
}

// windowCovers is Sync#window_covers?.
func windowCovers(sync *record, request syncRequest) bool {
	startsInside := !sync.WindowStart.Valid || (request.WindowStart.Valid && !request.WindowStart.Time.Before(sync.WindowStart.Time))
	endsInside := !sync.WindowEnd.Valid || (request.WindowEnd.Valid && !request.WindowEnd.Time.After(sync.WindowEnd.Time))
	return startsInside && endsInside
}

// adoptBy is sync.update!(parent: parent_sync) for a joined sync without a
// parent.
func (l *lifecycle) adoptBy(ctx context.Context, id, parentID string) error {
	sync, err := loadRecord(ctx, l.s.db(), id)
	if err != nil {
		return err
	}
	if sync.ParentID != nil {
		return nil
	}
	_, err = l.s.db().Exec(ctx, `UPDATE syncs SET parent_id = $2, updated_at = $3 WHERE id = $1`, id, parentID, ts(l.s.now()))
	if err != nil {
		return fmt.Errorf("set parent of sync %s: %w", id, err)
	}
	return l.syncSaved(ctx, sync)
}

// createSync is syncs.create! and SyncJob.perform_later once the
// transaction commits, in the zone the run is in.
func (l *lifecycle) createSync(ctx context.Context, t target, request syncRequest) (string, error) {
	now := l.s.now()
	var id string
	err := l.s.db().QueryRow(ctx, `
		INSERT INTO syncs (syncable_type, syncable_id, parent_id, status, window_start_date, window_end_date, created_at, updated_at)
		VALUES ($1, $2, $3, 'pending', $4, $5, $6, $6)
		RETURNING id`, t.Type, t.ID, request.ParentID, dateOrNil(request.WindowStart), dateOrNil(request.WindowEnd), ts(now)).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create sync of %s %s: %w", t.Type, t.ID, err)
	}
	created := &record{ID: id, SyncableType: t.Type, SyncableID: t.ID, Status: StatusPending}
	if err := l.syncSaved(ctx, created); err != nil {
		return "", err
	}
	timezone := l.zone.Name
	err = l.s.afterCommitOnce(ctx, "enqueue:"+id, func(ctx context.Context) error {
		return l.config.Enqueuer.EnqueueSyncJob(ctx, id, timezone)
	})
	return id, err
}

func sameDate(a, b pgtype.Date) bool {
	return a.Valid == b.Valid && (!a.Valid || a.Time.Equal(b.Time))
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }
