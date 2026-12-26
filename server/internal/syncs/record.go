package syncs

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

// Sync states (Sync's AASM states).
const (
	StatusPending   = "pending"
	StatusSyncing   = "syncing"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusStale     = "stale"
)

// ErrSyncNotFound is a SyncJob whose sync is gone: Active Job's
// DeserializationError, which ApplicationJob discards.
var ErrSyncNotFound = errors.New("sync not found")

// record is the columns of a syncs row the lifecycle reads.
type record struct {
	ID                  string
	SyncableType        string
	SyncableID          string
	Status              string
	ParentID            *string
	WindowStart         pgtype.Date
	WindowEnd           pgtype.Date
	CancelRequestedAt   pgtype.Timestamp
	CreatedAt           time.Time
	Error               *string
	FullResyncRequested bool
}

func (r *record) pending() bool  { return r.Status == StatusPending }
func (r *record) syncing() bool  { return r.Status == StatusSyncing }
func (r *record) stale() bool    { return r.Status == StatusStale }
func (r *record) finished() bool { return !r.pending() && !r.syncing() }

const recordColumns = `id, syncable_type, syncable_id, COALESCE(status, 'pending'), parent_id, window_start_date,
	window_end_date, cancel_requested_at, created_at, error, full_resync_requested`

func scanRecord(row pgx.Row) (*record, error) {
	var r record
	var createdAt pgtype.Timestamp
	err := row.Scan(&r.ID, &r.SyncableType, &r.SyncableID, &r.Status, &r.ParentID, &r.WindowStart,
		&r.WindowEnd, &r.CancelRequestedAt, &createdAt, &r.Error, &r.FullResyncRequested)
	if err != nil {
		return nil, err
	}
	r.CreatedAt = createdAt.Time
	return &r, nil
}

func loadRecord(ctx context.Context, db DB, id string) (*record, error) {
	r, err := scanRecord(db.QueryRow(ctx, `SELECT `+recordColumns+` FROM syncs WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSyncNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("load sync %s: %w", id, err)
	}
	return r, nil
}

// lockRecord is lock!: the row read again under FOR UPDATE.
func lockRecord(ctx context.Context, db DB, id string) (*record, error) {
	r, err := scanRecord(db.QueryRow(ctx, `SELECT `+recordColumns+` FROM syncs WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrSyncNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock sync %s: %w", id, err)
	}
	return r, nil
}

func loadChildren(ctx context.Context, db DB, parentID string) ([]*record, error) {
	rows, err := db.Query(ctx, `SELECT `+recordColumns+` FROM syncs WHERE parent_id = $1`, parentID)
	if err != nil {
		return nil, fmt.Errorf("children of sync %s: %w", parentID, err)
	}
	defer rows.Close()
	var children []*record
	for rows.Next() {
		child, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("children of sync %s: %w", parentID, err)
		}
		children = append(children, child)
	}
	return children, rows.Err()
}

// transitions is the AASM events with their timestamps column (timestamps:
// true writes <state>_at where the column exists; there is no stale_at).
var transitionColumns = map[string]string{
	StatusSyncing:   "syncing_at",
	StatusCompleted: "completed_at",
	StatusFailed:    "failed_at",
	StatusStale:     "",
}

// transition saves the record in its new state, as an AASM bang event
// saves it, and registers the sync's after_commit.
func (l *lifecycle) transition(ctx context.Context, r *record, to string) error {
	now := l.s.now()
	column := transitionColumns[to]
	var err error
	if column == "" {
		_, err = l.s.db().Exec(ctx, `UPDATE syncs SET status = $2, updated_at = $3 WHERE id = $1`, r.ID, to, ts(now))
	} else {
		_, err = l.s.db().Exec(ctx, `UPDATE syncs SET status = $2, `+column+` = $3, updated_at = $3 WHERE id = $1`, r.ID, to, ts(now))
	}
	if err != nil {
		return fmt.Errorf("sync %s %s → %s: %w", r.ID, r.Status, to, err)
	}
	r.Status = to
	return l.syncSaved(ctx, r)
}

// saveError is update(error: message).
func (l *lifecycle) saveError(ctx context.Context, r *record, message string) error {
	return l.s.transaction(ctx, func() error {
		if r.Error == nil || *r.Error != message {
			_, err := l.s.db().Exec(ctx, `UPDATE syncs SET error = $2, updated_at = $3 WHERE id = $1`, r.ID, message, ts(l.s.now()))
			if err != nil {
				return fmt.Errorf("save error of sync %s: %w", r.ID, err)
			}
			r.Error = &message
		}
		return l.syncSaved(ctx, r)
	})
}

// syncSaved is the sync's after_commit update_family_sync_timestamp:
// family.touch(:latest_sync_activity_at) once the save commits.
func (l *lifecycle) syncSaved(ctx context.Context, r *record) error {
	familyID, err := l.familyOf(ctx, r)
	if err != nil || familyID == "" {
		return err
	}
	return l.s.afterCommitOnce(ctx, "sync-saved:"+r.ID, func(ctx context.Context) error {
		return touchFamily(ctx, l.s, familyID, "latest_sync_activity_at")
	})
}

func touchFamily(ctx context.Context, s *session, familyID, column string) error {
	now := s.now()
	if _, err := s.db().Exec(ctx, `UPDATE families SET `+column+` = $2, updated_at = $2 WHERE id = $1`, familyID, ts(now)); err != nil {
		return fmt.Errorf("touch family %s %s: %w", familyID, column, err)
	}
	return nil
}

func ts(t time.Time) pgtype.Timestamp {
	return pgtype.Timestamp{Time: t.UTC(), Valid: true}
}

func dateOrNil(d pgtype.Date) any {
	if !d.Valid {
		return nil
	}
	return d
}
