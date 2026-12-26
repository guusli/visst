package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgMergeNotPossible  = "These can't be merged. Only a pending transaction can be merged into a booked one on the same account."
	msgMergeNoSuggestion = "There's no suggested duplicate to dismiss."
	msgMergeFailed       = "The two couldn't be merged. Together they may have too many attachments."

	maxAttachmentsPerTransaction = 10
)

var notesParagraphBreak = regexp.MustCompile(`\n{2,}`)

// mergeDuplicate is TransactionDuplicatesController#create with
// Transaction#merge_into!: the pending entry goes, the booked one keeps
// what the user gave the pending one.
func (s *Server) mergeDuplicate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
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
	intoID, err := req.params.text("into_id")
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	postedID, err := s.mergeTarget(ctx, entry, intoID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !mergeable(entry) || postedID == "" {
		writeError(w, http.StatusUnprocessableEntity, msgMergeNotPossible)
		return
	}
	var posted *entryEdit
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		posted, err = s.mergeWithDuplicate(ctx, s.queries.WithTx(tx), current, entry, postedID)
		return err
	})
	if s.writeFailed(w, r, err) {
		return
	}
	if err := syncMergedEntry(ctx, accountSyncs{server: s, current: current}, posted); err != nil {
		internalError(w, r, err)
		return
	}
	s.renderTransactionDetails(w, r, postedID)
}

// syncMergedEntry is posted_entry.sync_account_later in merge_into!, on
// the record the controller found, which the merge saved through another
// instance: its account syncs from the date it had, and that date decides
// whether it schedules its own sync.
func syncMergedEntry(ctx context.Context, syncs accountSyncs, posted *entryEdit) error {
	date := posted.dateBefore
	if err := syncs.syncFrom(ctx, posted.accountID, &date); err != nil {
		return err
	}
	return syncs.scheduleEntrySync(ctx, posted.id, posted.accountID, date)
}

