package ebimport

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/enablebanking"
)

func mustDecimal(text string) decimal.Decimal {
	d, err := decimal.NewFromString(text)
	if err != nil {
		panic(err)
	}
	return d
}

// fetchAndStoreTransactions is fetch_and_store_transactions.
func (i *importer) fetchAndStoreTransactions(ctx context.Context, b *bankAccount) fetchResult {
	result, err := i.fetchAndStore(ctx, b)
	if err == nil {
		return result
	}
	i.r.log.Error("EnableBankingItem::Importer - Error fetching transactions", "uid", deref(b.UID), "error", err)
	return fetchResult{Error: i.handleSyncError(ctx, err, false), Exception: err}
}

func (i *importer) fetchAndStore(ctx context.Context, b *bankAccount) (fetchResult, error) {
	r := i.r
	firstFetch := b.RawTransactionsPayload == nil
	startDate, err := i.determineSyncStartDate(ctx, b)
	if err != nil {
		return fetchResult{}, err
	}
	strategy := ""
	if firstFetch {
		strategy = "longest"
	}
	all, bookTruncated, err := i.fetchPaginated(ctx, b, startDate, "BOOK", strategy)
	if err != nil {
		return fetchResult{}, err
	}
	truncated := firstFetch && bookTruncated
	if truncated {
		r.log.Warn("EnableBankingItem::Importer - strategy=longest fetch was cut short", "uid", deref(b.UID))
	}
	if r.includePending {
		for index, tx := range all {
			if tx.Get("status") == "PDNG" || unidentifiedHold(tx) {
				all[index] = tx.Clone().Set("_pending", true)
			}
		}
	} else {
		kept := all[:0:0]
		for _, tx := range all {
			if !(tx.Get("status") == "PDNG" || unidentifiedHold(tx)) {
				kept = append(kept, tx)
			}
		}
		all = kept
	}

	var pending []*Object
	if r.includePending {
		pendingStart := startDate
		if pendingStart == nil {
			pendingStart = datePtr(newDate(r.opts.Now().In(r.loc).AddDate(0, 0, -30)))
		}
		pending, _, err = i.fetchPaginated(ctx, b, pendingStart, "PDNG", "")
		if err != nil {
			var providerErr *enablebanking.Error
			if !errors.As(err, &providerErr) || (providerErr.Type != "validation_error" && providerErr.Type != "bad_request") {
				return fetchResult{}, err
			}
			pending = nil
			i.pendingSetIncomplete[b.ID] = true
			r.log.Warn("EnableBankingItem::Importer - ASPSP does not support PDNG transaction status", "uid", deref(b.UID), "error", err)
			i.capturePendingUnsupported(ctx, b, providerErr)
		}
	}

	bookFingerprints, bookRefs := bookedKeys(all)
	settled := func(tx *Object) bool {
		fp := computeExternalID(tx)
		ref := presence(tx.Get("entry_reference"))
		return (fp != nil && present(*fp) && bookFingerprints[*fp]) || (ref != nil && bookRefs[rubyToS(ref)])
	}
	keptPending := pending[:0:0]
	for _, tx := range pending {
		if !settled(tx) {
			keptPending = append(keptPending, tx)
		}
	}
	for _, tx := range keptPending {
		all = append(all, tx.Clone().Set("_pending", true))
	}
	all = i.deduplicate(all)

	var pendingRows []*Object
	for _, tx := range all {
		if truthy(tx.Get("_pending")) && !settled(tx) {
			pendingRows = append(pendingRows, tx)
		}
	}
	all = i.filterByDate(all, startDate)
	count := len(all)

	storedPayload := b.RawTransactionsPayload
	existing := b.rawTransactions()
	removedPending := false
	if !r.includePending {
		existing, removedPending = rejectRows(existing, i.pendingRow)
	}

	if len(all) > 0 {
		bookFingerprints, bookRefs = bookedKeys(all)
		if r.includePending && !removedPending {
			existing, removedPending = rejectRows(existing, func(tx *Object) bool {
				return i.pendingRow(tx) && settled(tx)
			})
		}
		rows := append(append([]*Object(nil), existing...), all...)
		idList, err := externalIDsFor(ctx, r.pool, rows, nil)
		if err != nil {
			return fetchResult{}, err
		}
		ids := rowIDs(rows, idList)
		superseded := i.contentPairsFirst(existing, all, ids, ids)
		supersededSet := map[*Object]bool{}
		for _, row := range superseded {
			supersededSet[row] = true
		}
		storedByID, fetchedByID := groupByID(existing, ids), groupByID(all, ids)
		for _, row := range existing {
			id := ids[row]
			if id == nil || !present(*id) || supersededSet[row] {
				continue
			}
			if len(storedByID[*id]) != 1 || len(fetchedByID[*id]) != 1 {
				continue
			}
			if !i.redeliveredCorrection(row, fetchedByID[*id][0]) {
				continue
			}
			superseded = append(superseded, row)
			supersededSet[row] = true
		}
		var retained []*Object
		for _, row := range existing {
			if !supersededSet[row] {
				retained = append(retained, row)
			}
		}
		next, incoming := mergeTransactionRows(existing, retained, all, ids)
		if removedPending || !rubyEqual(objectsToAny(next), objectsToAny(existing)) {
			err := i.writeSnapshotUnlessChanged(ctx, b, storedPayload, func(tx pgx.Tx, locked *bankAccount) error {
				if err := i.rekeyRotatedIdentifiers(ctx, tx, locked, existing, next, superseded, incoming); err != nil {
					return err
				}
				return i.writeTransactionsSnapshot(ctx, tx, locked, next)
			})
			if err != nil {
				return fetchResult{}, err
			}
		}
	} else if removedPending {
		err := i.writeSnapshotUnlessChanged(ctx, b, storedPayload, func(tx pgx.Tx, locked *bankAccount) error {
			return i.writeTransactionsSnapshot(ctx, tx, locked, existing)
		})
		if err != nil {
			return fetchResult{}, err
		}
	}
	if b.RawTransactionsPayload == nil {
		err := i.writeSnapshotUnlessChanged(ctx, b, storedPayload, func(tx pgx.Tx, locked *bankAccount) error {
			return i.writeTransactionsSnapshot(ctx, tx, locked, []*Object{})
		})
		if err != nil {
			return fetchResult{}, err
		}
	}
	i.pendingRows[b.ID] = pendingRows
	return fetchResult{Success: true, Count: count, Truncated: truncated}, nil
}

