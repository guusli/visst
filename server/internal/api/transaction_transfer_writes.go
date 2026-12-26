package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgTransferNotPossible = "These can't be linked as a transfer. Reload and try again."
	msgTransferNotLinked   = "This transaction isn't part of a transfer."

	pendingTransferMaxDays   = 4
	confirmedTransferMaxDays = 30
)

// linkTransfer is TransactionTransfersController#create with
// Transaction::TransferLink#link! and #link_to_account!.
func (s *Server) linkTransfer(w http.ResponseWriter, r *http.Request, req *writeRequest) {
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
	otherID, linksOther := req.params["transaction_id"].(string)
	accountID, addsSide := req.params["account_id"].(string)
	linksOther = linksOther && req.params["account_id"] == nil
	addsSide = addsSide && req.params["transaction_id"] == nil
	if !linksOther && !addsSide {
		writeInvalidParam(w, "body")
		return
	}
	details, err := s.transactionDetails(ctx, current, entry)
	if errors.Is(err, errLeaveToRails) {
		s.handWriteToRails(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	var synced []string
	if linksOther {
		synced, err = s.linkOther(ctx, current, entry, details.Details, otherID)
	} else {
		synced, err = s.linkToAccount(ctx, current, entry, details.Details, accountID)
	}
	if s.writeFailed(w, r, err) {
		return
	}
	if err := s.syncTransferAccounts(ctx, current, synced); err != nil {
		internalError(w, r, err)
		return
	}
	s.renderTransactionDetails(w, r, entry.ID)
}

// linkOther is Transaction::TransferLink#link!: confirms the suggested
// match, or links one of the candidates.
func (s *Server) linkOther(ctx context.Context, current *Current, entry store.TransactionEntryRow, details detailsJSON, otherID string) ([]string, error) {
	transactionID := deref(entry.TransactionID)
	if transfer := details.Transfer; transfer != nil {
		if !transfer.CanConfirm || transfer.Other.ID != otherID {
			return nil, unprocessableError(msgTransferNotPossible)
		}
		return s.confirmSuggestedTransfer(ctx, current, transactionID)
	}
	if !details.CanLinkTransfer {
		return nil, unprocessableError(msgTransferNotPossible)
	}
	counterpart, err := s.transferCandidateTransaction(ctx, current, entry, otherID)
	if err != nil {
		return nil, err
	}
	if counterpart == "" {
		return nil, unprocessableError(msgTransferNotPossible)
	}
	inflow, outflow := transactionID, counterpart
	if !entry.Negative {
		inflow, outflow = counterpart, transactionID
	}
	return s.confirmNewTransfer(ctx, current, inflow, outflow)
}

// transferCandidateTransaction is the transaction of the candidate whose
// entry id is otherID, compared as Ruby compares strings; "" when none is.
func (s *Server) transferCandidateTransaction(ctx context.Context, current *Current, entry store.TransactionEntryRow, otherID string) (string, error) {
	targets, err := s.queries.TransferTargetAccounts(ctx, store.TransferTargetAccountsParams{FamilyID: current.Family.ID, UserID: &current.User.ID, AccountID: entry.AccountID})
	if err != nil {
		return "", fmt.Errorf("transfer target accounts: %w", err)
	}
	accounts := make([]accountNameJSON, 0, len(targets))
	for _, target := range targets {
		accounts = append(accounts, accountNameJSON{ID: target.ID, Name: target.Name})
	}
	counterparts, err := s.transferCounterparts(ctx, current, entry, accounts)
	if err != nil || len(counterparts) == 0 {
		return "", err
	}
	rows, err := s.queries.TransactionEntryIDs(ctx, counterparts)
	if err != nil {
		return "", fmt.Errorf("candidate entries: %w", err)
	}
	for _, row := range rows {
		if row.ID == otherID {
			return row.TransactionID, nil
		}
	}
	return "", nil
}

// confirmSuggestedTransfer is confirm! of the pending transfer the
// transaction is a leg of: Transfer#save! (validated as pending), then
// Transfer#confirm!.
func (s *Server) confirmSuggestedTransfer(ctx context.Context, current *Current, transactionID string) ([]string, error) {
	var synced []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.queries.WithTx(tx)
		transfer, err := queries.TransactionTransfer(ctx, transactionID)
		if err != nil {
			return fmt.Errorf("transfer of %s: %w", transactionID, err)
		}
		legs, err := loadTransferLegs(ctx, queries, transfer.InflowTransactionID, transfer.OutflowTransactionID)
		if err != nil {
			return err
		}
		if err := legs.validate(pendingTransferMaxDays); err != nil {
			return err
		}
		now := time.Now()
		if _, err := queries.LockTransfer(ctx, transfer.ID); err != nil {
			return fmt.Errorf("lock transfer %s: %w", transfer.ID, err)
		}
		if err := queries.ConfirmTransfer(ctx, store.ConfirmTransferParams{ID: transfer.ID, Now: pgTimestamp(now)}); err != nil {
			return fmt.Errorf("confirm transfer %s: %w", transfer.ID, err)
		}
		if err := legs.setKinds(ctx, queries, now); err != nil {
			return err
		}
		synced, err = transferSyncedEntryIDs(ctx, queries, legs, &transfer.ID)
		return err
	})
	return synced, err
}