// mergeTarget is merge_candidates.unscope(:limit).find_by(id: into_id): a
// booked entry of the same account and currency; "" when there is none.
func (s *Server) mergeTarget(ctx context.Context, entry store.TransactionEntryRow, intoID string) (string, error) {
	id, ok := railsUUID(intoID)
	if !entry.Pending || !ok {
		return "", nil
	}
	postedID, err := s.queries.MergeCandidateEntry(ctx, store.MergeCandidateEntryParams{
		AccountID: entry.AccountID, EntryID: entry.ID, Currency: entry.Currency, IntoID: id,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("merge candidate %s: %w", id, err)
	}
	return postedID, nil
}

// mergeWithDuplicate is Transaction#merge_with_duplicate! for a posted
// entry the user picked. Moving attachments is left to Rails.
func (s *Server) mergeWithDuplicate(ctx context.Context, queries *store.Queries, current *Current, pending store.TransactionEntryRow, postedID string) (*entryEdit, error) {
	posted, err := s.lockMergePair(ctx, queries, pending, postedID)
	if err != nil {
		return nil, err
	}
	facts, err := queries.PendingMergeFacts(ctx, store.PendingMergeFactsParams{ID: pending.ID, PostedTransactionID: posted.transactionID})
	if err != nil {
		return nil, fmt.Errorf("pending entry %s: %w", pending.ID, err)
	}
	if facts.HasAttachments {
		return nil, errLeaveToRails
	}
	if facts.PostedAttachments > maxAttachmentsPerTransaction {
		return nil, unprocessableError(msgMergeFailed)
	}
	now := time.Now()
	if err := mergeIntoPostedTransaction(ctx, queries, current, facts, posted, now); err != nil {
		return nil, err
	}
	if err := carryOverTags(ctx, queries, deref(pending.TransactionID), posted.transactionID); err != nil {
		return nil, err
	}
	if err := mergeIntoPostedEntry(ctx, queries, current, pending, posted, now); err != nil {
		return nil, err
	}
	if err := destroyEntry(ctx, queries, pending.ID, now); err != nil {
		return nil, err
	}
	return posted, nil
}

// lockMergePair locks both transactions by id, then the pending and the
// posted entry, and loads the posted entry.
func (s *Server) lockMergePair(ctx context.Context, queries *store.Queries, pending store.TransactionEntryRow, postedID string) (*entryEdit, error) {
	posted, err := queries.EntryTransactionID(ctx, postedID)
	if err != nil {
		return nil, fmt.Errorf("posted entry %s: %w", postedID, err)
	}
	if _, err := queries.LockMergeTransactions(ctx, []string{deref(pending.TransactionID), deref(posted.EntryableID)}); err != nil {
		return nil, fmt.Errorf("lock transactions: %w", err)
	}
	for _, id := range []string{pending.ID, postedID} {
		if _, err := queries.LockEntry(ctx, id); err != nil {
			return nil, fmt.Errorf("lock entry %s: %w", id, err)
		}
	}
	return s.loadEntryEdit(ctx, queries, postedID)
}

// carryOverTags gives the posted transaction the pending one's tags it
// lacks, one insert each as to.tags << new_tags does.
func carryOverTags(ctx context.Context, queries *store.Queries, fromID, toID string) error {
	tagIDs, err := queries.CarryOverTagIDs(ctx, store.CarryOverTagIDsParams{FromTransactionID: &fromID, ToTransactionID: &toID})
	if err != nil {
		return fmt.Errorf("tags to carry over: %w", err)
	}
	for _, tagID := range tagIDs {
		err := queries.InsertTransactionTagging(ctx, store.InsertTransactionTaggingParams{TagID: tagID, TransactionID: &toID, Now: pgTimestamp(time.Now())})
		if err != nil {
			return fmt.Errorf("tag %s: %w", toID, err)
		}
	}
	return nil
}

// mergeIntoPostedTransaction records the merge in the posted transaction's
// extra when the pending entry came from a bank, and gives it the pending
// category unless the posted entry is protected from syncs.
func mergeIntoPostedTransaction(ctx context.Context, queries *store.Queries, current *Current, pending store.PendingMergeFactsRow, posted *entryEdit, now time.Time) error {
	changed := false
	if externalID := deref(pending.ExternalID); !rubyBlank(externalID) {
		record, err := json.Marshal(map[string]any{
			"merged_from_entry_id":    pending.ID,
			"merged_from_external_id": externalID,
			"merged_at":               now.In(current.Location).Format(time.RFC3339),
			"source":                  pending.Source,
		})
		if err != nil {
			return fmt.Errorf("merge record: %w", err)
		}
		if err := queries.AppendManualMerge(ctx, store.AppendManualMergeParams{ID: posted.transactionID, Record: record, Now: pgTimestamp(now)}); err != nil {
			return fmt.Errorf("record merge on %s: %w", posted.transactionID, err)
		}
		changed = true
	}
	if !posted.protectedFromSync() && pending.CategoryID != nil {
		updated, err := queries.SetMergedCategory(ctx, store.SetMergedCategoryParams{ID: posted.transactionID, CategoryID: pending.CategoryID, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("category of %s: %w", posted.transactionID, err)
		}
		if updated > 0 {
			changed = true
			if err := queries.SupersedeAutomaticCategoryClaims(ctx, posted.transactionID); err != nil {
				return fmt.Errorf("supersede category claims of %s: %w", posted.transactionID, err)
			}
		}
	}
	if !changed {
		return nil
	}
	if err := queries.TouchTransactionEntry(ctx, store.TouchTransactionEntryParams{TransactionID: &posted.transactionID, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("touch entry of %s: %w", posted.transactionID, err)
	}
	return nil
}

// mergeIntoPostedEntry gives the posted entry the pending date unless it is
// protected from syncs, adds the pending notes, and marks it user-modified.
func mergeIntoPostedEntry(ctx context.Context, queries *store.Queries, current *Current, pending store.TransactionEntryRow, posted *entryEdit, now time.Time) error {
	pendingRow, err := queries.WriteEntry(ctx, pending.ID)
	if err != nil {
		return fmt.Errorf("load entry %s: %w", pending.ID, err)
	}
	if !posted.protectedFromSync() && pgDate(pendingRow.Date).String() != posted.date.String() {
		posted.date = pgDate(pendingRow.Date)
		posted.written = true
	}
	notes := mergedNotes(posted.notes, pendingRow.Notes)
	if !sameNotes(notes, posted.notes) {
		posted.notes = notes
		posted.written = true
	}
	if posted.written {
		if err := posted.validate(current.Location); err != nil {
			return err
		}
	}
	posted.markUserModified()
	return posted.save(ctx, queries, now)
}

// Entry#protected_from_sync?
func (e *entryEdit) protectedFromSync() bool {
	return e.excluded || e.userModified || e.importLocked
}

// Transaction#merged_notes: the pending note is added as a paragraph unless
// its paragraphs are already among the posted note's, in order.
func mergedNotes(posted, pending *string) *string {
	if pending == nil || rubyBlank(*pending) {
		return posted
	}
	if posted == nil || rubyBlank(*posted) {
		return pending
	}
	postedParts := noteParagraphs(*posted)
	pendingParts := noteParagraphs(*pending)
	for start := 0; start+len(pendingParts) <= len(postedParts); start++ {
		if slices.Equal(postedParts[start:start+len(pendingParts)], pendingParts) {
			return posted
		}
	}
	merged := *posted + "\n\n" + *pending
	return &merged
}

// noteParagraphs is notes.split(/\n{2,}/).map(&:strip): Ruby's split drops
// trailing empty parts.
func noteParagraphs(notes string) []string {
	parts := notesParagraphBreak.Split(notes, -1)
	for len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	for i, part := range parts {
		parts[i] = rubyStrip(part)
	}
	return parts
}

func sameNotes(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// dismissDuplicate is TransactionDuplicatesController#dismiss with
// Transaction#dismiss_duplicate_suggestion!.
func (s *Server) dismissDuplicate(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	if !permission(entry.Permission).update() {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return dismissDuplicateSuggestion(ctx, s.queries.WithTx(tx), deref(entry.TransactionID))
	})
	if s.writeFailed(w, r, err) {
		return
	}
	s.renderTransactionDetails(w, r, entry.ID)
}

func dismissDuplicateSuggestion(ctx context.Context, queries *store.Queries, transactionID string) error {
	raw, err := queries.PotentialPostedMatch(ctx, transactionID)
	if err != nil {
		return fmt.Errorf("duplicate suggestion of %s: %w", transactionID, err)
	}
	var suggestion any
	if raw != nil {
		if err := json.Unmarshal(raw, &suggestion); err != nil {
			return fmt.Errorf("duplicate suggestion of %s: %w", transactionID, err)
		}
	}
	if !paramPresent(suggestion) {
		return unprocessableError(msgMergeNoSuggestion)
	}
	if _, ok := suggestion.(map[string]any); !ok {
		return errLeaveToRails
	}
	now := pgTimestamp(time.Now())
	dismissed, err := queries.DismissPotentialPostedMatch(ctx, store.DismissPotentialPostedMatchParams{ID: transactionID, Now: now})
	if err != nil {
		return fmt.Errorf("dismiss duplicate suggestion of %s: %w", transactionID, err)
	}
	if dismissed == 0 {
		return nil
	}
	if err := queries.TouchTransactionEntry(ctx, store.TouchTransactionEntryParams{TransactionID: &transactionID, Now: now}); err != nil {
		return fmt.Errorf("touch entry of %s: %w", transactionID, err)
	}
	return nil
}