func objectsToAny(rows []*Object) []any {
	out := make([]any, len(rows))
	for index, row := range rows {
		out[index] = row
	}
	return out
}

func rejectRows(rows []*Object, reject func(*Object) bool) ([]*Object, bool) {
	kept := make([]*Object, 0, len(rows))
	for _, row := range rows {
		if !reject(row) {
			kept = append(kept, row)
		}
	}
	return kept, len(kept) != len(rows)
}

// bookedKeys are the fingerprints and entry references of the rows not
// tagged _pending.
func bookedKeys(rows []*Object) (map[string]bool, map[string]bool) {
	fingerprints, refs := map[string]bool{}, map[string]bool{}
	for _, tx := range rows {
		if truthy(tx.Get("_pending")) {
			continue
		}
		if fp := computeExternalID(tx); fp != nil {
			fingerprints[*fp] = true
		}
		if ref := presence(tx.Get("entry_reference")); ref != nil {
			refs[rubyToS(ref)] = true
		}
	}
	return fingerprints, refs
}

func rowIDs(rows []*Object, ids []*string) map[*Object]*string {
	out := make(map[*Object]*string, len(rows))
	for index, row := range rows {
		out[row] = ids[index]
	}
	return out
}

func groupByID(rows []*Object, ids map[*Object]*string) map[string][]*Object {
	out := map[string][]*Object{}
	for _, row := range rows {
		if id := ids[row]; id != nil {
			out[*id] = append(out[*id], row)
		}
	}
	return out
}

// pendingRow is pending_row?.
func (i *importer) pendingRow(tx *Object) bool {
	return truthy(dig(tx, "extra", "enable_banking", "pending")) || truthy(tx.Get("_pending")) || unidentifiedHold(tx)
}

