package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/store"
)

const (
	// Sync::JOINABLE_ATTEMPT_WINDOW and JOINABLE_MAX_AGE.
	syncJoinableAttemptWindow = 5 * time.Minute
	syncJoinableMaxAge        = 23 * time.Hour
)

// syncTargetsOther says the request names an account or bank connection,
// whose syncs Rails handles.
func syncTargetsOther(params writeParams) bool {
	return params.has("account_id") || params.has("bank_connection_id")
}

// createSync is SyncsController#create for the family: Family#sync_later
// unless a sync is already showing.
func (s *Server) createSync(w http.ResponseWriter, r *http.Request, params writeParams) {
	if syncTargetsOther(params) || s.jobs == nil {
		s.handWriteToRails(w, r)
		return
	}
	ctx := r.Context()
	familyID := currentFrom(ctx).Family.ID
	now := time.Now().Truncate(time.Microsecond)
	syncing, err := s.queries.FamilyHasVisibleSync(ctx, store.FamilyHasVisibleSyncParams{FamilyID: familyID, VisibleAfter: pgTimestamp(now.Add(-syncVisibleFor))})
	if err != nil {
		internalError(w, r, fmt.Errorf("check syncs: %w", err))
		return
	}
	if !syncing {
		if err := s.familySyncLater(ctx, familyID, now); err != nil {
			internalError(w, r, err)
			return
		}
	}
	s.renderFamilySync(w, r)
}

// familySyncLater is Syncable#sync_later without a parent or window: it
// joins a waiting sync or creates one, and enqueues its SyncJob after commit.
func (s *Server) familySyncLater(ctx context.Context, familyID string, now time.Time) error {
	var newSyncID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		if err := q.LockFamily(ctx, familyID); err != nil {
			return fmt.Errorf("lock family: %w", err)
		}
		joined, changed, err := joinFamilySync(ctx, q, familyID, now)
		if err != nil {
			return err
		}
		if !joined {
			if newSyncID, err = q.InsertFamilySync(ctx, store.InsertFamilySyncParams{FamilyID: familyID, Now: pgTimestamp(now)}); err != nil {
				return fmt.Errorf("create sync: %w", err)
			}
			changed = true
		}
		if !changed {
			return nil
		}
		if err := q.TouchFamilySyncActivity(ctx, store.TouchFamilySyncActivityParams{ID: familyID, Now: pgTimestamp(now)}); err != nil {
			return fmt.Errorf("touch family: %w", err)
		}
		return nil
	})
	if err != nil || newSyncID == "" {
		return err
	}
	job := railsjobs.Job{Class: "SyncJob", Queue: "high_priority", Args: []any{railsjobs.Record("Sync", newSyncID)}}
	if _, err := s.jobs.Enqueue(ctx, job); err != nil {
		return fmt.Errorf("enqueue SyncJob: %w", err)
	}
	return nil
}