// confirmNewTransfer saves a confirmed transfer between two transactions
// and confirm!s it.
func (s *Server) confirmNewTransfer(ctx context.Context, current *Current, inflowID, outflowID string) ([]string, error) {
	var synced []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.queries.WithTx(tx)
		legs, err := loadTransferLegs(ctx, queries, inflowID, outflowID)
		if err != nil {
			return err
		}
		if err := legs.validate(confirmedTransferMaxDays); err != nil {
			return err
		}
		now := time.Now()
		err = queries.InsertConfirmedTransfer(ctx, store.InsertConfirmedTransferParams{InflowTransactionID: inflowID, OutflowTransactionID: outflowID, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("insert transfer: %w", err)
		}
		if err := legs.setKinds(ctx, queries, now); err != nil {
			return err
		}
		synced = []string{legs.inflow.EntryID, legs.outflow.EntryID}
		return nil
	})
	return synced, err
}

// linkToAccount is Transaction::TransferLink#link_to_account!: the other
// side, which no bank reports, is added to the account.
func (s *Server) linkToAccount(ctx context.Context, current *Current, entry store.TransactionEntryRow, details detailsJSON, rawAccountID string) ([]string, error) {
	if !details.CanLinkTransfer {
		return nil, unprocessableError(msgTransferNotPossible)
	}
	account, err := s.transferTargetAccount(ctx, current, entry, rawAccountID)
	if err != nil {
		return nil, err
	}
	var synced []string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.queries.WithTx(tx)
		own, err := loadTransferLeg(ctx, queries, deref(entry.TransactionID))
		if err != nil {
			return err
		}
		if err := validateEntryDate(own, current.Location); err != nil {
			return err
		}
		now := time.Now()
		otherID, err := insertOtherSide(ctx, queries, own, account, entry, now)
		if err != nil {
			return err
		}
		inflowID, outflowID := own.ID, otherID
		if !entry.Negative {
			inflowID, outflowID = otherID, own.ID
		}
		err = queries.InsertConfirmedTransfer(ctx, store.InsertConfirmedTransferParams{InflowTransactionID: inflowID, OutflowTransactionID: outflowID, Now: pgTimestamp(now)})
		if err != nil {
			return fmt.Errorf("insert transfer: %w", err)
		}
		legs, err := loadTransferLegs(ctx, queries, inflowID, outflowID)
		if err != nil {
			return err
		}
		if err := legs.setKinds(ctx, queries, now); err != nil {
			return err
		}
		synced = []string{legs.inflow.EntryID, legs.outflow.EntryID}
		return nil
	})
	return synced, err
}

// transferTargetAccount is target_accounts.find(account_id).
func (s *Server) transferTargetAccount(ctx context.Context, current *Current, entry store.TransactionEntryRow, rawAccountID string) (store.TransferTargetAccountsRow, error) {
	accountID, ok := railsUUID(rawAccountID)
	if !ok {
		return store.TransferTargetAccountsRow{}, errRecordNotFound
	}
	targets, err := s.queries.TransferTargetAccounts(ctx, store.TransferTargetAccountsParams{FamilyID: current.Family.ID, UserID: &current.User.ID, AccountID: entry.AccountID})
	if err != nil {
		return store.TransferTargetAccountsRow{}, fmt.Errorf("transfer target accounts: %w", err)
	}
	for _, target := range targets {
		if target.ID == accountID {
			return target, nil
		}
	}
	return store.TransferTargetAccountsRow{}, errRecordNotFound
}