// rowDate is row_date: nil without a usable date.
func (i *importer) rowDate(tx *Object) *Date {
	if blank(or(tx.Get("booking_date"), tx.Get("value_date"), tx.Get("transaction_date"))) {
		return nil
	}
	date, err := transactionDate(tx, i.r.family.Timezone)
	if err != nil {
		return nil
	}
	return &date
}

func (i *importer) filterByDate(rows []*Object, start *Date) []*Object {
	if start == nil {
		return rows
	}
	kept, _ := rejectRows(rows, func(tx *Object) bool {
		date := i.rowDate(tx)
		return date != nil && date.before(*start)
	})
	return kept
}

// redeliveredCorrection is redelivered_correction?.
func (i *importer) redeliveredCorrection(stored, fetched *Object) bool {
	if i.pendingRow(fetched) && !i.pendingRow(stored) {
		return false
	}
	storedRef, fetchedRef := rubyToS(stored.Get("entry_reference")), rubyToS(fetched.Get("entry_reference"))
	if present(storedRef) || present(fetchedRef) {
		return storedRef == fetchedRef
	}
	storedDate := i.rowDate(stored)
	fetchedDate := i.rowDate(fetched)
	return storedDate != nil && fetchedDate != nil && storedDate.equal(*fetchedDate)
}

// mergeTransactionRows is merge_transaction_rows.
func mergeTransactionRows(existing, retained, fetched []*Object, ids map[*Object]*string) ([]*Object, []*Object) {
	retainedIDs := map[string]bool{}
	for _, row := range retained {
		if id := ids[row]; id != nil {
			retainedIDs[*id] = true
		}
	}
	var incoming []*Object
	for _, row := range fetched {
		if id := ids[row]; id != nil && present(*id) && !retainedIDs[*id] {
			incoming = append(incoming, row)
		}
	}
	positions := map[string]int{}
	nilPosition := -1
	for index, row := range existing {
		if id := ids[row]; id != nil {
			positions[*id] = index
		} else {
			nilPosition = index
		}
	}
	position := func(row *Object) int {
		if id := ids[row]; id != nil {
			if p, ok := positions[*id]; ok {
				return p
			}
		} else if nilPosition >= 0 {
			return nilPosition
		}
		return len(existing)
	}
	snapshot := append(append([]*Object(nil), retained...), incoming...)
	order := make([]int, len(snapshot))
	for index := range order {
		order[index] = index
	}
	sort.SliceStable(order, func(a, b int) bool {
		pa, pb := position(snapshot[order[a]]), position(snapshot[order[b]])
		if pa != pb {
			return pa < pb
		}
		return order[a] < order[b]
	})
	sorted := make([]*Object, len(snapshot))
	for index, from := range order {
		sorted[index] = snapshot[from]
	}
	return sorted, incoming
}

// contentKey is content_key: "" for none.
func (i *importer) contentKey(tx *Object) string {
	contentID := computeExternalID(tx.Except("transaction_id", "entry_reference"))
	if contentID == nil || !present(*contentID) {
		return ""
	}
	return fmt.Sprintf("%t\x00%s", i.pendingRow(tx), *contentID)
}

type rowPair struct{ old, new *Object }

// contentPairs is content_pairs.
func (i *importer) contentPairs(stored, fetched []*Object, storedIDs, fetchedIDs map[*Object]*string) []rowPair {
	fetchedByContent := map[string][]*Object{}
	for _, row := range fetched {
		key := i.contentKey(row)
		fetchedByContent[key] = append(fetchedByContent[key], row)
	}
	var keys []string
	storedByContent := map[string][]*Object{}
	for _, row := range stored {
		key := i.contentKey(row)
		if _, ok := storedByContent[key]; !ok {
			keys = append(keys, key)
		}
		storedByContent[key] = append(storedByContent[key], row)
	}
	var pairs []rowPair
	for _, key := range keys {
		newRows := fetchedByContent[key]
		if key == "" || len(newRows) == 0 {
			continue
		}
		unpaired := append([]*Object(nil), newRows...)
		var unchanged []rowPair
		var rotated []*Object
		for _, oldRow := range storedByContent[key] {
			oldID := storedIDs[oldRow]
			index := -1
			if oldID != nil && present(*oldID) {
				for at, row := range unpaired {
					if id := fetchedIDs[row]; id != nil && *id == *oldID {
						index = at
						break
					}
				}
			}
			if index >= 0 {
				unchanged = append(unchanged, rowPair{oldRow, unpaired[index]})
				unpaired = append(unpaired[:index:index], unpaired[index+1:]...)
			} else {
				rotated = append(rotated, oldRow)
			}
		}
		pairs = append(pairs, unchanged...)
		for index, oldRow := range rotated {
			if index < len(unpaired) {
				pairs = append(pairs, rowPair{oldRow, unpaired[index]})
			}
		}
	}
	return pairs
}

