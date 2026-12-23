package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

const msgOpeningBalance = "The opening balance can be changed, but not deleted."

// createBalanceUpdate is BalanceUpdatesController#create: a balance already
// set on that date is replaced.
func (s *Server) createBalanceUpdate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.accessibleAccountForWrite(w, r, req)
	if !ok {
		return
	}
	if !mayEditAccount(row.OwnerID, row.SharePermission, req.current) {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	if row.Linked {
		writeError(w, http.StatusUnprocessableEntity, msgSyncedAccount)
		return
	}
	date, amount, err := createBalanceUpdateParams(req)
	if s.answerParamError(w, r, req, err) {
		return
	}
	if s.jobs == nil || row.Currency == nil || !knownAccountable(row.AccountableType) {
		s.handToRails(w, r, req.body)
		return
	}
	account := valuationAccount{ID: row.ID, AccountableType: *row.AccountableType, Currency: *row.Currency}
	target := syncable{Type: "Account", ID: row.ID, FamilyID: row.FamilyID}
	syncIDs, err := s.reconcileAndSync(ctx, req.current, account, target, nil, amount, date)
	if s.answerWriteError(w, r, err) {
		return
	}
	if err := s.enqueueSyncJobs(ctx, req.current, syncIDs); err != nil {
		internalError(w, r, err)
		return
	}
	entry, err := findValuationOnDate(ctx, s.queries, row.ID, date)
	if err == nil && entry == nil {
		err = fmt.Errorf("no valuation on %s after it was saved", date)
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	s.writeBalanceUpdate(w, r, http.StatusCreated, entry.ID)
}

func createBalanceUpdateParams(req *writeRequest) (Date, decimal.Decimal, error) {
	date, err := req.params.pastDate("date", req.current)
	if err != nil {
		return date, decimal.Decimal{}, err
	}
	amount, err := req.params.amount("amount")
	return date, amount, err
}

// answerParamError answers an InvalidParam, or hands the request to Rails
// for a value Go does not read as Ruby does.
func (s *Server) answerParamError(w http.ResponseWriter, r *http.Request, req *writeRequest, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, errLeaveToRails):
		s.handToRails(w, r, req.body)
	case !writeParamError(w, err):
		internalError(w, r, err)
	}
	return true
}

// answerWriteError answers a failed write: a validation failure is the
// manager's error message, anything else a server error.
func (s *Server) answerWriteError(w http.ResponseWriter, r *http.Request, err error) bool {
	var invalid validationError
	switch {
	case err == nil:
		return false
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, invalid.message)
	default:
		internalError(w, r, err)
	}
	return true
}

// reconcileAndSync is Account::Reconcileable: the reconciliation, then
// sync_later once it succeeded.
func (s *Server) reconcileAndSync(ctx context.Context, current *Current, account valuationAccount, target syncable, existing *valuationEntry, amount decimal.Decimal, date Date) ([]string, error) {
	now := time.Now()
	var syncID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		if _, err := reconcileBalance(ctx, q, account, existing, amount, date, current, now); err != nil {
			return err
		}
		var err error
		syncID, err = syncLater(ctx, q, target, now)
		return err
	})
	return []string{syncID}, err
}

// balanceUpdateForWrite is BalanceUpdatesController#entry. ok is false when
// the request was answered or handed to Rails.
func (s *Server) balanceUpdateForWrite(w http.ResponseWriter, r *http.Request, req *writeRequest) (store.GetAccessibleBalanceUpdateRow, bool) {
	id, kind := pathRecordID(r, "id")
	var row store.GetAccessibleBalanceUpdateRow
	switch kind {
	case idForRails:
		s.handToRails(w, r, req.body)
		return row, false
	case idNoMatch:
		writeError(w, http.StatusNotFound, msgNotFound)
		return row, false
	}
	row, err := s.queries.GetAccessibleBalanceUpdate(r.Context(), store.GetAccessibleBalanceUpdateParams{
		EntryID: id, FamilyID: req.current.Family.ID, UserID: req.current.User.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, msgNotFound)
		return row, false
	}
	if err != nil {
		internalError(w, r, fmt.Errorf("load balance update: %w", err))
		return row, false
	}
	if !mayEditAccount(row.OwnerID, row.SharePermission, req.current) {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return row, false
	}
	return row, true
}

