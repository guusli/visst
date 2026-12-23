package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const maxBulkTransactions = 100

var (
	bulkRequestFields = []string{"name", "date", "notes", "category_id", "merchant_id"}
	// AccountShare::ANNOTATE_ENTRY_ATTRIBUTES and ANNOTATE_TRANSACTION_ATTRIBUTES.
	annotateFields = []string{"notes", "category_id", "merchant_id"}
)

type countJSON struct {
	Count int `json:"count"`
}

// bulkUpdateTransactions is TransactionsController#bulk_update with
// Transaction::BulkEdit#update!.
func (s *Server) bulkUpdateTransactions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current := currentFrom(ctx)
	body := writeBodyFrom(ctx)
	edit, err := s.requestedBulkEdit(ctx, current, body)
	if err != nil {
		s.writeParamFailure(w, r, err)
		return
	}
	entryIDs, err := s.bulkEntryIDs(ctx, current, body)
	if err != nil {
		s.writeParamFailure(w, r, err)
		return
	}
	run := &bulkUpdate{server: s, current: current, edit: edit, now: time.Now()}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return run.update(ctx, s.queries.WithTx(tx), entryIDs)
	})
	if s.writeEditFailure(w, r, err) {
		return
	}
	if err := run.followUp(ctx); err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, countJSON{Count: run.count})
}

// bulkEdit is what bulk_update asks for: changes for Entry.bulk_update!, and
// tags when the body has tag_ids.
type bulkEdit struct {
	changes    fieldChanges
	updateTags bool
	tagIDs     []string
}

func (s *Server) requestedBulkEdit(ctx context.Context, current *Current, body writeBody) (bulkEdit, error) {
	changes, err := s.requestedChanges(ctx, current, body, bulkRequestFields)
	if err != nil {
		return bulkEdit{}, err
	}
	edit := bulkEdit{changes: changes}
	if body.has("tag_ids") {
		if edit.tagIDs, err = s.requestedTagIDs(ctx, current, body, "tag_ids"); err != nil {
			return bulkEdit{}, err
		}
		edit.updateTags = true
	}
	if len(changes.fields) == 0 && !edit.updateTags {
		return bulkEdit{}, invalidParam("body")
	}
	for _, field := range changes.fields {
		if blankChange(changes.values[field]) {
			return bulkEdit{}, invalidParam(field)
		}
	}
	return edit, nil
}

func blankChange(value any) bool {
	switch v := value.(type) {
	case *string:
		return v == nil
	case string:
		return rubyBlank(v)
	default:
		return false
	}
}

// bulkEntryIDs is TransactionsController#bulk_edit: the accessible
// transaction entries among transaction_ids.
func (s *Server) bulkEntryIDs(ctx context.Context, current *Current, body writeBody) ([]string, error) {
	ids, err := body.list("transaction_ids")
	if err != nil {
		return nil, err
	}
	if len(ids) < 1 || len(ids) > maxBulkTransactions {
		return nil, invalidParam("transaction_ids")
	}
	cast := []string{}
	for _, id := range ids {
		if uuid, ok := railsUUID(id); ok {
			cast = append(cast, uuid)
		}
	}
	found, err := s.queries.AccessibleTransactionEntryIDs(ctx, store.AccessibleTransactionEntryIDsParams{
		FamilyID: current.Family.ID, UserID: &current.User.ID, EntryIds: cast,
	})
	if err != nil {
		return nil, fmt.Errorf("accessible entries: %w", err)
	}
	return found, nil
}

type bulkUpdate struct {
	server  *Server
	current *Current
	edit    bulkEdit
	now     time.Time
	count   int
	// Account => earliest date an entry moved from or to, in the order
	// Rails first meets each account.
	syncAccounts []string
	syncStarts   map[string]Date
	scheduled    []store.ScheduledSyncCandidatesRow
}

