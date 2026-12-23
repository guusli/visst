package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

var (
	userEditRequestFields = []string{"name", "date", "amount", "notes", "excluded", "one_time", "category_id", "merchant_id"}
	userEditEntryFields   = []string{"name", "date", "amount", "notes", "excluded"}
	// Entry::DESCRIPTIVE_ATTRIBUTES and DESCRIPTIVE_TRANSACTION_ATTRIBUTES.
	descriptiveEntryFields       = []string{"name", "notes"}
	descriptiveTransactionFields = []string{"category_id", "merchant_id"}
)

// updateTransaction is TransactionsController#update with Transaction::UserEdit#save!.
func (s *Server) updateTransaction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	if !permission(entry.Permission).annotate() {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	edit, err := s.requestedUserEdit(ctx, current, writeBodyFrom(ctx))
	if err != nil {
		s.writeParamFailure(w, r, err)
		return
	}
	details, err := s.transactionDetails(ctx, current, entry)
	if errors.Is(err, errServedByRails) {
		s.handToRails(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	if locked := difference(edit.fields(), details.Details.EditableFields); len(locked) > 0 {
		writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf(msgNotEditable, toSentence(locked)))
		return
	}
	syncs := accountSyncs{server: s, current: current}
	var followUp func(context.Context) error
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		followUp, err = s.saveUserEdit(ctx, s.queries.WithTx(tx), current, syncs, entry.ID, edit)
		return err
	})
	if s.writeEditFailure(w, r, err) {
		return
	}
	if err := followUp(ctx); err != nil {
		internalError(w, r, err)
		return
	}
	s.renderTransactionDetails(w, r, entry.ID)
}

// userEdit is what TransactionsController#update asks Transaction::UserEdit to save.
type userEdit struct {
	changes                 fieldChanges
	addTagIDs, removeTagIDs []string
}

func (e userEdit) tagsChanged() bool { return len(e.addTagIDs) > 0 || len(e.removeTagIDs) > 0 }

func (e userEdit) fields() []string {
	fields := slices.Clone(e.changes.fields)
	if e.tagsChanged() {
		fields = append(fields, "tag_ids")
	}
	return fields
}

func (s *Server) requestedUserEdit(ctx context.Context, current *Current, body writeBody) (userEdit, error) {
	changes, err := s.requestedChanges(ctx, current, body, userEditRequestFields)
	if err != nil {
		return userEdit{}, err
	}
	add, err := s.requestedTagIDs(ctx, current, body, "add_tag_ids")
	if err != nil {
		return userEdit{}, err
	}
	remove, err := s.requestedTagIDs(ctx, current, body, "remove_tag_ids")
	if err != nil {
		return userEdit{}, err
	}
	edit := userEdit{changes: changes, addTagIDs: add, removeTagIDs: remove}
	if len(edit.fields()) == 0 {
		return userEdit{}, invalidParam("body")
	}
	return edit, nil
}

// saveUserEdit is Transaction::UserEdit#save! inside the request's
// transaction. It returns what runs once that has committed: the account
// sync and the scheduled sync of a future entry.
func (s *Server) saveUserEdit(ctx context.Context, queries *store.Queries, current *Current, syncs accountSyncs, entryID string, edit userEdit) (func(context.Context) error, error) {
	now := time.Now()
	stamp := lockStamp(now, current.Location)
	entry, err := s.loadEntryEdit(ctx, queries, entryID)
	if err != nil {
		return nil, err
	}
	transaction, err := lockTransactionEdit(ctx, queries, entry.transactionID)
	if err != nil {
		return nil, err
	}
	transactionChanged := transaction.applyFields(edit.changes)
	if len(transactionChanged) > 0 {
		entry.written = true
	}
	entryChanged := entry.applyFields(edit.changes)
	if len(entryChanged) > 0 {
		entry.written = true
	}
	if err := entry.validate(current.Location); err != nil {
		return nil, err
	}
	mark := clearedMarkSave(edit, transaction, entryChanged, entry.userModified)
	if mark == markRaises {
		return nil, errServedByRails
	}
	if edit.changes.has("excluded") {
		if err := queries.ClearAutoExcludedPendingMark(ctx, transaction.id); err != nil {
			return nil, fmt.Errorf("clear auto-excluded mark: %w", err)
		}
	}
	if err := afterTransactionSave(ctx, queries, current, transaction, transactionChanged, now); err != nil {
		return nil, err
	}
	followUp := func(context.Context) error { return nil }
	if affectsBalances(entryChanged, transactionChanged) {
		followUp = entrySyncFollowUp(syncs, entry)
	}
	if err := entry.lockFields(entryChanged, stamp); err != nil {
		return nil, err
	}
	transactionLocks := transactionChanged
	if mark == markSavedByEntryLock {
		// The autosave replaced the transaction's saved changes with extra.
		transactionLocks = []string{"extra"}
		transaction.written = true
	}
	if err := transaction.lockFields(transactionLocks, stamp); err != nil {
		return nil, err
	}
	marks := !slices.Equal(edit.changes.fields, []string{"category_id"}) || edit.tagsChanged()
	if mark == markSavedByUserModified && marks {
		transaction.written = true
	}
	if edit.tagsChanged() {
		if err := s.mergeTagChanges(ctx, queries, current, transaction, edit, now, stamp); err != nil {
			return nil, err
		}
		entry.written = true
	}
	if marks {
		entry.markUserModified()
	}
	if err := transaction.save(ctx, queries, now); err != nil {
		return nil, err
	}
	return followUp, entry.save(ctx, queries, now)
}

