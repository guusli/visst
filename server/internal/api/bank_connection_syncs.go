package api

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/guusli/visst/server/internal/store"
)

// syncParam is params[name] when Ruby takes it as true (neither missing,
// nil nor false), as SyncsController tests it.
func syncParam(params writeParams, name string) (any, bool) {
	value, ok := params[name]
	return value, ok && value != nil && value != false
}

// syncTargets is SyncsController#syncables for a bank connection or an
// account: the connection, or the connections the account is linked
// through, or the account. ok is false when the request was answered or
// handed to Rails.
func (s *Server) syncTargets(w http.ResponseWriter, r *http.Request, req *writeRequest, bankConnectionID any, byConnection bool) ([]syncable, bool) {
	ctx := r.Context()
	if byConnection {
		if !requireAdmin(w, r) {
			return nil, false
		}
		id, ok := syncRecordID(bankConnectionID)
		if !ok {
			s.handWriteToRails(w, r)
			return nil, false
		}
		connection, err := s.bankConnectionByID(ctx, s.queries, req.current, id)
		if s.writeFailed(w, r, err) {
			return nil, false
		}
		return []syncable{{Type: "EnableBankingItem", ID: connection.ID, FamilyID: connection.FamilyID}}, true
	}
	id, ok := syncRecordID(req.params["account_id"])
	if !ok {
		s.handWriteToRails(w, r)
		return nil, false
	}
	uuid, isUUID := railsUUID(id)
	if !isUUID {
		writeError(w, http.StatusNotFound, msgNotFound)
		return nil, false
	}
	row, err := s.queries.GetAccessibleAccountForWrite(ctx, store.GetAccessibleAccountForWriteParams{
		AccountID: uuid, FamilyID: req.current.Family.ID, UserID: req.current.User.ID,
	})
	if err != nil {
		s.writeFailed(w, r, notFoundAs(err, "load account"))
		return nil, false
	}
	targets, err := s.accountSyncables(ctx, row)
	if s.writeFailed(w, r, err) {
		return nil, false
	}
	return targets, true
}

// syncRecordID is the id find takes from a param: its to_s, for the values
// whose to_s Go spells; a list or hash (find of several) goes to Rails.
func syncRecordID(value any) (string, bool) {
	switch value.(type) {
	case []any, map[string]any:
		return "", false
	}
	text, err := jsonToS(value)
	return text, err == nil
}

// createBankConnectionSync is SyncsController#create on the bank
// connection's route.
func (s *Server) createBankConnectionSync(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	s.createTargetedSync(w, r, req, r.PathValue("bank_connection_id"), true)
}

// destroyBankConnectionSync is SyncsController#destroy on the bank
// connection's route.
func (s *Server) destroyBankConnectionSync(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	s.destroyTargetedSync(w, r, req, r.PathValue("bank_connection_id"), true)
}

// createTargetedSync is SyncsController#create for a bank connection or an
// account: each syncs unless it already is.
func (s *Server) createTargetedSync(w http.ResponseWriter, r *http.Request, req *writeRequest, bankConnectionID any, byConnection bool) {
	targets, ok := s.syncTargets(w, r, req, bankConnectionID, byConnection)
	if !ok {
		return
	}
	if s.jobs == nil {
		s.handWriteToRails(w, r)
		return
	}
	ctx := r.Context()
	for _, target := range targets {
		if err := s.syncUnlessSyncing(ctx, req.current, target); err != nil {
			internalError(w, r, err)
			return
		}
	}
	s.renderTargetedSync(w, r, req.current, targets)
}

func (s *Server) renderTargetedSync(w http.ResponseWriter, r *http.Request, current *Current, targets []syncable) {
	body, err := s.syncState(r.Context(), current, targets)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

// syncTargetLater is Syncable#sync_later of one record, then its SyncJob.
func (s *Server) syncTargetLater(ctx context.Context, current *Current, target syncable) error {
	var syncID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		var err error
		syncID, err = syncLater(ctx, q, target, nil, railsNow())
		return err
	})
	if err != nil {
		return err
	}
	return s.enqueueSyncJobs(ctx, current, []string{syncID})
}

// destroyTargetedSync is SyncsController#destroy for a bank connection or
// an account: Sync#request_cancel! on each visible sync. Rails answers what
// the family's cancel leaves to it (a sync with a parent, a requested full
// resync).
func (s *Server) destroyTargetedSync(w http.ResponseWriter, r *http.Request, req *writeRequest, bankConnectionID any, byConnection bool) {
	targets, ok := s.syncTargets(w, r, req, bankConnectionID, byConnection)
	if !ok {
		return
	}
	ctx := r.Context()
	now := railsNow()
	err := s.inTx(ctx, func(q *store.Queries) error {
		cancelled := false
		for _, target := range targets {
			trees, err := visibleSyncTreesOf(ctx, q, target, now)
			if err != nil {
				return err
			}
			for _, tree := range trees {
				if err := cancelSync(ctx, q, tree, now); err != nil {
					return err
				}
				cancelled = true
			}
		}
		if !cancelled {
			return nil
		}
		err := q.TouchFamilySyncActivity(ctx, store.TouchFamilySyncActivityParams{ID: req.current.Family.ID, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("touch family: %w", err)
		}
		return nil
	})
	if s.writeFailed(w, r, err) {
		return
	}
	s.renderTargetedSync(w, r, req.current, targets)
}

// visibleSyncTreesOf is syncable.syncs.visible with everything below each;
// errLeaveToRails when cancelling one does more than Go reproduces.
func visibleSyncTreesOf(ctx context.Context, q *store.Queries, target syncable, now time.Time) ([]*syncNode, error) {
	rows, err := q.VisibleSyncsOf(ctx, store.VisibleSyncsOfParams{
		SyncableType: target.Type, SyncableID: target.ID, VisibleAfter: pgTimestamp(now.Add(-syncVisibleFor)),
	})
	if err != nil {
		return nil, fmt.Errorf("visible syncs: %w", err)
	}
	trees := make([]*syncNode, 0, len(rows))
	for _, row := range rows {
		if row.ParentID != nil || row.FullResyncRequested {
			return nil, errLeaveToRails
		}
		descendants, err := q.SyncDescendants(ctx, &row.ID)
		if err != nil {
			return nil, fmt.Errorf("sync descendants: %w", err)
		}
		tree, ok := buildSyncTree(row.ID, deref(row.Status), descendants)
		if !ok {
			return nil, errLeaveToRails
		}
		trees = append(trees, tree)
	}
	return trees, nil
}
