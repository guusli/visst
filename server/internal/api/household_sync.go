package api

import (
	"context"
	"fmt"
	"net/http"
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

// destroySync stops the family's syncs, or those of the bank connection or
// account the request names.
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
	familyID := req.current.Family.ID
	if err := s.cancelSyncs(r.Context(), []syncable{{Type: "Family", ID: familyID, FamilyID: familyID}}); err != nil {
		internalError(w, r, err)
		return
	}
	s.renderFamilySync(w, r)
}

func (s *Server) cancelSyncs(ctx context.Context, targets []syncable) error {
	visibleAfter := pgTimestamp(railsNow().Add(-syncVisibleFor))
	for _, target := range targets {
		ids, err := s.queries.VisibleSyncIDsOf(ctx, store.VisibleSyncIDsOfParams{
			SyncableType: target.Type, SyncableID: target.ID, VisibleAfter: visibleAfter,
		})
		if err != nil {
			return fmt.Errorf("visible syncs: %w", err)
		}
		for _, id := range ids {
			if err := s.config.Jobs.CancelSync(ctx, id); err != nil {
				return err
			}
		}
	}
	return nil
}