// update is Transaction::BulkEdit#update!: owners and full_control shares
// change every field, read_write shares only annotate.
func (b *bulkUpdate) update(ctx context.Context, queries *store.Queries, entryIDs []string) error {
	rows, err := queries.BulkEditableEntries(ctx, store.BulkEditableEntriesParams{
		FamilyID: b.current.Family.ID, UserID: &b.current.User.ID, EntryIds: entryIDs,
	})
	if err != nil {
		return fmt.Errorf("bulk editable entries: %w", err)
	}
	full, annotate := []string{}, []string{}
	for _, row := range rows {
		if row.Writable && !slices.Contains(full, row.ID) {
			full = append(full, row.ID)
		}
	}
	for _, row := range rows {
		if !slices.Contains(full, row.ID) && !slices.Contains(annotate, row.ID) {
			annotate = append(annotate, row.ID)
		}
	}
	if err := lockForBulkUpdate(ctx, queries, append(slices.Clone(full), annotate...)); err != nil {
		return err
	}
	b.syncStarts = map[string]Date{}
	if err := b.updateEntries(ctx, queries, full, b.edit); err != nil {
		return err
	}
	return b.updateEntries(ctx, queries, annotate, b.edit.annotateOnly())
}

func (e bulkEdit) annotateOnly() bulkEdit {
	sliced := bulkEdit{changes: fieldChanges{values: map[string]any{}}, updateTags: e.updateTags, tagIDs: e.tagIDs}
	for _, field := range e.changes.fields {
		if slices.Contains(annotateFields, field) {
			sliced.changes.set(field, e.changes.values[field])
		}
	}
	return sliced
}

// Entry.lock_for_bulk_update!
func lockForBulkUpdate(ctx context.Context, queries *store.Queries, entryIDs []string) error {
	if len(entryIDs) == 0 {
		return nil
	}
	if _, err := queries.LockBulkTransactions(ctx, entryIDs); err != nil {
		return fmt.Errorf("lock transactions: %w", err)
	}
	if _, err := queries.LockBulkEntries(ctx, entryIDs); err != nil {
		return fmt.Errorf("lock entries: %w", err)
	}
	return nil
}

// updateEntries is Entry.bulk_update! on one permission group.
func (b *bulkUpdate) updateEntries(ctx context.Context, queries *store.Queries, ids []string, edit bulkEdit) error {
	if len(ids) == 0 || (len(edit.changes.fields) == 0 && !edit.updateTags) {
		return nil
	}
	ids = slices.Clone(ids)
	sort.Strings(ids)
	transferLegs, err := b.transferLegs(ctx, queries, ids, edit)
	if err != nil {
		return err
	}
	rescheduled := []string{}
	for _, id := range ids {
		moved, err := b.updateEntry(ctx, queries, id, edit, transferLegs)
		if err != nil {
			return err
		}
		if moved {
			rescheduled = append(rescheduled, id)
		}
	}
	if len(rescheduled) == 0 {
		return nil
	}
	candidates, err := queries.ScheduledSyncCandidates(ctx, store.ScheduledSyncCandidatesParams{
		EntryIds: rescheduled, Since: today(b.current.Location).addDays(-1).pg(),
	})
	if err != nil {
		return fmt.Errorf("scheduled sync candidates: %w", err)
	}
	b.scheduled = append(b.scheduled, candidates...)
	return nil
}

// transferLegs are the entries whose transaction is a leg of a transfer,
// with whether its category is editable, when the edit needs to know.
func (b *bulkUpdate) transferLegs(ctx context.Context, queries *store.Queries, ids []string, edit bulkEdit) (map[string]bool, error) {
	legs := map[string]bool{}
	if !edit.changes.has("date") && !edit.changes.has("category_id") && !edit.changes.has("merchant_id") {
		return legs, nil
	}
	legIDs, err := queries.TransferLegEntryIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("transfer legs: %w", err)
	}
	if len(legIDs) == 0 {
		return legs, nil
	}
	loader, err := b.server.newTransactionLoader(ctx, b.current)
	if err != nil {
		return nil, err
	}
	loader.queries = queries
	for _, id := range legIDs {
		entry, err := queries.WriteEntry(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("transfer leg %s: %w", id, err)
		}
		transaction, err := loader.one(ctx, deref(entry.TransactionID))
		if err != nil {
			return nil, err
		}
		legs[id] = transaction != nil && transaction.categoryEditable
	}
	return legs, nil
}