// insertOtherSide adds the opposite of the entry to the account, named for
// the account the money goes to, and returns its transaction.
func insertOtherSide(ctx context.Context, queries *store.Queries, own store.TransferLegFactsRow, account store.TransferTargetAccountsRow, entry store.TransactionEntryRow, now time.Time) (string, error) {
	amount, err := decimal.NewFromString(own.Amount)
	if err != nil {
		return "", fmt.Errorf("entry %s amount: %w", own.EntryID, err)
	}
	var negated pgtype.Numeric
	if err := negated.Scan(amount.Neg().String()); err != nil {
		return "", fmt.Errorf("entry %s amount: %w", own.EntryID, err)
	}
	toAccountName := deref(account.Name)
	if entry.Negative {
		toAccountName = deref(own.AccountName)
	}
	transactionID, err := queries.InsertTransferTransaction(ctx, store.InsertTransferTransactionParams{Kind: "standard", Now: pgTimestamp(now)})
	if err != nil {
		return "", fmt.Errorf("insert transaction: %w", err)
	}
	err = queries.InsertTransferEntry(ctx, store.InsertTransferEntryParams{
		AccountID: account.ID, Amount: negated, Currency: own.Currency, Date: own.Date,
		TransactionID: &transactionID, Name: "Transfer to " + toAccountName, Now: pgTimestamp(now),
	})
	if err != nil {
		return "", fmt.Errorf("insert entry: %w", err)
	}
	return transactionID, nil
}

// validateEntryDate is the new entry's date validation, which it takes from
// the entry it mirrors.
func validateEntryDate(leg store.TransferLegFactsRow, location *time.Location) error {
	minDate := today(location).addMonths(-30 * 12)
	if !pgDate(leg.Date).After(minDate.Time) {
		return validationError{fmt.Sprintf(minDateMessage, minDate)}
	}
	return nil
}

// transferLegs are the two legs of a transfer as its validations and
// confirm! read them.
type transferLegs struct {
	inflow, outflow store.TransferLegFactsRow
}

func loadTransferLegs(ctx context.Context, queries *store.Queries, inflowID, outflowID string) (transferLegs, error) {
	inflow, err := loadTransferLeg(ctx, queries, inflowID)
	if err != nil {
		return transferLegs{}, err
	}
	outflow, err := loadTransferLeg(ctx, queries, outflowID)
	return transferLegs{inflow: inflow, outflow: outflow}, err
}

// loadTransferLeg reads a transaction with its entry and account; one
// without an entry is left to Rails.
func loadTransferLeg(ctx context.Context, queries *store.Queries, transactionID string) (store.TransferLegFactsRow, error) {
	leg, err := queries.TransferLegFacts(ctx, transactionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return leg, errLeaveToRails
	}
	if err != nil {
		return leg, fmt.Errorf("transfer leg %s: %w", transactionID, err)
	}
	return leg, nil
}

// validate is Transfer's validations of its legs, in their order.
func (l transferLegs) validate(maxDays int) error {
	messages := []string{}
	add := func(message string) {
		if !slices.Contains(messages, message) {
			messages = append(messages, message)
		}
	}
	if l.inflow.AccountID == l.outflow.AccountID {
		add("Must be from different accounts")
	}
	inflowAmount, err := decimal.NewFromString(l.inflow.Amount)
	if err != nil {
		return fmt.Errorf("inflow amount: %w", err)
	}
	outflowAmount, err := decimal.NewFromString(l.outflow.Amount)
	if err != nil {
		return fmt.Errorf("outflow amount: %w", err)
	}
	if !inflowAmount.IsNegative() || !outflowAmount.IsPositive() {
		add("Must have opposite amounts")
	}
	if deref(l.inflow.Currency) == deref(l.outflow.Currency) && !inflowAmount.Add(outflowAmount).IsZero() {
		add("Must have opposite amounts")
	}
	days := pgDate(l.inflow.Date).Sub(pgDate(l.outflow.Date).Time).Hours() / 24
	if days > float64(maxDays) || -days > float64(maxDays) {
		add(fmt.Sprintf("Must be within %d days", maxDays))
	}
	if l.inflow.FamilyID != l.outflow.FamilyID {
		add("Must be from same family")
	}
	if len(messages) > 0 {
		return recordInvalid(messages)
	}
	return nil
}