func (i *importer) contentPairsFirst(stored, fetched []*Object, storedIDs, fetchedIDs map[*Object]*string) []*Object {
	var out []*Object
	for _, pair := range i.contentPairs(stored, fetched, storedIDs, fetchedIDs) {
		out = append(out, pair.old)
	}
	return out
}

// deduplicate is deduplicate_api_transactions.
func (i *importer) deduplicate(rows []*Object) []*Object {
	distinct := func(tx *Object) bool { return present(tx.Get("entry_reference")) && !pendingPayload(tx) }
	referenceGroups := map[string]bool{}
	for _, tx := range rows {
		if distinct(tx) {
			referenceGroups[contentDedupKey(tx)] = true
		}
	}
	seen := map[string]bool{}
	var kept []*Object
	for _, tx := range rows {
		key := contentDedupKey(tx)
		if referenceGroups[key] {
			if !distinct(tx) {
				continue
			}
			key = key + "\x00ref\x00" + rubyInspect(tx.Get("entry_reference"))
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, tx)
	}
	if removed := len(rows) - len(kept); removed > 0 {
		i.r.log.Info("EnableBankingItem::Importer - Removed content-level duplicates from API response", "removed", removed)
	}
	return kept
}

// contentDedupKey is build_transaction_content_key.
func contentDedupKey(tx *Object) string {
	parts := []any{
		or(presence(tx.Get("booking_date")), presence(tx.Get("value_date")), tx.Get("transaction_date")),
		or(presence(dig(tx, "transaction_amount", "amount")), tx.Get("amount")),
		or(presence(dig(tx, "transaction_amount", "currency")), tx.Get("currency")),
		or(presence(dig(tx, "creditor", "name")), tx.Get("creditor_name")),
		or(presence(dig(tx, "debtor", "name")), tx.Get("debtor_name")),
		remittanceKey(tx.Get("remittance_information")),
		tx.Get("transaction_id"),
		tx.Get("credit_debit_indicator"),
	}
	texts := make([]string, len(parts))
	for index, part := range parts {
		texts[index] = rubyToS(part)
	}
	return strings.Join(texts, "\x1F")
}