// updateBalanceUpdate is BalanceUpdatesController#update.
func (s *Server) updateBalanceUpdate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.balanceUpdateForWrite(w, r, req)
	if !ok {
		return
	}
	entry, err := balanceUpdateEntry(row)
	if err != nil {
		internalError(w, r, err)
		return
	}
	change, err := requestedBalanceUpdate(req, entry)
	if s.answerParamError(w, r, req, err) {
		return
	}
	reconciles := !change.date.Equal(entry.Date.Time) || !change.amount.Equal(entry.Amount)
	if reconciles && (s.jobs == nil || row.AccountCurrency == nil || !knownAccountable(row.AccountableType)) {
		s.handToRails(w, r, req.body)
		return
	}
	var syncIDs []string
	if reconciles {
		account := valuationAccount{ID: row.AccountID, AccountableType: deref(row.AccountableType), Currency: deref(row.AccountCurrency)}
		target := syncable{Type: "Account", ID: row.AccountID, FamilyID: row.FamilyID}
		syncIDs, err = s.reconcileAndSync(ctx, req.current, account, target, &entry, change.amount, change.date)
		if s.answerWriteError(w, r, err) {
			return
		}
	}
	if err := s.saveBalanceUpdateNotes(ctx, row, change); err != nil {
		internalError(w, r, err)
		return
	}
	if err := s.enqueueSyncJobs(ctx, req.current, syncIDs); err != nil {
		internalError(w, r, err)
		return
	}
	s.writeBalanceUpdate(w, r, http.StatusOK, row.ID)
}

type balanceUpdateChange struct {
	date     Date
	amount   decimal.Decimal
	hasNotes bool
	notes    *string
}

func requestedBalanceUpdate(req *writeRequest, entry valuationEntry) (balanceUpdateChange, error) {
	change := balanceUpdateChange{date: entry.Date, amount: entry.Amount}
	var err error
	if req.params.has("date") {
		if change.date, err = req.params.pastDate("date", req.current); err != nil {
			return change, err
		}
	}
	if req.params.has("amount") {
		if change.amount, err = req.params.amount("amount"); err != nil {
			return change, err
		}
	}
	if req.params.has("notes") {
		notes, err := req.params.text("notes")
		if err != nil {
			return change, err
		}
		change.hasNotes, change.notes = true, rubyPresence(&notes)
	}
	return change, nil
}

func balanceUpdateEntry(row store.GetAccessibleBalanceUpdateRow) (valuationEntry, error) {
	amount, err := decimal.NewFromString(row.Amount)
	if err != nil {
		return valuationEntry{}, fmt.Errorf("balance update amount %q: %w", row.Amount, err)
	}
	return valuationEntry{
		ID: row.ID, Date: Date{row.Date.Time}, Amount: amount, Currency: row.Currency, Name: row.Name, Kind: row.Kind,
	}, nil
}

// saveBalanceUpdateNotes is entry.update!(notes:), which writes only a change.
func (s *Server) saveBalanceUpdateNotes(ctx context.Context, row store.GetAccessibleBalanceUpdateRow, change balanceUpdateChange) error {
	if !change.hasNotes || sameOptional(change.notes, row.Notes) {
		return nil
	}
	err := s.queries.UpdateEntryNotes(ctx, store.UpdateEntryNotesParams{ID: row.ID, Notes: change.notes, Now: pgTimestamp(time.Now())})
	if err != nil {
		return fmt.Errorf("update notes: %w", err)
	}
	return nil
}