// joinFamilySync is the joinable lookup with Sync#take_request. changed says
// whether the joined sync was saved (which touches the family).
func joinFamilySync(ctx context.Context, q *store.Queries, familyID string, now time.Time) (joined, changed bool, err error) {
	sync, err := q.JoinableFamilySync(ctx, store.JoinableFamilySyncParams{
		FamilyID:       familyID,
		VisibleAfter:   pgTimestamp(now.Add(-syncVisibleFor)),
		AttemptedAfter: pgTimestamp(now.Add(-syncJoinableAttemptWindow)),
		CreatedAfter:   pgTimestamp(now.Add(-syncJoinableMaxAge)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("joinable sync: %w", err)
	}
	status, err := q.LockSyncTakingRequests(ctx, sync.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, fmt.Errorf("lock sync: %w", err)
	}
	windowIsWhole := !sync.WindowStartDate.Valid && !sync.WindowEndDate.Valid
	if windowIsWhole {
		return true, false, nil
	}
	if deref(status) == "pending" {
		if err := q.ClearSyncWindow(ctx, store.ClearSyncWindowParams{ID: sync.ID, Now: pgTimestamp(now)}); err != nil {
			return false, false, fmt.Errorf("widen sync window: %w", err)
		}
		return true, true, nil
	}
	if err := q.RequestFullResync(ctx, sync.ID); err != nil {
		return false, false, fmt.Errorf("request full resync: %w", err)
	}
	return true, false, nil
}

func (s *Server) renderFamilySync(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	state, err := s.queries.FamilySyncState(r.Context(), store.FamilySyncStateParams{
		FamilyID:     current.Family.ID,
		VisibleAfter: pgTimestamp(time.Now().Add(-syncVisibleFor)),
	})
	if err != nil {
		internalError(w, r, fmt.Errorf("sync state: %w", err))
		return
	}
	writeJSON(w, http.StatusOK, syncJSON{Syncing: state.Syncing, LastSyncedAt: optionalRailsTime(state.LastCompletedAt, current.Location)})
}

type syncNode struct {
	id, status string
	children   []*syncNode
}

// destroySync is SyncsController#destroy for the family: Sync#request_cancel!
// on each showing sync. Rails answers when a cancelled sync would start
// another (a full resync was requested in its tree) or finalize a parent.
func (s *Server) destroySync(w http.ResponseWriter, r *http.Request, params writeParams) {
	if syncTargetsOther(params) {
		s.handWriteToRails(w, r)
		return
	}
	ctx := r.Context()
	familyID := currentFrom(ctx).Family.ID
	now := time.Now().Truncate(time.Microsecond)
	leave := false
	err := s.inTx(ctx, func(q *store.Queries) error {
		trees, ok, err := visibleSyncTrees(ctx, q, familyID, now)
		if err != nil || !ok {
			leave = !ok
			return err
		}
		for _, tree := range trees {
			if err := cancelSync(ctx, q, tree, now); err != nil {
				return err
			}
		}
		if len(trees) == 0 {
			return nil
		}
		if err := q.TouchFamilySyncActivity(ctx, store.TouchFamilySyncActivityParams{ID: familyID, Now: pgTimestamp(now)}); err != nil {
			return fmt.Errorf("touch family: %w", err)
		}
		return nil
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	if leave {
		s.handWriteToRails(w, r)
		return
	}
	s.renderFamilySync(w, r)
}

// visibleSyncTrees loads the family's showing syncs with everything below
// them; not ok when cancelling one does more than Go reproduces.
func visibleSyncTrees(ctx context.Context, q *store.Queries, familyID string, now time.Time) ([]*syncNode, bool, error) {
	rows, err := q.VisibleFamilySyncs(ctx, store.VisibleFamilySyncsParams{FamilyID: familyID, VisibleAfter: pgTimestamp(now.Add(-syncVisibleFor))})
	if err != nil {
		return nil, false, fmt.Errorf("visible syncs: %w", err)
	}
	trees := make([]*syncNode, 0, len(rows))
	for _, row := range rows {
		if row.ParentID != nil || row.FullResyncRequested {
			return nil, false, nil
		}
		descendants, err := q.SyncDescendants(ctx, &row.ID)
		if err != nil {
			return nil, false, fmt.Errorf("sync descendants: %w", err)
		}
		tree, ok := buildSyncTree(row.ID, deref(row.Status), descendants)
		if !ok {
			return nil, false, nil
		}
		trees = append(trees, tree)
	}
	return trees, true, nil
}

// The children of a family sync sync accounts and bank connections, which
// belong to the same family.
var familyChildSyncables = []string{"Account", "EnableBankingItem"}

func buildSyncTree(id, status string, descendants []store.SyncDescendantsRow) (*syncNode, bool) {
	nodes := map[string]*syncNode{id: {id: id, status: status}}
	for _, row := range descendants {
		if row.FullResyncRequested || !slices.Contains(familyChildSyncables, row.SyncableType) {
			return nil, false
		}
		nodes[row.ID] = &syncNode{id: row.ID, status: deref(row.Status)}
	}
	for _, row := range descendants {
		parent := nodes[deref(row.ParentID)]
		parent.children = append(parent.children, nodes[row.ID])
	}
	return nodes[id], true
}

func (n *syncNode) incomplete() bool {
	return n.status == "pending" || n.status == "syncing"
}

// cancelSync is Sync#request_cancel!: a pending sync goes stale at once, a
// running one is flagged; pending syncs below go stale, and a running sync
// with nothing left running below goes stale too.
func cancelSync(ctx context.Context, q *store.Queries, sync *syncNode, now time.Time) error {
	if err := q.RequestSyncCancel(ctx, store.RequestSyncCancelParams{ID: sync.id, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("request cancel: %w", err)
	}
	if sync.status == "pending" {
		if err := markSyncStale(ctx, q, sync, now); err != nil {
			return err
		}
	}
	if err := staleDescendants(ctx, q, sync, now); err != nil {
		return err
	}
	if sync.status == "syncing" && !slices.ContainsFunc(sync.children, (*syncNode).incomplete) {
		return markSyncStale(ctx, q, sync, now)
	}
	return nil
}

// staleDescendants is Sync#cancel_pending_descendants!.
func staleDescendants(ctx context.Context, q *store.Queries, sync *syncNode, now time.Time) error {
	for _, child := range sync.children {
		if !child.incomplete() {
			continue
		}
		if child.status == "pending" {
			if err := markSyncStale(ctx, q, child, now); err != nil {
				return err
			}
		}
		if err := staleDescendants(ctx, q, child, now); err != nil {
			return err
		}
	}
	return nil
}

func markSyncStale(ctx context.Context, q *store.Queries, sync *syncNode, now time.Time) error {
	if err := q.MarkSyncStale(ctx, store.MarkSyncStaleParams{ID: sync.id, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("mark sync stale: %w", err)
	}
	sync.status = "stale"
	return nil
}
