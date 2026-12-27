package ebimport

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/jobs"
)

const (
	// Sync::VISIBLE_FOR, JOINABLE_ATTEMPT_WINDOW and JOINABLE_MAX_AGE.
	syncVisibleFor            = 5 * time.Minute
	syncJoinableAttemptWindow = 5 * time.Minute
	syncJoinableMaxAge        = 23 * time.Hour
)

// syncTarget is a record including Syncable.
type syncTarget struct {
	Type     string
	ID       string
	FamilyID string
}

var syncableTables = map[string]string{
	"Account":           "accounts",
	"EnableBankingItem": "enable_banking_items",
}

type joinableSync struct {
	ID       string
	Status   string
	ParentID *string
	Start    *time.Time
	End      *time.Time
}

// syncLater is Syncable#sync_later(parent_sync:, window_start_date:,
// window_end_date:): under the syncable's row lock it joins a joinable sync
// (Sync#take_request) or creates one, whose SyncJob is enqueued once the
// transaction commits. Sync's after_commit touches the family for every
// sync saved.
func (r *run) syncLater(ctx context.Context, target syncTarget, parentID *string, start, end *Date) error {
	var newSyncID string
	touched := false
	err := inTx(ctx, r.pool, func(tx pgx.Tx) error {
		table, ok := syncableTables[target.Type]
		if !ok {
			return fmt.Errorf("sync_later: %s not ported", target.Type)
		}
		if _, err := tx.Exec(ctx, `SELECT id FROM `+table+` WHERE id = $1 FOR UPDATE`, target.ID); err != nil {
			return fmt.Errorf("lock %s %s: %w", target.Type, target.ID, err)
		}
		now := r.opts.Now()
		found, err := r.findJoinableSync(ctx, tx, target, parentID, true, now)
		if err != nil {
			return err
		}
		if found == nil {
			if found, err = r.findJoinableSync(ctx, tx, target, nil, false, now); err != nil {
				return err
			}
		}
		if found != nil {
			taken, touch, err := r.takeRequest(ctx, tx, found.ID, start, end)
			if err != nil {
				return err
			}
			if !taken {
				found = nil
			}
			touched = touched || touch
		}
		if found != nil {
			if parentID != nil && found.ParentID == nil {
				if _, err := tx.Exec(ctx, `UPDATE syncs SET parent_id = $2, updated_at = $3 WHERE id = $1`, found.ID, *parentID, r.now()); err != nil {
					return fmt.Errorf("set sync parent: %w", err)
				}
				touched = true
			}
			return nil
		}
		now = r.now()
		err = tx.QueryRow(ctx, `INSERT INTO syncs (syncable_type, syncable_id, parent_id, status, window_start_date, window_end_date, created_at, updated_at)
			VALUES ($1, $2, $3, 'pending', $4, $5, $6, $6) RETURNING id`,
			target.Type, target.ID, parentID, dateArg(start), dateArg(end), now).Scan(&newSyncID)
		if err != nil {
			return fmt.Errorf("create sync: %w", err)
		}
		touched = true
		return nil
	})
	if err != nil {
		return err
	}
	if touched {
		if err := touchFamilySyncActivity(ctx, r.pool, target.FamilyID, r.now()); err != nil {
			return err
		}
	}
	if newSyncID != "" {
		return r.enqueueSyncJob(ctx, newSyncID)
	}
	return nil
}

// findJoinableSync is syncs.joinable.where(parent_id:) (sameParent) or
// syncs.joinable.visible, ordered, first.
func (r *run) findJoinableSync(ctx context.Context, db conn, target syncTarget, parentID *string, sameParent bool, now time.Time) (*joinableSync, error) {
	visibleAfter := railsTime(now.Add(-syncVisibleFor))
	sql := `SELECT id, COALESCE(status, ''), parent_id, window_start_date, window_end_date FROM syncs
		WHERE syncable_type = $1 AND syncable_id = $2
		AND COALESCE((data ->> 'balances_only')::boolean, false) = false
		AND ((status IN ('pending', 'syncing') AND created_at > $3 AND cancel_requested_at IS NULL)
			OR (status = 'pending' AND cancel_requested_at IS NULL AND last_attempted_at > $4 AND created_at > $5))`
	args := []any{target.Type, target.ID, visibleAfter, railsTime(now.Add(-syncJoinableAttemptWindow)), railsTime(now.Add(-syncJoinableMaxAge))}
	if sameParent {
		if parentID == nil {
			sql += ` AND parent_id IS NULL`
		} else {
			sql += ` AND parent_id = $6`
			args = append(args, *parentID)
		}
	} else {
		sql += ` AND status IN ('pending', 'syncing') AND created_at > $3 AND cancel_requested_at IS NULL`
	}
	sql += ` ORDER BY created_at DESC, id DESC LIMIT 1`
	var s joinableSync
	err := db.QueryRow(ctx, sql, args...).Scan(&s.ID, &s.Status, &s.ParentID, &s.Start, &s.End)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find joinable sync: %w", err)
	}
	return &s, nil
}

// takeRequest is Sync#take_request: a pending sync widens its window, a
// running one not covering the request is flagged for a full resync. touch
// reports a save whose after_commit touches the family.
func (r *run) takeRequest(ctx context.Context, db conn, id string, start, end *Date) (taken, touch bool, err error) {
	err = inTx(ctx, db, func(tx pgx.Tx) error {
		var s joinableSync
		err := tx.QueryRow(ctx, `SELECT id, COALESCE(status, ''), parent_id, window_start_date, window_end_date FROM syncs
			WHERE id = $1 AND status IN ('pending', 'syncing') LIMIT 1 FOR UPDATE SKIP LOCKED`, id).
			Scan(&s.ID, &s.Status, &s.ParentID, &s.Start, &s.End)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("take sync request: %w", err)
		}
		taken = true
		if s.Status == "pending" {
			touch, err = r.expandWindow(ctx, tx, s, start, end)
			return err
		}
		if windowCovers(s, start, end) {
			return nil
		}
		_, err = tx.Exec(ctx, `UPDATE syncs SET full_resync_requested = TRUE WHERE id = $1`, id)
		return err
	})
	return taken, touch, err
}