// clearedMarkSave is when the loaded transaction's extra, left changed by
// Entry#clear_auto_excluded_pending_mark, gets saved. The entryable autosave
// runs before that callback, so the entry's next save carries it: the lock
// of its changed fields, else marking it user-modified. Before either,
// merge_tag_changes! calls lock! on the changed transaction, which raises.
type clearedMarkState int

const (
	markUntouched clearedMarkState = iota
	markSavedByEntryLock
	markRaises
	markSavedByUserModified
)

func clearedMarkSave(edit userEdit, transaction *transactionEdit, entryChanged []string, userModified bool) clearedMarkState {
	switch {
	case !edit.changes.has("excluded") || !transaction.autoExcludedMark:
		return markUntouched
	case len(entryChanged) > 0:
		return markSavedByEntryLock
	case edit.tagsChanged():
		return markRaises
	case !userModified:
		return markSavedByUserModified
	default:
		return markUntouched
	}
}

func (s *Server) mergeTagChanges(ctx context.Context, queries *store.Queries, current *Current, transaction *transactionEdit, edit userEdit, now time.Time, stamp string) error {
	existing, err := queries.TransactionTaggedIDs(ctx, &transaction.id)
	if err != nil {
		return fmt.Errorf("tags of %s: %w", transaction.id, err)
	}
	wanted := mergedTagIDs(existing, edit.addTagIDs, edit.removeTagIDs)
	if _, err := replaceTags(ctx, queries, current, transaction.id, wanted); err != nil {
		return err
	}
	return transaction.lockFields([]string{"tag_ids"}, stamp)
}

// Entry#saved_changes_affect_balances?
func affectsBalances(entryChanged, transactionChanged []string) bool {
	return len(difference(entryChanged, descriptiveEntryFields)) > 0 ||
		len(difference(transactionChanged, descriptiveTransactionFields)) > 0
}

// entrySyncFollowUp is Entry#sync_account_later after a save: the account
// syncs from the earliest date the entry had, and a future entry schedules
// its own sync.
func entrySyncFollowUp(syncs accountSyncs, entry *entryEdit) func(context.Context) error {
	start := entry.date
	if entry.dateBefore.Before(start.Time) {
		start = entry.dateBefore
	}
	return func(ctx context.Context) error {
		if err := syncs.syncFrom(ctx, entry.accountID, &start); err != nil {
			return err
		}
		return syncs.scheduleEntrySync(ctx, entry.id, entry.accountID, entry.date)
	}
}

// writeEditFailure answers a failed write: a validation error as Rails'
// RecordInvalid rescue does, a case left to Rails (after the rollback) by
// handing it over. It returns false when there was no failure.
func (s *Server) writeEditFailure(w http.ResponseWriter, r *http.Request, err error) bool {
	var invalid entryValidationError
	switch {
	case err == nil:
		return false
	case errors.As(err, &invalid):
		writeError(w, http.StatusUnprocessableEntity, invalid.message)
	case errors.Is(err, errServedByRails):
		s.handToRails(w, r)
	default:
		internalError(w, r, err)
	}
	return true
}

// renderTransactionDetails is TransactionJson#render_details after a write.
func (s *Server) renderTransactionDetails(w http.ResponseWriter, r *http.Request, entryID string) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entry, err := s.queries.TransactionEntry(ctx, store.TransactionEntryParams{EntryID: entryID, UserID: &current.User.ID})
	if err != nil {
		internalError(w, r, fmt.Errorf("reload entry %s: %w", entryID, err))
		return
	}
	details, err := s.transactionDetails(ctx, current, entry)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, details)
}

// unlockTransaction is TransactionsController#unlock with Entry#unlock_for_sync!.
func (s *Server) unlockTransaction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	if !permission(entry.Permission).update() {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	if _, err := s.transactionDetails(ctx, current, entry); err != nil {
		if errors.Is(err, errServedByRails) {
			s.handToRails(w, r)
			return
		}
		internalError(w, r, err)
		return
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return s.unlockForSync(ctx, s.queries.WithTx(tx), current, entry.ID)
	})
	if s.writeEditFailure(w, r, err) {
		return
	}
	s.renderTransactionDetails(w, r, entry.ID)
}

func (s *Server) unlockForSync(ctx context.Context, queries *store.Queries, current *Current, entryID string) error {
	now := time.Now()
	entry, err := s.loadEntryEdit(ctx, queries, entryID)
	if err != nil {
		return err
	}
	transaction, err := lockTransactionEdit(ctx, queries, entry.transactionID)
	if err != nil {
		return err
	}
	if err := entry.validate(current.Location); err != nil {
		return err
	}
	if entry.locked.clear() || entry.userModified || entry.importLocked {
		entry.userModified, entry.importLocked, entry.written = false, false, true
	}
	if transaction.locked.clear() {
		transaction.written, entry.written = true, true
	}
	if err := transaction.save(ctx, queries, now); err != nil {
		return err
	}
	return entry.save(ctx, queries, now)
}
