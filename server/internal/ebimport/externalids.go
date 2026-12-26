package ebimport

import (
	"context"
	"fmt"
	"time"

	"github.com/shopspring/decimal"
)

// storedEntry is what external_ids_for and the rekeying read of an entry
// already imported from Enable Banking.
type storedEntry struct {
	ID                     string
	ExternalID             string
	Amount                 decimal.Decimal
	Currency               *string
	Date                   Date
	EntryableType          string
	EntryableID            string
	Excluded               bool
	UserModified           bool
	ImportLocked           bool
	LockedAttributes       *Object
	ProviderEntryReference *string
	Extra                  *Object
	Kind                   string
	MerchantID             *string
	TransactionLocked      *Object
}

func (e *storedEntry) locked(attr string) bool { return present(e.LockedAttributes.Get(attr)) }

func (e *storedEntry) protectedFromSync() bool { return e.Excluded || e.UserModified || e.ImportLocked }

func (e *storedEntry) isTransaction() bool { return e.EntryableType == "Transaction" }

// accountScope is what the external id rules read of the linked account.
type accountScope struct {
	ID       string
	Currency *string
	Timezone *string
}

const storedEntryColumns = `e.id, e.external_id, e.amount::text, e.currency, e.date, e.entryable_type, e.entryable_id,
	e.excluded, e.user_modified, e.import_locked, e.locked_attributes::text,
	t.provider_entry_reference, t.extra::text, t.kind, t.merchant_id, t.locked_attributes::text`

const storedEntryJoin = ` LEFT JOIN transactions t ON e.entryable_type = 'Transaction' AND t.id = e.entryable_id`

func scanStoredEntry(row interface{ Scan(...any) error }) (*storedEntry, error) {
	var e storedEntry
	var externalID, amount, locked, extra, kind, txLocked *string
	var rawDate *time.Time
	err := row.Scan(&e.ID, &externalID, &amount, &e.Currency, &rawDate, &e.EntryableType, &e.EntryableID,
		&e.Excluded, &e.UserModified, &e.ImportLocked, &locked,
		&e.ProviderEntryReference, &extra, &kind, &e.MerchantID, &txLocked)
	if err != nil {
		return nil, fmt.Errorf("scan entry: %w", err)
	}
	e.ExternalID = deref(externalID)
	if amount != nil {
		if e.Amount, err = decimal.NewFromString(*amount); err != nil {
			return nil, err
		}
	}
	if rawDate != nil {
		e.Date = newDate(*rawDate)
	}
	e.Kind = deref(kind)
	if e.LockedAttributes, err = objectColumn(locked); err != nil {
		return nil, err
	}
	if e.Extra, err = objectColumn(extra); err != nil {
		return nil, err
	}
	if e.TransactionLocked, err = objectColumn(txLocked); err != nil {
		return nil, err
	}
	return &e, nil
}

// objectColumn is a jsonb column read as a hash (empty for NULL or a
// non-hash).
func objectColumn(text *string) (*Object, error) {
	value, err := parseJSONText(text)
	if err != nil {
		return nil, err
	}
	if object, ok := value.(*Object); ok {
		return object, nil
	}
	return NewObject(), nil
}

// enableBankingEntries is account.entries.where(source: "enable_banking",
// external_id: ids) by external id.
func enableBankingEntries(ctx context.Context, db conn, accountID string, ids []string, forUpdate bool) (map[string]*storedEntry, error) {
	if len(ids) == 0 {
		return map[string]*storedEntry{}, nil
	}
	sql := `SELECT ` + storedEntryColumns + ` FROM entries e` + storedEntryJoin +
		` WHERE e.account_id = $1 AND e.source = 'enable_banking' AND e.external_id = ANY($2)`
	if forUpdate {
		sql += ` FOR UPDATE OF e`
	}
	rows, err := db.Query(ctx, sql, accountID, ids)
	if err != nil {
		return nil, fmt.Errorf("enable banking entries: %w", err)
	}
	defer rows.Close()
	out := map[string]*storedEntry{}
	for rows.Next() {
		e, err := scanStoredEntry(rows)
		if err != nil {
			return nil, err
		}
		out[e.ExternalID] = e
	}
	return out, rows.Err()
}