// updateEntry is one entry of Entry.bulk_update!. It tells whether the
// entry's date moved.
func (b *bulkUpdate) updateEntry(ctx context.Context, queries *store.Queries, id string, edit bulkEdit, transferLegs map[string]bool) (bool, error) {
	location := b.current.Location
	stamp := lockStamp(b.now, location)
	entry, err := b.server.loadEntryEdit(ctx, queries, id)
	if err != nil {
		return false, err
	}
	transaction, err := lockTransactionEdit(ctx, queries, entry.transactionID)
	if err != nil {
		return false, err
	}
	changes := entryBulkChanges(entry, edit.changes, transferLegs)
	var entryChanged, transactionChanged []string
	changed, moved := false, false
	if len(changes.fields) > 0 {
		transactionChanged = transaction.applyFields(changes)
		if len(transactionChanged) > 0 {
			entry.written = true
		}
		entryChanged = entry.applyFields(changes)
		if len(entryChanged) > 0 {
			entry.written = true
		}
		if err := entry.validate(location); err != nil {
			return false, err
		}
		if err := afterTransactionSave(ctx, queries, b.current, transaction, transactionChanged, b.now); err != nil {
			return false, err
		}
		changed = true
		if slices.Contains(entryChanged, "date") {
			moved = true
			b.widenSync(entry)
		}
	}
	if edit.updateTags {
		tags, err := replaceTags(ctx, queries, b.current, transaction.id, edit.tagIDs)
		if err != nil {
			return false, err
		}
		transactionChanged = nil
		if len(tags) > 0 {
			if err := transaction.lockFields([]string{"tag_ids"}, stamp); err != nil {
				return false, err
			}
			transactionChanged = []string{"locked_attributes"}
			entryChanged = nil
			entry.written = true
		}
		changed = true
	}
	if !changed {
		return moved, nil
	}
	if err := b.lockAndMark(entry, transaction, entryChanged, transactionChanged, stamp); err != nil {
		return false, err
	}
	b.count++
	if err := transaction.save(ctx, queries, b.now); err != nil {
		return false, err
	}
	return moved, entry.save(ctx, queries, b.now)
}

// lockAndMark is lock_saved_attributes! and mark_user_modified! after a
// bulk change; the entry's validations run on each of its saves.
func (b *bulkUpdate) lockAndMark(entry *entryEdit, transaction *transactionEdit, entryChanged, transactionChanged []string, stamp string) error {
	if len(entryChanged) > 0 || !entry.userModified {
		if err := entry.validate(b.current.Location); err != nil {
			return err
		}
	}
	if err := entry.lockFields(entryChanged, stamp); err != nil {
		return err
	}
	if err := transaction.lockFields(transactionChanged, stamp); err != nil {
		return err
	}
	if len(transactionChanged) > 0 {
		entry.written = true
	}
	entry.markUserModified()
	return nil
}

// entryBulkChanges is the attributes Entry.bulk_update! gives one entry: a
// split part keeps its date, and a transfer leg keeps its date and takes
// only a category, if its category is editable.
func entryBulkChanges(entry *entryEdit, changes fieldChanges, transferLegs map[string]bool) fieldChanges {
	categoryEditable, transferLeg := transferLegs[entry.id]
	result := fieldChanges{values: map[string]any{}}
	for _, field := range []string{"date", "notes", "name", "category_id", "merchant_id"} {
		if !changes.has(field) {
			continue
		}
		if field == "date" && (entry.parentEntryID != nil || transferLeg) {
			continue
		}
		if transferLeg && (field == "merchant_id" || (field == "category_id" && !categoryEditable)) {
			continue
		}
		result.set(field, changes.values[field])
	}
	return result
}

func (b *bulkUpdate) widenSync(entry *entryEdit) {
	start := entry.date
	if entry.dateBefore.Before(start.Time) {
		start = entry.dateBefore
	}
	current, ok := b.syncStarts[entry.accountID]
	if !ok {
		b.syncAccounts = append(b.syncAccounts, entry.accountID)
	}
	if !ok || start.Before(current.Time) {
		b.syncStarts[entry.accountID] = start
	}
}

// followUp runs what Entry.bulk_update! leaves for after the commit: a sync
// of each account whose entries moved, then their scheduled syncs.
func (b *bulkUpdate) followUp(ctx context.Context) error {
	syncs := accountSyncs{server: b.server, current: b.current}
	for _, accountID := range b.syncAccounts {
		start := b.syncStarts[accountID]
		if err := syncs.syncFrom(ctx, accountID, &start); err != nil {
			return err
		}
	}
	for _, candidate := range b.scheduled {
		if err := syncs.scheduleEntrySync(ctx, candidate.ID, candidate.AccountID, pgDate(candidate.Date)); err != nil {
			return err
		}
	}
	return nil
}