// fetchPaginated is fetch_paginated_transactions: the rows and whether the
// fetch stopped before its last page.
func (i *importer) fetchPaginated(ctx context.Context, b *bankAccount, start *Date, status, strategy string) ([]*Object, bool, error) {
	r := i.r
	var all []*Object
	var continuation, previous *string
	maxPages := maxPaginationPages
	if strategy != "" {
		maxPages = maxLongestPaginationPages
	}
	truncatedBy := func(message string) ([]*Object, bool, error) {
		r.log.Warn(message)
		i.pendingSetIncomplete[b.ID] = true
		if strategy != "" {
			metadata := NewObject().
				Set("enable_banking_item_id", r.item.ID).
				Set("enable_banking_account_id", b.ID).
				Set("uid", stringOrNil(b.UID)).
				Set("transactions_kept", intNumber(len(all))).
				Set("reason", message)
			r.captureDebugLog(ctx, r.pool, debugLog{
				Category: "provider_sync_error", Level: "warn", Source: importerSource, FamilyID: &r.item.FamilyID,
				AccountProviderID: b.AccountProviderID, Metadata: metadata,
				Message: "Enable Banking strategy=longest transaction fetch stopped early; kept partial history",
			})
		}
		return all, true, nil
	}
	for page := 1; ; page++ {
		if page > maxPages {
			return truncatedBy(fmt.Sprintf("EnableBankingItem::Importer - Pagination limit exceeded for account %s (status=%s). Stopped after %d pages.", deref(b.UID), status, maxPages))
		}
		query := enablebanking.TransactionsQuery{
			ContinuationKey: continuation, TransactionStatus: status, Strategy: strategy,
			PSU: r.psuHeaders(), Today: r.today().Time,
		}
		if start != nil {
			query.DateFrom = ptr(start.Time)
		}
		text, err := r.provider.AccountTransactions(ctx, b.apiAccountID(), query)
		var data *Object
		if err == nil {
			data, err = parseResponseObject(text)
		}
		if err != nil {
			var providerErr *enablebanking.Error
			if !errors.As(err, &providerErr) || (providerErr.Type != "validation_error" && providerErr.Type != "bad_request") ||
				page == 1 || providerErr.WrongTransactionsPeriod() {
				return nil, false, err
			}
			r.log.Error("EnableBankingItem::Importer - Validation error mid-pagination", "uid", deref(b.UID), "status", status, "error", err)
			i.capturePaginationTruncation(ctx, b, status, page-1, len(all), providerErr)
			i.pendingSetIncomplete[b.ID] = true
			return all, true, nil
		}
		transactions, _ := data.Get("transactions").([]any)
		for _, tx := range transactions {
			if object, ok := tx.(*Object); ok {
				all = append(all, object)
			} else {
				all = append(all, NewObject())
			}
		}
		previous = continuation
		continuation = nil
		if key := data.Get("continuation_key"); key != nil {
			continuation = ptr(rubyToS(key))
		}
		if continuation != nil && present(*continuation) && previous != nil && *continuation == *previous {
			return truncatedBy(fmt.Sprintf("EnableBankingItem::Importer - Repeated continuation_key detected for account %s (status=%s). Breaking after %d pages.", deref(b.UID), status, page))
		}
		if continuation == nil || !present(*continuation) {
			return all, false, nil
		}
	}
}

// parseResponseObject reads a provider response body as a hash (an empty
// one for anything else).
func parseResponseObject(text string) (*Object, error) {
	parsed, err := parseJSON([]byte(text))
	if err != nil {
		return nil, err
	}
	if object, ok := parsed.(*Object); ok {
		return object, nil
	}
	return NewObject(), nil
}

func (i *importer) capturePaginationTruncation(ctx context.Context, b *bankAccount, status string, pages, kept int, err *enablebanking.Error) {
	r := i.r
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("enable_banking_account_id", b.ID).
		Set("uid", stringOrNil(b.UID)).
		Set("transaction_status", status).
		Set("pages_kept", intNumber(pages)).
		Set("transactions_kept", intNumber(kept)).
		Set("error_type", err.Type).
		Set("provider_error", sanitizedProviderError(err))
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync_error", Level: "error", Source: importerSource, FamilyID: &r.item.FamilyID,
		AccountProviderID: b.AccountProviderID, Metadata: metadata,
		Message: "Enable Banking transaction pagination truncated by a validation error mid-fetch; kept partial results instead of failing the sync",
	})
}

func (i *importer) capturePendingUnsupported(ctx context.Context, b *bankAccount, err *enablebanking.Error) {
	r := i.r
	metadata := NewObject().
		Set("enable_banking_item_id", r.item.ID).
		Set("enable_banking_account_id", b.ID).
		Set("uid", stringOrNil(b.UID)).
		Set("error_type", err.Type).
		Set("provider_error", sanitizedProviderError(err))
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category: "provider_sync_error", Level: "warn", Source: importerSource, FamilyID: &r.item.FamilyID,
		AccountProviderID: b.AccountProviderID, Metadata: metadata, Message: pendingUnsupportedText,
	})
}

