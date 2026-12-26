package ebimport

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

// processTransactions is EnableBankingAccount::Processor#process_transactions
// over EnableBankingAccount::Transactions::Processor#process: whether every
// row imported. An error is what Transactions::Processor raised.
func (r *run) processTransactions(ctx context.Context, b *bankAccount) (bool, error) {
	acc := b.Account
	if b.EarlyFetchedAt != nil {
		if _, err := r.pool.Exec(ctx, `UPDATE enable_banking_accounts SET early_fetched_at = NULL WHERE id = $1`, b.ID); err != nil {
			return false, fmt.Errorf("clear early_fetched_at: %w", err)
		}
		b.EarlyFetchedAt = nil
	}
	if blank(b.RawTransactionsPayload) {
		return true, nil
	}
	rows := b.rawTransactions()

	var syncStart *time.Time
	err := r.pool.QueryRow(ctx, `SELECT sync_start_date FROM enable_banking_items WHERE id = $1 LIMIT 1`, b.ItemID).Scan(&syncStart)
	if err != nil && !isNoRows(err) {
		return false, fmt.Errorf("sync start date: %w", err)
	}
	timezone, err := r.accountTimezone(ctx, acc)
	if err != nil {
		return false, err
	}
	batch := &entryBatch{
		bank:                b,
		account:             acc,
		adapter:             &importAdapter{r: r, account: acc},
		timezone:            timezone,
		pendingExternalIDs:  map[string]bool{},
		excludedExternalIDs: map[string]bool{},
	}
	if batch.knownMerchantNames, err = r.knownMerchantNames(ctx, acc.FamilyID); err != nil {
		return false, err
	}
	if batch.identifierlessIDs, err = r.identifierlessExternalIDs(ctx, acc.ID); err != nil {
		return false, err
	}
	if batch.excludedExternalIDs, err = r.excludedExternalIDs(ctx, acc.ID); err != nil {
		return false, err
	}
	if batch.pendingExternalIDs, err = r.openPendingExternalIDs(ctx, acc.ID); err != nil {
		return false, err
	}
	scope := &accountScope{ID: acc.ID, Currency: acc.Currency, Timezone: timezone}
	externalIDs, err := externalIDsFor(ctx, r.pool, rows, scope)
	if err != nil {
		return false, err
	}

	failed := 0
	for _, index := range rowsInSettlementOrder(rows, externalIDs, batch.pendingExternalIDs) {
		data := rows[index]
		ext := externalIDs[index]
		if ext != nil && batch.excludedExternalIDs[*ext] {
			continue
		}
		if syncStart != nil {
			date, err := transactionDate(data, timezone)
			if err != nil {
				failed++
				r.log.Error("EnableBankingAccount::Transactions::Processor - Validation error", "error", err)
				continue
			}
			if date.before(newDate(*syncStart)) {
				continue
			}
		}
		proc := &entryProc{batch: batch, data: data, externalID: ext}
		entry, err := proc.process(ctx)
		if err != nil {
			if !isRowError(err) {
				return false, err
			}
			failed++
			r.log.Error("EnableBankingAccount::Transactions::Processor - Error processing transaction", "transaction_id", rubyToS(data.Get("transaction_id")), "error", err)
			continue
		}
		if entry == nil {
			failed++
			continue
		}
		if ext != nil && identifierless(data) && !pendingPayload(data) {
			batch.identifierlessIDs[*ext] = true
		}
	}
	return failed == 0, nil
}