// setKinds is the second half of Transfer#confirm!: the inflow is a funds
// movement, the outflow's kind depends on the account it goes to.
func (l transferLegs) setKinds(ctx context.Context, queries *store.Queries, now time.Time) error {
	if err := setTransactionKind(ctx, queries, l.inflow.ID, "funds_movement", now); err != nil {
		return err
	}
	return setTransactionKind(ctx, queries, l.outflow.ID, transferKindForAccount(l.inflow), now)
}

// Transfer.kind_for_account of the account a transfer goes to.
func transferKindForAccount(to store.TransferLegFactsRow) string {
	switch {
	case deref(to.AccountableType) == "Loan":
		return "loan_payment"
	case to.Liability:
		return "cc_payment"
	default:
		return "funds_movement"
	}
}

// setTransactionKind is Transaction#update!(kind:), which touches the entry
// when the kind changed.
func setTransactionKind(ctx context.Context, queries *store.Queries, transactionID, kind string, now time.Time) error {
	changed, err := queries.SetTransactionKind(ctx, store.SetTransactionKindParams{ID: transactionID, Kind: kind, Now: pgTimestamp(now)})
	if err != nil {
		return fmt.Errorf("set kind of %s: %w", transactionID, err)
	}
	if changed == 0 {
		return nil
	}
	if err := queries.TouchTransactionEntry(ctx, store.TouchTransactionEntryParams{TransactionID: &transactionID, Now: pgTimestamp(now)}); err != nil {
		return fmt.Errorf("touch entry of %s: %w", transactionID, err)
	}
	return nil
}

// transferSyncedEntryIDs are the entries Transfer#sync_account_later syncs:
// both legs, then the fees.
func transferSyncedEntryIDs(ctx context.Context, queries *store.Queries, legs transferLegs, transferID *string) ([]string, error) {
	ids := []string{legs.inflow.EntryID, legs.outflow.EntryID}
	fees, err := queries.TransferFeeTransactions(ctx, transferID)
	if err != nil {
		return nil, fmt.Errorf("fees of transfer %s: %w", deref(transferID), err)
	}
	for _, fee := range fees {
		if fee.EntryID != nil {
			ids = append(ids, *fee.EntryID)
		}
	}
	return ids, nil
}

// syncTransferAccounts is Entry#sync_account_later for each entry: its
// account syncs from the entry's date, and a future entry schedules its own
// sync.
func (s *Server) syncTransferAccounts(ctx context.Context, current *Current, entryIDs []string) error {
	syncs := accountSyncs{server: s, current: current}
	for _, entryID := range entryIDs {
		entry, err := s.queries.WriteEntry(ctx, entryID)
		if err != nil {
			return fmt.Errorf("entry %s: %w", entryID, err)
		}
		date := pgDate(entry.Date)
		if err := syncs.syncFrom(ctx, entry.AccountID, &date); err != nil {
			return err
		}
		if err := syncs.scheduleEntrySync(ctx, entry.ID, entry.AccountID, date); err != nil {
			return err
		}
	}
	return nil
}

// unlinkTransfer is TransactionTransfersController#destroy with
// Transaction::TransferLink#unlink!.
func (s *Server) unlinkTransfer(w http.ResponseWriter, r *http.Request, req *writeRequest) {
	ctx := r.Context()
	current := currentFrom(ctx)
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	details, err := s.transactionDetails(ctx, current, entry)
	if errors.Is(err, errLeaveToRails) {
		s.handWriteToRails(w, r)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	transfer := details.Details.Transfer
	allowed := permission(entry.Permission).update()
	if transfer != nil {
		allowed = transfer.CanUnlink
	}
	if !allowed {
		writeError(w, http.StatusForbidden, msgNotAuthorized)
		return
	}
	switch {
	case details.Details.TransferHint:
		err = s.dismissTransferHint(ctx, current, deref(entry.TransactionID))
	case transfer == nil:
		err = unprocessableError(msgTransferNotLinked)
	default:
		err = s.rejectTransfer(ctx, current, deref(entry.TransactionID))
	}
	if s.writeFailed(w, r, err) {
		return
	}
	s.renderTransactionDetails(w, r, entry.ID)
}

// dismissTransferHint is Family#dismiss_transfer_hint!: every pair the hint
// offered is remembered as rejected.
func (s *Server) dismissTransferHint(ctx context.Context, current *Current, transactionID string) error {
	pairs, err := s.transferCandidates(ctx, current, []string{transactionID})
	if err != nil {
		return err
	}
	hinted, err := s.hintCandidatePairs(ctx, current, pairs)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.queries.WithTx(tx)
		now := pgTimestamp(time.Now())
		for _, pair := range hinted {
			err := queries.RejectTransferPair(ctx, store.RejectTransferPairParams{InflowTransactionID: pair.inflow, OutflowTransactionID: pair.outflow, Now: now})
			if err != nil {
				return fmt.Errorf("reject transfer pair: %w", err)
			}
		}
		return nil
	})
}

