package syncs

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// RequestCancel is Sync#request_cancel!: a pending sync is marked stale at
// once, a syncing one is flagged and resolves to stale when it finalizes;
// pending descendants are marked stale and the tree is finalized. It
// returns false for a sync that has already finished.
func (r *Runner) RequestCancel(ctx context.Context, conn *pgx.Conn, syncID string) (bool, error) {
	l := r.newLifecycle(conn)
	sync, err := loadRecord(ctx, conn, syncID)
	if err != nil {
		return false, err
	}
	familyID, err := l.familyOf(ctx, sync)
	if err != nil {
		return false, err
	}
	if err := l.useFamilyZone(ctx, familyID); err != nil {
		return false, err
	}
	requested := false
	err = l.s.transaction(ctx, func() error {
		current, err := lockRecord(ctx, l.s.db(), syncID)
		if err != nil {
			return err
		}
		if !current.pending() && !current.syncing() {
			return nil
		}
		requested = true
		if _, err := l.s.db().Exec(ctx, `UPDATE syncs SET cancel_requested_at = $2, updated_at = $2 WHERE id = $1`, syncID, ts(l.s.now())); err != nil {
			return fmt.Errorf("request cancel of sync %s: %w", syncID, err)
		}
		if err := l.syncSaved(ctx, current); err != nil {
			return err
		}
		if !current.pending() {
			return nil
		}
		if err := l.transition(ctx, current, StatusStale); err != nil {
			return err
		}
		return l.afterTransition(ctx, current, StatusStale)
	})
	if err != nil || !requested {
		return false, err
	}
	if err := l.cancelPendingDescendants(ctx, syncID); err != nil {
		return true, err
	}
	return true, l.finalize(ctx, syncID)
}

// cancelPendingDescendants is Sync#cancel_pending_descendants!.
func (l *lifecycle) cancelPendingDescendants(ctx context.Context, syncID string) error {
	children, err := l.ids(ctx, `SELECT id FROM syncs WHERE parent_id = $1 AND status IN ('pending', 'syncing') ORDER BY id`, syncID)
	if err != nil {
		return fmt.Errorf("incomplete children of sync %s: %w", syncID, err)
	}
	for _, childID := range children {
		err := l.s.transaction(ctx, func() error {
			child, err := lockRecord(ctx, l.s.db(), childID)
			if err != nil || !child.pending() {
				return err
			}
			if err := l.transition(ctx, child, StatusStale); err != nil {
				return err
			}
			return l.afterTransition(ctx, child, StatusStale)
		})
		if err != nil {
			return err
		}
		if err := l.cancelPendingDescendants(ctx, childID); err != nil {
			return err
		}
	}
	return nil
}