// externalIDsFor is EnableBankingEntry::Processor.external_ids_for: one id
// per row; booked rows sharing a transaction_id are told apart by
// entry_reference. account is nil where Rails passes none.
func externalIDsFor(ctx context.Context, db conn, rows []*Object, account *accountScope) ([]*string, error) {
	ids := make([]*string, len(rows))
	for i, row := range rows {
		ids[i] = computeExternalID(row)
	}
	ref := func(i int) string { return rubyToS(rows[i].Get("entry_reference")) }
	suffixed := func(i int) string { return deref(ids[i]) + "_" + md5Hex(ref(i)) }

	var groupOrder []string
	groups := map[string][]int{}
	for i, row := range rows {
		if !present(row.Get("transaction_id")) || pendingPayload(row) {
			continue
		}
		key := deref(ids[i])
		if _, ok := groups[key]; !ok {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], i)
	}
	stored := map[string]*storedEntry{}
	if account != nil && len(groupOrder) > 0 {
		var lookup []string
		for _, key := range groupOrder {
			lookup = append(lookup, key)
			for _, i := range groups[key] {
				lookup = append(lookup, suffixed(i))
			}
		}
		var err error
		if stored, err = enableBankingEntries(ctx, db, account.ID, lookup, false); err != nil {
			return nil, err
		}
	}
	suffixedIDs := make([]string, len(rows))
	for _, key := range groupOrder {
		for _, i := range groups[key] {
			suffixedIDs[i] = suffixed(i)
		}
	}
	for _, key := range groupOrder {
		owner := groupOwner(rows, groups[key], stored[key], stored, suffixedIDs, ref, account)
		for _, i := range groups[key] {
			if owner < 0 || ref(i) != ref(owner) {
				ids[i] = ptr(suffixedIDs[i])
			}
		}
	}
	return ids, nil
}

// groupOwner picks the row of a shared transaction_id that keeps the plain
// id, or -1 for none.
func groupOwner(rows []*Object, indexes []int, legacy *storedEntry, stored map[string]*storedEntry, suffixedIDs []string, ref func(int) string, account *accountScope) int {
	var free []int
	for _, i := range indexes {
		if _, ok := stored[suffixedIDs[i]]; !ok {
			free = append(free, i)
		}
	}
	var kept *string
	if legacy != nil && legacy.isTransaction() {
		kept = legacy.ProviderEntryReference
	}
	matchCurrency := (kept != nil && present(*kept)) || legacy == nil || !legacy.locked("currency")
	score := func(i int) int { return movementMatch(legacy, rows[i], account, matchCurrency) }
	otherCurrency := func(i int) int {
		if !matchCurrency && movementMatch(legacy, rows[i], account, true) == 0 {
			return 1
		}
		return 0
	}
	owner := -1
	bestScore, bestOther := 0, 0
	for _, i := range free {
		s, o := score(i), otherCurrency(i)
		if owner < 0 || s > bestScore || (s == bestScore && o > bestOther) {
			owner, bestScore, bestOther = i, s, o
		}
	}
	keptInPayload := false
	if kept != nil {
		for _, i := range indexes {
			if ref(i) == *kept {
				keptInPayload = true
			}
		}
	}
	if kept != nil && keptInPayload {
		owner = -1
		for _, i := range free {
			if ref(i) == *kept {
				owner = i
				break
			}
		}
	}
	ownDate := legacy != nil && (legacy.locked("date") || (legacy.isTransaction() && legacy.Extra.Has("auto_claimed_pending_ids")))
	if kept != nil && !keptInPayload && owner >= 0 {
		limit := 2
		if ownDate {
			limit = 1
		}
		if score(owner) < limit {
			owner = -1
		}
	}
	if kept == nil && owner >= 0 && legacy != nil && len(free) < len(indexes) && score(owner) == 0 &&
		!legacy.protectedFromSync() && !legacy.locked("amount") && !legacy.locked("currency") {
		owner = -1
	}
	return owner
}

// movementMatch is movement_match: 2 for the same signed amount, currency
// and date as the entry, 1 without the date, 0 otherwise.
func movementMatch(entry *storedEntry, data *Object, account *accountScope, matchCurrency bool) int {
	amountValue := presentOr(dig(data, "transaction_amount", "amount"), data.Get("amount"))
	if entry == nil || blank(amountValue) || account == nil {
		return 0
	}
	amount, ok := bigDecimal(amountValue)
	if !ok {
		return 0
	}
	signed := amount.Abs()
	if data.Get("credit_debit_indicator") == "CRDT" {
		signed = signed.Neg()
	}
	currency := parseCurrency(dig(data, "transaction_amount", "currency"))
	if currency == nil {
		currency = parseCurrency(data.Get("currency"))
	}
	if currency == nil {
		currency = account.Currency
	}
	if !entry.Amount.Equal(signed) || (matchCurrency && !equalPtr(entry.Currency, currency)) {
		return 0
	}
	date, err := transactionDate(data, account.Timezone)
	if err != nil {
		return 0
	}
	if entry.Date.equal(date) {
		return 2
	}
	return 1
}