// isRowError is an error Transactions::Processor rescues per row: anything
// but the context ending.
func isRowError(err error) bool {
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (r *run) accountTimezone(ctx context.Context, acc *account) (*string, error) {
	var timezone *string
	if err := r.pool.QueryRow(ctx, `SELECT timezone FROM families WHERE id = $1`, acc.FamilyID).Scan(&timezone); err != nil {
		return nil, fmt.Errorf("family timezone: %w", err)
	}
	return timezone, nil
}

// knownMerchantNames is Family#known_merchant_names.
func (r *run) knownMerchantNames(ctx context.Context, familyID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT name FROM merchants WHERE id IN (
			SELECT DISTINCT transactions.merchant_id FROM transactions
			INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
			INNER JOIN accounts ON accounts.id = entries.account_id
			WHERE accounts.family_id = $1 AND transactions.merchant_id IS NOT NULL)`, familyID)
	if err != nil {
		return nil, fmt.Errorf("assigned merchants: %w", err)
	}
	assigned, err := collectStrings(rows)
	if err != nil {
		return nil, err
	}
	rows, err = r.pool.Query(ctx, `SELECT name FROM merchants WHERE type = 'FamilyMerchant' AND family_id = $1`, familyID)
	if err != nil {
		return nil, fmt.Errorf("family merchants: %w", err)
	}
	own, err := collectStrings(rows)
	if err != nil {
		return nil, err
	}
	var names []string
	seen := map[string]bool{}
	for _, name := range append(assigned, own...) {
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names, nil
}

func (r *run) stringSet(ctx context.Context, sql string, args ...any) (map[string]bool, error) {
	rows, err := r.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var value *string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		if value != nil {
			set[*value] = true
		}
	}
	return set, rows.Err()
}

// identifierlessExternalIDs is EnableBankingEntry::Processor.identifierless_external_ids_for.
func (r *run) identifierlessExternalIDs(ctx context.Context, accountID string) (map[string]bool, error) {
	set, err := r.stringSet(ctx, `SELECT entries.external_id FROM transactions
		INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
		WHERE NOT `+pendingSQL+` AND entries.account_id = $1 AND entries.source = 'enable_banking'
		AND entries.external_id LIKE 'enable\_banking\_content\_%'`, accountID)
	if err != nil {
		return nil, fmt.Errorf("identifierless external ids: %w", err)
	}
	return set, nil
}

// excludedExternalIDs are the ids Transactions::Processor does not import:
// manually merged pendings, auto-claimed pendings and superseded ids.
func (r *run) excludedExternalIDs(ctx context.Context, accountID string) (map[string]bool, error) {
	set := map[string]bool{}
	for _, sql := range []string{
		`SELECT merge_elem->>'merged_from_external_id' FROM transactions
			INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
			CROSS JOIN LATERAL jsonb_array_elements(
				CASE jsonb_typeof(transactions.extra->'manual_merge')
				WHEN 'array' THEN transactions.extra->'manual_merge'
				WHEN 'object' THEN jsonb_build_array(transactions.extra->'manual_merge')
				ELSE '[]'::jsonb END) AS merge_elem
			WHERE entries.account_id = $1 AND transactions.extra ? 'manual_merge'`,
		`SELECT claimed_id FROM transactions
			INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
			CROSS JOIN LATERAL jsonb_array_elements_text(transactions.extra->'auto_claimed_pending_ids') AS claimed_id
			WHERE entries.account_id = $1 AND transactions.extra ? 'auto_claimed_pending_ids'`,
		`SELECT superseded_id FROM transactions
			INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
			CROSS JOIN LATERAL jsonb_array_elements_text(transactions.extra->'superseded_external_ids') AS superseded_id
			WHERE entries.account_id = $1 AND transactions.extra ? 'superseded_external_ids'`,
	} {
		ids, err := r.stringSet(ctx, sql, accountID)
		if err != nil {
			return nil, fmt.Errorf("excluded external ids: %w", err)
		}
		for id := range ids {
			set[id] = true
		}
	}
	return set, nil
}

// openPendingExternalIDs is open_pending_external_ids.
func (r *run) openPendingExternalIDs(ctx context.Context, accountID string) (map[string]bool, error) {
	set, err := r.stringSet(ctx, `SELECT entries.external_id FROM transactions
		INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
		WHERE `+pendingSQL+` AND entries.account_id = $1 AND entries.source = 'enable_banking'`, accountID)
	if err != nil {
		return nil, fmt.Errorf("open pending external ids: %w", err)
	}
	return set, nil
}

// rowsInSettlementOrder is rows_in_settlement_order: the row indexes in
// import order, rows settling a stored pending entry (after their
// identifierless copies) first.
func rowsInSettlementOrder(rows []*Object, externalIDs []*string, pending map[string]bool) []int {
	order := make([]int, len(rows))
	for i := range order {
		order[i] = i
	}
	plain := func(i int) int {
		if equalPtr(externalIDs[i], computeExternalID(rows[i])) {
			return 0
		}
		return 1
	}
	sort.SliceStable(order, func(a, b int) bool {
		pa, pb := plain(order[a]), plain(order[b])
		if pa != pb {
			return pa < pb
		}
		return order[a] < order[b]
	})
	if len(pending) == 0 {
		return order
	}
	var settling, others []int
	for _, i := range order {
		if settledPendingExternalID(rows[i], pending, externalIDs[i]) != nil {
			settling = append(settling, i)
		} else {
			others = append(others, i)
		}
	}
	if len(settling) == 0 {
		return order
	}
	contentIDs := map[string]bool{}
	for _, i := range settling {
		if id := contentExternalID(rows[i]); id != nil {
			contentIDs[*id] = true
		}
	}
	var predecessors, rest []int
	for _, i := range others {
		id := contentExternalID(rows[i])
		if identifierless(rows[i]) && !pendingPayload(rows[i]) && id != nil && contentIDs[*id] {
			predecessors = append(predecessors, i)
		} else {
			rest = append(rest, i)
		}
	}
	return append(append(predecessors, settling...), rest...)
}