// expandWindow is Sync#expand_window_if_needed.
func (r *run) expandWindow(ctx context.Context, db conn, s joinableSync, start, end *Date) (bool, error) {
	if s.Start == nil && s.End == nil {
		return false, nil
	}
	var newStart, newEnd *Date
	if s.Start != nil && start != nil {
		newStart = datePtr(minDate(newDate(*s.Start), *start))
	}
	if s.End != nil && end != nil {
		newEnd = datePtr(maxDate(newDate(*s.End), *end))
	}
	if equalDatePtr(newStart, s.Start) && equalDatePtr(newEnd, s.End) {
		return true, nil
	}
	_, err := db.Exec(ctx, `UPDATE syncs SET window_start_date = $2, window_end_date = $3, updated_at = $4 WHERE id = $1`,
		s.ID, dateArg(newStart), dateArg(newEnd), r.now())
	if err != nil {
		return false, fmt.Errorf("widen sync window: %w", err)
	}
	return true, nil
}

// windowCovers is Sync#window_covers?.
func windowCovers(s joinableSync, start, end *Date) bool {
	startsInside := s.Start == nil || (start != nil && !start.before(newDate(*s.Start)))
	endsInside := s.End == nil || (end != nil && !end.after(newDate(*s.End)))
	return startsInside && endsInside
}

func equalDatePtr(d *Date, t *time.Time) bool {
	if d == nil || t == nil {
		return d == nil && t == nil
	}
	return d.equal(newDate(*t))
}

func dateArg(d *Date) any {
	if d == nil {
		return nil
	}
	return d.String()
}

// scheduleAccountSyncs is EnableBankingItem#schedule_account_syncs as the
// syncer calls it: each visible linked account syncs as a child of this
// sync, over its window. A failure is logged and the next account goes on.
func (r *run) scheduleAccountSyncs(ctx context.Context) error {
	rows, err := r.pool.Query(ctx, `SELECT accounts.id, accounts.family_id FROM accounts
		INNER JOIN account_providers ap ON accounts.id = ap.account_id
		INNER JOIN enable_banking_accounts eba ON ap.provider_id = eba.id AND ap.provider_type = 'EnableBankingAccount'
		WHERE eba.enable_banking_item_id = $1 AND accounts.status IN ('draft', 'active')`, r.item.ID)
	if err != nil {
		return fmt.Errorf("item accounts: %w", err)
	}
	var targets []syncTarget
	for rows.Next() {
		t := syncTarget{Type: "Account"}
		if err := rows.Scan(&t.ID, &t.FamilyID); err != nil {
			rows.Close()
			return fmt.Errorf("item accounts: %w", err)
		}
		targets = append(targets, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("item accounts: %w", err)
	}
	for _, target := range targets {
		if err := r.syncLater(ctx, target, &r.sync.ID, r.sync.WindowStartDate, r.sync.WindowEndDate); err != nil {
			r.log.Error("EnableBankingItem failed to schedule sync for account", "item", r.item.ID, "account", target.ID, "error", err)
		}
	}
	return nil
}

// performPostSync is EnableBankingItem::Syncer#perform_post_sync.
func (r *run) performPostSync(ctx context.Context) error {
	if r.sync.ParentID == nil {
		err := r.opts.Jobs.Enqueue(ctx, jobs.Job{Class: jobs.CategorizeNew, Args: jobs.FamilyArgs{FamilyID: r.family.ID}, Timezone: r.tzName})
		if err != nil {
			return err
		}
	}
	if err := r.queueSyncForLateFullHistoryRequest(ctx); err != nil {
		r.log.Error("Error queueing the follow-up sync for EnableBankingItem", "item", r.item.ID, "error", err)
	}
	return nil
}

// postSyncFullHistoryWindow is EnableBankingItem::Importer::FULL_HISTORY_REQUEST_WINDOW.
const postSyncFullHistoryWindow = time.Hour

func (r *run) queueSyncForLateFullHistoryRequest(ctx context.Context) error {
	var requestedAt *time.Time
	err := r.pool.QueryRow(ctx, `SELECT full_history_fetch_requested_at FROM enable_banking_items WHERE id = $1 LIMIT 1`, r.item.ID).Scan(&requestedAt)
	if err != nil && !isNoRows(err) {
		return err
	}
	if requestedAt == nil || !requestedAt.After(r.opts.Now().Add(-postSyncFullHistoryWindow)) {
		return nil
	}
	var latestCreatedAt *time.Time
	err = r.pool.QueryRow(ctx, `SELECT created_at FROM syncs WHERE syncable_type = 'EnableBankingItem' AND syncable_id = $1
		ORDER BY created_at DESC, id DESC LIMIT 1`, r.item.ID).Scan(&latestCreatedAt)
	if err != nil && !isNoRows(err) {
		return err
	}
	if latestCreatedAt != nil && !requestedAt.After(*latestCreatedAt) {
		return nil
	}
	return r.syncLater(ctx, syncTarget{Type: "EnableBankingItem", ID: r.item.ID, FamilyID: r.item.FamilyID}, nil, nil, nil)
}