// writeSnapshotUnlessChanged is write_snapshot_unless_changed: under the
// row lock, write only when the stored payload is still the one read
// before the fetch. b follows what was written.
func (i *importer) writeSnapshotUnlessChanged(ctx context.Context, b *bankAccount, stored any, write func(tx pgx.Tx, locked *bankAccount) error) error {
	return inTx(ctx, i.r.pool, func(tx pgx.Tx) error {
		locked, err := i.r.reloadBankAccount(ctx, tx, b.ID, true)
		if err != nil {
			return err
		}
		*b = *locked
		if !rubyEqual(locked.RawTransactionsPayload, stored) {
			i.r.log.Info("EnableBankingItem::Importer - snapshot changed during sync, skipping write", "uid", deref(b.UID))
			return nil
		}
		if err := write(tx, locked); err != nil {
			return err
		}
		b.RawTransactionsPayload = locked.RawTransactionsPayload
		return nil
	})
}

// writeTransactionsSnapshot is upsert_enable_banking_transactions_snapshot!
// through write_unless_ignored.
func (i *importer) writeTransactionsSnapshot(ctx context.Context, tx pgx.Tx, locked *bankAccount, rows []*Object) error {
	if locked.Ignored {
		return nil
	}
	payload := objectsToAny(rows)
	encrypted, err := i.r.encryptJSON(payload)
	if err != nil {
		return err
	}
	c := changes{}
	c.set("raw_transactions_payload", encrypted)
	if err := c.update(ctx, tx, "enable_banking_accounts", locked.ID, i.r.now()); err != nil {
		return err
	}
	locked.RawTransactionsPayload = payload
	return nil
}

// rekeyRotatedIdentifiers is rekey_rotated_identifiers!.
func (i *importer) rekeyRotatedIdentifiers(ctx context.Context, tx pgx.Tx, b *bankAccount, existing, next, superseded, fetched []*Object) error {
	if b.Account == nil || len(superseded) == 0 {
		return nil
	}
	timezone, err := i.r.accountTimezone(ctx, b.Account)
	if err != nil {
		return err
	}
	scope := &accountScope{ID: b.Account.ID, Currency: b.Account.Currency, Timezone: timezone}
	oldList, err := externalIDsFor(ctx, tx, existing, scope)
	if err != nil {
		return err
	}
	newList, err := externalIDsFor(ctx, tx, next, scope)
	if err != nil {
		return err
	}
	oldIDs, newIDs := rowIDs(existing, oldList), rowIDs(next, newList)
	type rename struct {
		old, new string
		row      *Object
	}
	var renames []rename
	for _, pair := range i.contentPairs(superseded, fetched, oldIDs, newIDs) {
		oldID, newID := oldIDs[pair.old], newIDs[pair.new]
		if oldID != nil && newID != nil && present(*oldID) && present(*newID) && *oldID != *newID {
			renames = append(renames, rename{*oldID, *newID, pair.new})
		}
	}
	if len(renames) == 0 {
		return nil
	}
	var newKeys, oldKeys []string
	for _, item := range renames {
		newKeys = append(newKeys, item.new)
		oldKeys = append(oldKeys, item.old)
	}
	takenEntries, err := enableBankingEntries(ctx, tx, b.Account.ID, newKeys, false)
	if err != nil {
		return err
	}
	taken := map[string]bool{}
	for id := range takenEntries {
		taken[id] = true
	}
	byOldID, err := enableBankingEntries(ctx, tx, b.Account.ID, oldKeys, true)
	if err != nil {
		return err
	}
	for _, item := range renames {
		if taken[item.new] {
			continue
		}
		entry := byOldID[item.old]
		if entry == nil || entry.ExternalID != item.old {
			continue
		}
		if err := updateColumns(ctx, tx, "entries", entry.ID, []string{"external_id"}, item.new); err != nil {
			return err
		}
		entry.ExternalID = item.new
		taken[item.new] = true
		if !i.pendingRow(item.row) && entry.isTransaction() {
			var reference *string
			if text := rubyToS(item.row.Get("entry_reference")); present(text) {
				reference = &text
			}
			if err := updateColumns(ctx, tx, "transactions", entry.EntryableID, []string{"provider_entry_reference"}, reference); err != nil {
				return err
			}
		}
	}
	return nil
}
