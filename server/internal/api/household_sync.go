package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/guusli/visst/server/internal/store"
)

// createSync is SyncsController#create: for a bank connection or an
// account when the request names one, else for the family:
// Family#sync_later unless a sync is already showing.
func (s *Server) createSync(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	params := req.params
	if id, ok := syncParam(params, "bank_connection_id"); ok {
		s.createTargetedSync(w, r, req, id, true)
		return
	}
	if _, ok := syncParam(params, "account_id"); ok {
		s.createTargetedSync(w, r, req, nil, false)
		return
	}
	if s.jobs == nil {
		s.handWriteToRails(w, r)
		return
	}
	ctx := r.Context()
	current := currentFrom(ctx)
	now := railsNow()
	syncing, err := s.queries.FamilyHasVisibleSync(ctx, store.FamilyHasVisibleSyncParams{FamilyID: current.Family.ID, VisibleAfter: pgTimestamp(now.Add(-syncVisibleFor))})
	if err != nil {
		internalError(w, r, fmt.Errorf("check syncs: %w", err))
		return
	}
	if !syncing {
		if err := s.familySyncLater(ctx, current, now); err != nil {
			internalError(w, r, err)
			return
		}
	}
	s.renderFamilySync(w, r)
}

// familySyncLater is Family#sync_later, then SyncJob for a new sync once
// that has committed.
func (s *Server) familySyncLater(ctx context.Context, current *Current, now time.Time) error {
	target := syncable{Type: "Family", ID: current.Family.ID, FamilyID: current.Family.ID}
	var syncID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		var err error
		syncID, err = syncLater(ctx, q, target, nil, now)
		return err
	})
	if err != nil {
		return err
	}
	return s.enqueueSyncJobs(ctx, current, []string{syncID})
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

// destroySync is SyncsController#destroy, for the family unless the
// request names a bank connection or an account: Sync#request_cancel!
// on each showing sync. Rails answers when a cancelled sync would start
// another (a full resync was requested in its tree) or finalize a parent.
func (s *Server) destroySync(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	params := req.params
	if id, ok := syncParam(params, "bank_connection_id"); ok {
		s.destroyTargetedSync(w, r, req, id, true)
		return
	}
	if _, ok := syncParam(params, "account_id"); ok {
		s.destroyTargetedSync(w, r, req, nil, false)
		return
	}
	ctx := r.Context()
	familyID := currentFrom(ctx).Family.ID
	now := railsNow()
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
