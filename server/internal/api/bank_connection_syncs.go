package api

import (
	"context"
	"net/http"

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
// through, or the account. ok is false when the request was answered.
func (s *Server) syncTargets(w http.ResponseWriter, r *http.Request, req *writeRequest, bankConnectionID any, byConnection bool) ([]syncable, bool) {
	ctx := r.Context()
	if byConnection {
		if !requireAdmin(w, r) {
			return nil, false
		}
		id, ok := syncRecordID(bankConnectionID)
		if !ok {
			s.refuseUnreadable(w)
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
		s.refuseUnreadable(w)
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
// that have one; a list or hash is refused.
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

// destroyTargetedSync stops the syncs of a bank connection or an account.
func (s *Server) destroyTargetedSync(w http.ResponseWriter, r *http.Request, req *writeRequest, bankConnectionID any, byConnection bool) {
	targets, ok := s.syncTargets(w, r, req, bankConnectionID, byConnection)
	if !ok {
		return
	}
	if err := s.cancelSyncs(r.Context(), targets); err != nil {
		internalError(w, r, err)
		return
	}
	s.renderTargetedSync(w, r, req.current, targets)
}