// rejectTransfer is the transfer part of unlink!: Transfer#reject! under its
// lock, then a sync of each fee's account.
func (s *Server) rejectTransfer(ctx context.Context, current *Current, transactionID string) error {
	var feeAccounts []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		queries := s.queries.WithTx(tx)
		transfer, err := queries.TransactionTransfer(ctx, transactionID)
		if err != nil {
			return fmt.Errorf("transfer of %s: %w", transactionID, err)
		}
		if feeAccounts, err = queries.TransferFeeAccountIDs(ctx, &transfer.ID); err != nil {
			return fmt.Errorf("fee accounts of %s: %w", transfer.ID, err)
		}
		locked, err := queries.LockTransfer(ctx, transfer.ID)
		if err != nil {
			return fmt.Errorf("lock transfer %s: %w", transfer.ID, err)
		}
		now := time.Now()
		err = queries.RejectTransferPair(ctx, store.RejectTransferPairParams{
			InflowTransactionID: transfer.InflowTransactionID, OutflowTransactionID: transfer.OutflowTransactionID, Now: pgTimestamp(now),
		})
		if err != nil {
			return fmt.Errorf("reject transfer %s: %w", transfer.ID, err)
		}
		return destroyRejectedTransfer(ctx, queries, transfer, locked.Status, now)
	})
	if err != nil {
		return err
	}
	syncs := accountSyncs{server: s, current: current}
	for _, accountID := range feeAccounts {
		if err := syncs.syncLater(ctx, accountID, nil); err != nil {
			return err
		}
	}
	return nil
}

// destroyRejectedTransfer is Transfer#destroy!: its fee transactions go,
// then both legs get their standalone state back.
func destroyRejectedTransfer(ctx context.Context, queries *store.Queries, transfer store.TransactionTransferRow, status string, now time.Time) error {
	if err := destroyTransferFees(ctx, queries, transfer.ID, now); err != nil {
		return err
	}
	if status != "pending" {
		for _, leg := range []string{transfer.InflowTransactionID, transfer.OutflowTransactionID} {
			if err := releaseTransferLeg(ctx, queries, leg, now); err != nil {
				return err
			}
		}
	}
	if err := queries.DeleteTransfer(ctx, transfer.ID); err != nil {
		return fmt.Errorf("delete transfer %s: %w", transfer.ID, err)
	}
	return nil
}

// destroyTransferFees is the dependent destroy of a transfer's fee
// transactions, each with its entry.
func destroyTransferFees(ctx context.Context, queries *store.Queries, transferID string, now time.Time) error {
	fees, err := queries.TransferFeeTransactions(ctx, &transferID)
	if err != nil {
		return fmt.Errorf("fees of transfer %s: %w", transferID, err)
	}
	for _, fee := range fees {
		if fee.EntryID == nil {
			return errLeaveToRails
		}
		if err := destroyEntry(ctx, queries, *fee.EntryID, now); err != nil {
			return err
		}
	}
	return nil
}

// releaseTransferLeg is Transfer#release_transactions for one leg of a
// confirmed transfer.
func releaseTransferLeg(ctx context.Context, queries *store.Queries, transactionID string, now time.Time) error {
	released, err := queries.ReleaseTransferLegKind(ctx, store.ReleaseTransferLegKindParams{ID: transactionID, Now: pgTimestamp(now)})
	if err != nil {
		return fmt.Errorf("release transaction %s: %w", transactionID, err)
	}
	if released > 0 {
		if err := queries.TouchTransactionEntry(ctx, store.TouchTransactionEntryParams{TransactionID: &transactionID, Now: pgTimestamp(now)}); err != nil {
			return fmt.Errorf("touch entry of %s: %w", transactionID, err)
		}
	}
	err = queries.ClearTransactionEntryIdempotencyKey(ctx, store.ClearTransactionEntryIdempotencyKeyParams{TransactionID: &transactionID, Now: pgTimestamp(now)})
	if err != nil {
		return fmt.Errorf("clear idempotency key of %s: %w", transactionID, err)
	}
	return nil
}
