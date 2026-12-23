package api

import (
	"context"
	_ "embed"
	"fmt"
	"math"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

//go:embed transfer_match_candidates.sql
var transferMatchCandidatesSQL string

const (
	transferDialogDateWindow     = 30
	defaultExchangeRateTolerance = 0.1
	maxExchangeRateTolerance     = 0.5
	minManualMatchTolerance      = 0.1
)

type accountNameJSON struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
}

// listDuplicateCandidates is TransactionDuplicatesController#index.
func (s *Server) listDuplicateCandidates(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	transactions, err := s.duplicateCandidates(ctx, currentFrom(ctx), entry)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": transactions})
}

func (s *Server) duplicateCandidates(ctx context.Context, current *Current, entry store.TransactionEntryRow) ([]transactionJSON, error) {
	if !mergeable(entry) {
		return []transactionJSON{}, nil
	}
	ids, err := s.queries.MergeCandidateTransactionIDs(ctx, store.MergeCandidateTransactionIDsParams{AccountID: entry.AccountID, EntryID: entry.ID, Currency: entry.Currency})
	if err != nil {
		return nil, fmt.Errorf("merge candidates of %s: %w", entry.ID, err)
	}
	loader, err := s.newTransactionLoader(ctx, current)
	if err != nil {
		return nil, err
	}
	return loader.inOrder(ctx, ids)
}

// listTransferCandidates is TransactionTransfersController#index.
func (s *Server) listTransferCandidates(w http.ResponseWriter, r *http.Request) {
	entry, ok := s.requestedEntry(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	transactions, accounts, err := s.transferCandidatesOf(ctx, currentFrom(ctx), entry)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"transactions": transactions, "accounts": accounts})
}

// transferCandidatesOf is Transaction::TransferLink#candidates and
// #target_accounts, both empty unless the entry is linkable.
func (s *Server) transferCandidatesOf(ctx context.Context, current *Current, entry store.TransactionEntryRow) ([]transactionJSON, []accountNameJSON, error) {
	transactionID := deref(entry.TransactionID)
	transfer, err := s.transactionTransfer(ctx, transactionID)
	if err != nil {
		return nil, nil, err
	}
	if !transferLinkable(entry, transfer != nil) {
		return []transactionJSON{}, []accountNameJSON{}, nil
	}
	targets, err := s.queries.TransferTargetAccounts(ctx, store.TransferTargetAccountsParams{FamilyID: current.Family.ID, UserID: &current.User.ID, AccountID: entry.AccountID})
	if err != nil {
		return nil, nil, fmt.Errorf("transfer target accounts: %w", err)
	}
	accounts := make([]accountNameJSON, 0, len(targets))
	for _, target := range targets {
		accounts = append(accounts, accountNameJSON{ID: target.ID, Name: target.Name})
	}
	ids, err := s.transferCounterparts(ctx, current, entry, accounts)
	if err != nil {
		return nil, nil, err
	}
	loader, err := s.newTransactionLoader(ctx, current)
	if err != nil {
		return nil, nil, err
	}
	transactions, err := loader.inOrder(ctx, ids)
	return transactions, accounts, err
}

// transferCounterparts are the other sides of Transaction#transfer_match_candidates,
// likeliest first, in the accounts the user can link to.
func (s *Server) transferCounterparts(ctx context.Context, current *Current, entry store.TransactionEntryRow, targets []accountNameJSON) ([]string, error) {
	transactionID := deref(entry.TransactionID)
	counterparts, err := s.transferMatchCounterparts(ctx, current, transactionID, entry.Negative)
	if err != nil || len(counterparts) == 0 {
		return []string{}, err
	}
	legs, err := s.queries.TransferLegs(ctx, counterparts)
	if err != nil {
		return nil, fmt.Errorf("transfer counterparts: %w", err)
	}
	rejected, err := s.queries.RejectedCounterpartIDs(ctx, transactionID)
	if err != nil {
		return nil, fmt.Errorf("rejected transfers: %w", err)
	}
	categories := map[string]*string{}
	accountOf := map[string]string{}
	for _, leg := range legs {
		categories[leg.ID] = leg.CategoryID
		accountOf[leg.ID] = leg.AccountID
	}
	isTarget := map[string]bool{}
	for _, target := range targets {
		isTarget[target.ID] = true
	}
	ids := []string{}
	for _, id := range likeliestFirst(counterparts, categories, entry.CategoryID, rejected) {
		if isTarget[accountOf[id]] {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// transferMatchCounterparts runs the dialog's matching for one transaction
// and returns the other side of each pair, in the query's order.
func (s *Server) transferMatchCounterparts(ctx context.Context, current *Current, transactionID string, negative bool) ([]string, error) {
	tolerance := manualMatchExchangeRateTolerance(os.Getenv("TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE"))
	args := pgx.NamedArgs{
		"family_id":                 current.Family.ID,
		"family_currency":           primaryCurrency(current.Family.Currency),
		"date_window":               transferDialogDateWindow,
		"inflow_transaction_id":     nil,
		"outflow_transaction_id":    nil,
		"lower_exchange_rate_bound": strconv.FormatFloat(1-tolerance, 'g', -1, 64),
		"upper_exchange_rate_bound": strconv.FormatFloat(1+tolerance, 'g', -1, 64),
	}
	if negative {
		args["inflow_transaction_id"] = transactionID
	} else {
		args["outflow_transaction_id"] = transactionID
	}
	rows, err := s.pool.Query(ctx, transferMatchCandidatesSQL, args)
	if err != nil {
		return nil, fmt.Errorf("transfer match candidates: %w", err)
	}
	pairs, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (transferPair, error) {
		values, err := row.Values()
		if err != nil {
			return transferPair{}, err
		}
		return transferPair{uuidString(values[0]), uuidString(values[1])}, nil
	})
	if err != nil {
		return nil, fmt.Errorf("read transfer match candidates: %w", err)
	}
	counterparts := make([]string, 0, len(pairs))
	for _, pair := range pairs {
		if negative {
			counterparts = append(counterparts, pair.outflow)
		} else {
			counterparts = append(counterparts, pair.inflow)
		}
	}
	return counterparts, nil
}

// likeliestFirst is Transaction::Transferable#likeliest_first, given the
// counterparts: rejected pairs last, counterparts in the transaction's own
// category first, otherwise as they came.
func likeliestFirst(counterparts []string, categories map[string]*string, ownCategory *string, rejected []string) []string {
	rank := func(id string) [2]int {
		var r [2]int
		for _, rejectedID := range rejected {
			if rejectedID == id {
				r[0] = 1
			}
		}
		if deref(categories[id]) != deref(ownCategory) || (categories[id] == nil) != (ownCategory == nil) {
			r[1] = 1
		}
		return r
	}
	sorted := append([]string{}, counterparts...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := rank(sorted[i]), rank(sorted[j])
		if a[0] != b[0] {
			return a[0] < b[0]
		}
		return a[1] < b[1]
	})
	return sorted
}

// Family::AutoTransferMatchable.manual_match_exchange_rate_tolerance, given
// TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE.
func manualMatchExchangeRateTolerance(env string) float64 {
	tolerance := defaultExchangeRateTolerance
	if value, err := strconv.ParseFloat(strings.TrimSpace(env), 64); err == nil && !math.IsInf(value, 0) && !math.IsNaN(value) && value >= 0 {
		tolerance = min(value, maxExchangeRateTolerance)
	}
	return max(minManualMatchTolerance, tolerance)
}