func (s *Server) writeBalanceUpdate(w http.ResponseWriter, r *http.Request, status int, entryID string) {
	row, err := s.queries.GetBalanceUpdateForJSON(r.Context(), entryID)
	if err != nil {
		internalError(w, r, fmt.Errorf("load balance update: %w", err))
		return
	}
	amount, err := rubyMoney(row.Amount)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, status, map[string]any{"balance_update": balanceUpdateJSON{
		ID: row.ID, Date: optionalDate(row.Date), Amount: amount, Currency: row.Currency,
		Notes: deref(row.Notes), Opening: row.Kind == "opening_anchor",
	}})
}

// destroyBalanceUpdate is BalanceUpdatesController#destroy, then
// Entry#sync_account_later once the delete commits.
func (s *Server) destroyBalanceUpdate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	row, ok := s.balanceUpdateForWrite(w, r, req)
	if !ok {
		return
	}
	if row.Kind == "opening_anchor" {
		writeError(w, http.StatusUnprocessableEntity, msgOpeningBalance)
		return
	}
	if s.jobs == nil || row.HasChildren {
		s.handToRails(w, r, req.body)
		return
	}
	err := s.inTx(ctx, func(q *store.Queries) error { return destroyValuationEntry(ctx, q, row) })
	if err != nil {
		internalError(w, r, err)
		return
	}
	target := syncable{Type: "Account", ID: row.AccountID, FamilyID: row.FamilyID}
	if err := s.syncAccountFrom(ctx, req.current, target); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// destroyValuationEntry is entry.destroy!: its data enrichments, the entry,
// then the valuation and the valuation's data enrichments.
func destroyValuationEntry(ctx context.Context, q *store.Queries, row store.GetAccessibleBalanceUpdateRow) error {
	steps := []func() error{
		func() error {
			return q.DeleteDataEnrichments(ctx, store.DeleteDataEnrichmentsParams{EnrichableType: "Entry", EnrichableID: row.ID})
		},
		func() error { return q.DeleteEntry(ctx, row.ID) },
		func() error {
			return q.DeleteDataEnrichments(ctx, store.DeleteDataEnrichmentsParams{EnrichableType: "Valuation", EnrichableID: row.ValuationID})
		},
		func() error { return q.DeleteValuation(ctx, row.ValuationID) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return fmt.Errorf("destroy balance update %s: %w", row.ID, err)
		}
	}
	return nil
}

// syncAccountFrom is Entry.sync_account_from without a window: a running
// sync of the account is flagged for a full resync, otherwise the account
// syncs.
func (s *Server) syncAccountFrom(ctx context.Context, current *Current, target syncable) error {
	now := time.Now()
	var syncID string
	err := s.inTx(ctx, func(q *store.Queries) error {
		flagged, err := flagRunningSync(ctx, q, target, now)
		if err != nil || flagged {
			return err
		}
		syncID, err = syncLater(ctx, q, target, now)
		return err
	})
	if err != nil {
		return err
	}
	return s.enqueueSyncJobs(ctx, current, []string{syncID})
}

func flagRunningSync(ctx context.Context, q *store.Queries, target syncable, now time.Time) (bool, error) {
	id, err := q.FindRunningAccountSync(ctx, store.FindRunningAccountSyncParams{
		AccountID: target.ID, VisibleAfter: pgTimestamp(now.Add(-syncVisibleFor)),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find running sync: %w", err)
	}
	running, err := q.LockSyncForFlag(ctx, id)
	if err != nil {
		return false, fmt.Errorf("lock running sync: %w", err)
	}
	if deref(running.Status) != "syncing" {
		return false, nil
	}
	if !running.FullResyncRequested {
		if err := q.RequestFullResync(ctx, store.RequestFullResyncParams{ID: id, Now: pgTimestamp(now)}); err != nil {
			return false, fmt.Errorf("flag running sync: %w", err)
		}
	}
	return true, touchFamilySyncActivity(ctx, q, target, now)
}
