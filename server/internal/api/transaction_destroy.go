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

// destroyTransaction is TransactionsController#destroy: Entry#destroy!, then
// Entry#sync_account_later.
func (s *Server) destroyTransaction(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	if !permission(entry.Permission).update() || entry.ParentEntryID != nil {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		return destroyEntry(ctx, s.queries.WithTx(tx), entry.ID, time.Now())
	})
	if s.writeFailed(w, r, err) {
		return
	}
	syncs := accountSyncs{server: s, current: current}
	if err := syncs.syncFrom(ctx, entry.AccountID, nil); err != nil {
		internalError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// bulkDestroyTransactions is TransactionsController#bulk_delete with
// Transaction::BulkEdit#destroy!: entries in accounts the user may write to,
// split parts left out, then a sync of each account.
func (s *Server) bulkDestroyTransactions(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entryIDs, err := s.bulkEntryIDs(ctx, current, req.params)
	if err != nil {
		s.writeFailed(w, r, err)
		return
	}
	var accounts []string
	count := 0
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.queries.WithTx(tx)
		writable, err := queries.WritableAccountIDs(ctx, store.WritableAccountIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
		if err != nil {
			return fmt.Errorf("writable accounts: %w", err)
		}
		entries, err := queries.BulkDestroyableEntries(ctx, store.BulkDestroyableEntriesParams{
			FamilyID: current.Family.ID, AccountIds: writable, EntryIds: entryIDs,
		})
		if err != nil {
			return fmt.Errorf("bulk destroyable entries: %w", err)
		}
		now := time.Now()
		for _, entry := range entries {
			if err := destroyEntry(ctx, queries, entry.ID, now); err != nil {
				return err
			}
			if !slices.Contains(accounts, entry.AccountID) {
				accounts = append(accounts, entry.AccountID)
			}
		}
		count = len(entries)
		return nil
	})
	if s.writeFailed(w, r, err) {
		return
	}
	syncs := accountSyncs{server: s, current: current}
	for _, accountID := range accounts {
		if err := syncs.syncLater(ctx, accountID, nil); err != nil {
			internalError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, countJSON{Count: count})
}

// destroyEntry is Entry#destroy with its dependents: split parts, its
// enrichments and its transaction. Attachments (Active Storage purges them
// in a job) are left to Rails.
func destroyEntry(ctx context.Context, queries *store.Queries, entryID string, now time.Time) error {
	facts, err := queries.DestroyEntryFacts(ctx, entryID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("entry %s: %w", entryID, err)
	}
	if deref(facts.EntryableType) != "Transaction" || facts.EntryableID == nil {
		return fmt.Errorf("entry %s is not a transaction's", entryID)
	}
	for _, childID := range facts.ChildIds {
		if err := destroyEntry(ctx, queries, childID, now); err != nil {
			return err
		}
	}
	if err := queries.DeleteDataEnrichments(ctx, store.DeleteDataEnrichmentsParams{EnrichableType: "Entry", EnrichableID: entryID}); err != nil {
		return fmt.Errorf("delete enrichments of entry %s: %w", entryID, err)
	}
	if err := queries.DeleteEntry(ctx, entryID); err != nil {
		return fmt.Errorf("delete entry %s: %w", entryID, err)
	}
	return destroyTransactionRecord(ctx, queries, *facts.EntryableID, now)
}

// destroyTransactionRecord is Transaction#destroy once its entry is gone.
func destroyTransactionRecord(ctx context.Context, queries *store.Queries, transactionID string, now time.Time) error {
	if err := queries.DeleteAllTransactionTaggings(ctx, &transactionID); err != nil {
		return fmt.Errorf("delete taggings of %s: %w", transactionID, err)
	}
	if err := queries.DeleteDataEnrichments(ctx, store.DeleteDataEnrichmentsParams{EnrichableType: "Transaction", EnrichableID: transactionID}); err != nil {
		return fmt.Errorf("delete enrichments of %s: %w", transactionID, err)
	}
	transfers, err := queries.TransactionTransfersForDestroy(ctx, transactionID)
	if err != nil {
		return fmt.Errorf("transfers of %s: %w", transactionID, err)
	}
	for _, transfer := range transfers {
		if err := destroyTransfer(ctx, queries, transfer, now); err != nil {
			return err
		}
	}
	if err := queries.DeleteRejectedTransfers(ctx, transactionID); err != nil {
		return fmt.Errorf("delete rejected transfers of %s: %w", transactionID, err)
	}
	if err := queries.DeleteTransaction(ctx, transactionID); err != nil {
		return fmt.Errorf("delete transaction %s: %w", transactionID, err)
	}
	return nil
}

// destroyTransfer is Transfer#destroy when one leg is deleted: its fee
// transactions go, and the other leg gets its standalone state back
// (Transfer#release_transactions).
func destroyTransfer(ctx context.Context, queries *store.Queries, transfer store.TransactionTransfersForDestroyRow, now time.Time) error {
	if transfer.HasFees {
		if err := destroyTransferFees(ctx, queries, transfer.ID, now); err != nil {
			return err
		}
	}
	if transfer.Status != "pending" {
		other := transfer.OtherTransactionID
		released, err := queries.ReleaseTransferLegKind(ctx, store.ReleaseTransferLegKindParams{ID: other, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("release transaction %s: %w", other, err)
		}
		if released > 0 {
			if err := queries.TouchTransactionEntry(ctx, store.TouchTransactionEntryParams{TransactionID: &other, Now: pgTimestamp(now)}); err != nil {
				return fmt.Errorf("touch entry of %s: %w", other, err)
			}
		}
		err = queries.ClearTransactionEntryIdempotencyKey(ctx, store.ClearTransactionEntryIdempotencyKeyParams{TransactionID: &other, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("clear idempotency key of %s: %w", other, err)
		}
	}
	if err := queries.DeleteTransfer(ctx, transfer.ID); err != nil {
		return fmt.Errorf("delete transfer %s: %w", transfer.ID, err)
	}
	return nil
}
