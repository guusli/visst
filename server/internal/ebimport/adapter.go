package ebimport

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/shopspring/decimal"
)

// importAdapter is Account::ProviderImportAdapter for one account.
type importAdapter struct {
	r       *run
	account *account
	skipped int
}

// importArgs are import_transaction's arguments as EnableBankingEntry::Processor
// passes them (no category or kind; no namespaces replaced).
type importArgs struct {
	ExternalID           string
	Amount               decimal.Decimal
	Currency             string
	Date                 Date
	Name                 string
	Source               string
	MerchantID           *string
	Notes                *string
	Extra                *Object
	PendingTransactionID *string
	AllowHeuristic       bool
}

// argumentError is Ruby's ArgumentError.
type argumentError struct{ message string }

func (e *argumentError) Error() string { return e.message }

// importTransaction is import_transaction, in one transaction.
func (a *importAdapter) importTransaction(ctx context.Context, args importArgs) (*entryRec, error) {
	if blankString(args.ExternalID) {
		return nil, &argumentError{"external_id is required"}
	}
	var result *entryRec
	err := inTx(ctx, a.r.pool, func(tx pgx.Tx) error {
		var err error
		result, err = a.importInTx(ctx, tx, args)
		return err
	})
	return result, err
}

func (a *importAdapter) importInTx(ctx context.Context, tx pgx.Tx, args importArgs) (*entryRec, error) {
	r := a.r
	entry, err := loadEntry(ctx, tx, `e.account_id = $1 AND e.external_id = $2 AND e.source = $3`, a.account.ID, args.ExternalID, args.Source)
	if err != nil {
		return nil, err
	}
	if entry == nil {
		entry = newTransactionEntry(a.account.ID)
		entry.ExternalID, entry.Source = ptr(args.ExternalID), ptr(args.Source)
	}
	if entry.persisted && entry.EntryableType != "Transaction" {
		return nil, &argumentError{fmt.Sprintf("Entry with external_id '%s' already exists with different entryable type: %s", args.ExternalID, entry.EntryableType)}
	}
	incomingPending := args.Extra != nil && pendingExtra(args.Extra)

	if entry.persisted && !incomingPending && entry.autoExcludedPending() && (entry.UserModified || !entry.ImportLocked) {
		entry.setExcluded(false)
		if err := r.saveEntry(ctx, tx, entry); err != nil {
			return nil, err
		}
	}

	if entry.persisted {
		if reason := entry.skipReason(); reason != "" {
			if reason == "user_modified" && !incomingPending && entry.isTransaction() && entry.tx.pending() {
				entry.tx.Extra = clearPendingFlags(entry.tx.Extra)
				if err := r.saveTx(ctx, tx, entry); err != nil {
					return nil, err
				}
			}
			a.skipped++
			return entry, nil
		}
	}

	if !entry.persisted && args.AllowHeuristic {
		scheduled, err := a.findScheduledTransaction(ctx, tx, args.Date, args.Amount, args.Currency)
		if err != nil {
			return nil, err
		}
		var duplicate *entryRec
		if scheduled == nil {
			if duplicate, err = a.findDuplicateTransaction(ctx, tx, args.Date, args.Amount, args.Currency); err != nil {
				return nil, err
			}
		}
		if scheduled != nil {
			entry = scheduled
			entry.ExternalID, entry.Source, entry.Date = ptr(args.ExternalID), ptr(args.Source), datePtr(args.Date)
		} else if duplicate != nil {
			if duplicate.protectedFromSync() {
				duplicate.ExternalID, duplicate.Source = ptr(args.ExternalID), ptr(args.Source)
				if err := r.saveEntry(ctx, tx, duplicate); err != nil {
					return nil, err
				}
				a.skipped++
				return duplicate, nil
			}
			entry = duplicate
			entry.ExternalID, entry.Source = ptr(args.ExternalID), ptr(args.Source)
		}
	}

	var pendingEntryDate *Date
	if !entry.persisted && !incomingPending {
		var match *entryRec
		if args.PendingTransactionID != nil && present(*args.PendingTransactionID) {
			if match, err = loadEntry(ctx, tx, `e.account_id = $1 AND e.external_id = $2 AND e.source = $3`, a.account.ID, *args.PendingTransactionID, args.Source); err != nil {
				return nil, err
			}
		}
		if match == nil && args.AllowHeuristic {
			if match, err = a.findPendingTransaction(ctx, tx, args.Date, args.Amount, args.Currency, args.Source); err != nil {
				return nil, err
			}
		}
		if match != nil {
			oldExternalID := match.ExternalID
			pendingEntryDate = match.Date
			entry = match
			entry.ExternalID = ptr(args.ExternalID)
			if entry.isTransaction() {
				ex := clearPendingFlags(entry.tx.Extra)
				if oldExternalID != nil && present(*oldExternalID) {
					claims := arrayWrap(ex.Get("auto_claimed_pending_ids"))
					claims = append(append([]any(nil), claims...), *oldExternalID)
					ex.Set("auto_claimed_pending_ids", uniqValues(claims))
				}
				entry.tx.Extra = ex
			}
		}
	}

	if !incomingPending && entry.isTransaction() && entry.tx.pending() {
		entry.tx.Extra = clearPendingFlags(entry.tx.Extra)
	}

	isNewPosted := !entry.persisted && !incomingPending

	effectiveDate := datePtr(args.Date)
	if pendingEntryDate != nil {
		effectiveDate = pendingEntryDate
	} else if entry.persisted && entry.isTransaction() && entry.tx.Extra.Has("auto_claimed_pending_ids") {
		effectiveDate = entry.Date
	}
	setDate, setMoney := true, true
	if entry.persisted {
		setDate = !entry.locked("date")
		setMoney = !(entry.locked("amount") || entry.locked("currency"))
	}
	if setMoney {
		entry.setAmount(args.Amount)
		entry.Currency = ptr(args.Currency)
	}
	if setDate {
		entry.Date = effectiveDate
	}

	if err := a.enrichEntry(ctx, tx, entry, "name", args.Name); err != nil {
		return nil, err
	}
	if args.MerchantID != nil {
		if err := a.enrichMerchant(ctx, tx, entry, *args.MerchantID); err != nil {
			return nil, err
		}
	}
	if args.Notes != nil && present(*args.Notes) {
		if err := a.enrichEntry(ctx, tx, entry, "notes", *args.Notes); err != nil {
			return nil, err
		}
	}

	if present(args.Extra) && entry.isTransaction() {
		entry.tx.Extra = deepMerge(entry.tx.Extra, args.Extra)
		if err := r.saveTx(ctx, tx, entry); err != nil {
			return nil, err
		}
	}

	if a.account.accountableType() == "Loan" && entry.Amount != nil && entry.Amount.IsNegative() && entry.isTransaction() {
		kind, err := a.kindForEntry(ctx, tx, entry, "loan_payment")
		if err != nil {
			return nil, err
		}
		entry.tx.Kind = kind
	}

	if err := r.saveEntry(ctx, tx, entry); err != nil {
		return nil, err
	}
	if entry.tx != nil && entry.tx.changed() {
		if err := r.saveTx(ctx, tx, entry); err != nil {
			return nil, err
		}
	}

	if isNewPosted && args.AllowHeuristic {
		if err := a.suggestDuplicate(ctx, tx, entry, args); err != nil {
			return nil, err
		}
	}
	return entry, nil
}

// suggestDuplicate stores a fuzzy or low-confidence pending match on the
// pending entry, as import_transaction does after saving a new booked row.
func (a *importAdapter) suggestDuplicate(ctx context.Context, tx pgx.Tx, entry *entryRec, args importArgs) error {
	fuzzy, err := a.findPendingFuzzy(ctx, tx, args)
	if err != nil {
		return err
	}
	if fuzzy != nil {
		return a.storeDuplicateSuggestion(ctx, tx, fuzzy, entry, "fuzzy_amount_match", args.Amount, "medium")
	}
	low, err := a.findPendingLowConfidence(ctx, tx, args)
	if err != nil || low == nil {
		return err
	}
	return a.storeDuplicateSuggestion(ctx, tx, low, entry, "low_confidence_match", args.Amount, "low")
}

// enrichEntry is entry.enrich_attribute(attr, value, source:) for name or
// notes: skipped when locked or unchanged; saved in a savepoint (a failed
// validation rolls it back and leaves the value assigned); logged unless the
// entry was new.
func (a *importAdapter) enrichEntry(ctx context.Context, tx pgx.Tx, entry *entryRec, attr, value string) error {
	if entry.locked(attr) {
		return nil
	}
	field := &entry.Name
	if attr == "notes" {
		field = &entry.Notes
	}
	if *field != nil && **field == value {
		return nil
	}
	wasNew := !entry.persisted
	*field = ptr(value)
	return a.enrichSave(ctx, tx, func(db conn) error {
		if err := a.r.saveEntry(ctx, db, entry); err != nil {
			return err
		}
		if wasNew {
			return nil
		}
		return a.r.logEnrichment(ctx, db, "Entry", entry.ID, attr, value)
	})
}

// enrichMerchant is entry.transaction.enrich_attribute(:merchant_id, ...).
func (a *importAdapter) enrichMerchant(ctx context.Context, tx pgx.Tx, entry *entryRec, merchantID string) error {
	t := entry.tx
	if t == nil || t.locked("merchant_id") || equalPtr(t.MerchantID, &merchantID) {
		return nil
	}
	wasNew := !t.persisted
	t.MerchantID = ptr(merchantID)
	return a.enrichSave(ctx, tx, func(db conn) error {
		if !t.persisted {
			if err := a.r.saveTx(ctx, db, entry); err != nil {
				return err
			}
			if !entry.persisted {
				if err := a.r.saveEntry(ctx, db, entry); err != nil {
					return err
				}
			}
		} else if err := a.r.saveTx(ctx, db, entry); err != nil {
			return err
		}
		if wasNew {
			return nil
		}
		return a.r.logEnrichment(ctx, db, "Transaction", t.ID, "merchant_id", merchantID)
	})
}

// enrichSave runs an enrichment's save in a savepoint; a validation error
// rolls it back silently, as `raise ActiveRecord::Rollback unless save`.
func (a *importAdapter) enrichSave(ctx context.Context, tx pgx.Tx, save func(db conn) error) error {
	err := inTx(ctx, tx, func(sp pgx.Tx) error { return save(sp) })
	var invalid *validationError
	if errors.As(err, &invalid) {
		return nil
	}
	return err
}

// clearPendingFlags is clear_pending_flags_from_extra.
func clearPendingFlags(extra *Object) *Object {
	ex := extra.Clone()
	if ex == nil {
		ex = NewObject()
	}
	provider, ok := ex.Get("enable_banking").(*Object)
	if !ex.Has("enable_banking") || !ok {
		return ex
	}
	provider.Delete("pending")
	if provider.Len() == 0 {
		ex.Delete("enable_banking")
	}
	return ex
}

func uniqValues(values []any) []any {
	var out []any
	for _, v := range values {
		seen := false
		for _, o := range out {
			if rubyEqual(o, v) {
				seen = true
				break
			}
		}
		if !seen {
			out = append(out, v)
		}
	}
	return out
}

// findScheduledTransaction is find_scheduled_transaction: a manual entry
// created before its date, within 7 days, closest first.
func (a *importAdapter) findScheduledTransaction(ctx context.Context, db conn, date Date, amount decimal.Decimal, currency string) (*entryRec, error) {
	candidates, err := loadEntries(ctx, db, `e.account_id = $1 AND e.entryable_type = 'Transaction' AND e.external_id IS NULL
		AND e.amount = $2 AND e.currency = $3 AND e.date BETWEEN $4 AND $5 AND e.created_at < e.date`,
		a.account.ID, roundScale(amount, 4).String(), currency, date.addDays(-7).String(), date.addDays(7).String())
	if err != nil {
		return nil, err
	}
	return closestEntry(candidates, date), nil
}

func closestEntry(candidates []*entryRec, date Date) *entryRec {
	var best *entryRec
	bestDistance := 0
	for _, c := range candidates {
		distance := absInt(c.Date.daysUntil(date))
		if best == nil || distance < bestDistance || (distance == bestDistance && c.CreatedAt.Before(best.CreatedAt)) {
			best, bestDistance = c, distance
		}
	}
	return best
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// findDuplicateTransaction is find_duplicate_transaction with its defaults:
// a manual entry of that day, oldest first.
func (a *importAdapter) findDuplicateTransaction(ctx context.Context, db conn, date Date, amount decimal.Decimal, currency string) (*entryRec, error) {
	return loadEntry(ctx, db, `e.account_id = $1 AND e.entryable_type = 'Transaction' AND e.amount = $2 AND e.currency = $3
		AND e.parent_entry_id IS NULL AND e.date = $4 AND e.external_id IS NULL ORDER BY e.created_at ASC`,
		a.account.ID, roundScale(amount, 4).String(), currency, date.String())
}

// findPendingTransaction is find_pending_transaction: the one pending entry
// of that amount up to 8 days before.
func (a *importAdapter) findPendingTransaction(ctx context.Context, db conn, date Date, amount decimal.Decimal, currency, source string) (*entryRec, error) {
	candidates, err := loadEntries(ctx, db, `e.account_id = $1 AND e.entryable_type = 'Transaction' AND t.id IS NOT NULL AND e.source = $2
		AND e.amount = $3 AND e.currency = $4 AND e.date BETWEEN $5 AND $6 AND `+pendingSQLFor("t")+` AND e.excluded = FALSE LIMIT 2`,
		a.account.ID, source, roundScale(amount, 4).String(), currency, date.addDays(-8).String(), date.String())
	if err != nil || len(candidates) != 1 {
		return nil, err
	}
	return candidates[0], nil
}

func pendingSQLFor(alias string) string {
	return `(COALESCE(` + alias + `.extra -> 'enable_banking' ->> 'pending', '') NOT IN (` + pendingFalseValuesSQL + `))`
}

// pendingCandidates are the pending entries of find_pending_transaction_fuzzy
// and _low_confidence.
func (a *importAdapter) pendingCandidates(ctx context.Context, db conn, args importArgs, min, max decimal.Decimal, extra string, extraArgs ...any) ([]*entryRec, error) {
	where := `e.account_id = $1 AND e.entryable_type = 'Transaction' AND t.id IS NOT NULL AND e.source = $2 AND e.currency = $3
		AND e.date BETWEEN $4 AND $5 AND ABS(e.amount) BETWEEN $6 AND $7 AND ` + pendingSQLFor("t") + extra
	queryArgs := append([]any{a.account.ID, args.Source, args.Currency, args.Date.addDays(-3).String(), args.Date.String(), min.String(), max.String()}, extraArgs...)
	return loadEntries(ctx, db, where, queryArgs...)
}

// findPendingFuzzy is find_pending_transaction_fuzzy.
func (a *importAdapter) findPendingFuzzy(ctx context.Context, db conn, args importArgs) (*entryRec, error) {
	abs := args.Amount.Abs()
	min := abs.DivRound(decimal.RequireFromString("1.3"), 18)
	if args.MerchantID != nil {
		matches, err := a.pendingCandidates(ctx, db, args, min, abs, ` AND t.merchant_id = $8`, *args.MerchantID)
		if err != nil {
			return nil, err
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
	}
	words := nameWords(args.Name)
	if words == "" {
		return nil, nil
	}
	candidates, err := a.pendingCandidates(ctx, db, args, min, abs, "")
	if err != nil {
		return nil, err
	}
	var matches []*entryRec
	for _, c := range candidates {
		if nameWords(deref(c.Name)) == words {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, nil
}

// findPendingLowConfidence is find_pending_transaction_low_confidence.
func (a *importAdapter) findPendingLowConfidence(ctx context.Context, db conn, args importArgs) (*entryRec, error) {
	if args.MerchantID == nil || blankString(args.Name) {
		return nil, nil
	}
	words := nameWords(args.Name)
	if words == "" {
		return nil, nil
	}
	abs := args.Amount.Abs()
	min := abs.DivRound(decimal.NewFromInt(2), 18)
	max := abs.Mul(decimal.RequireFromString("0.77"))
	candidates, err := a.pendingCandidates(ctx, db, args, min, max, ` AND t.merchant_id = $8`, *args.MerchantID)
	if err != nil {
		return nil, err
	}
	var matches []*entryRec
	for _, c := range candidates {
		if nameWords(deref(c.Name)) == words {
			matches = append(matches, c)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, nil
}

var nonWordChars = regexp.MustCompile(`[^a-z0-9\s]`)

// nameWords is name.downcase.gsub(/[^a-z0-9\s]/, "").split.first(3).join(" ").
func nameWords(name string) string {
	cleaned := nonWordChars.ReplaceAllString(strings.ToLower(name), "")
	words := strings.FieldsFunc(cleaned, func(c rune) bool {
		return c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r' || c == 0
	})
	if len(words) > 3 {
		words = words[:3]
	}
	return strings.Join(words, " ")
}

// storeDuplicateSuggestion is store_duplicate_suggestion.
func (a *importAdapter) storeDuplicateSuggestion(ctx context.Context, tx pgx.Tx, pending, posted *entryRec, reason string, postedAmount decimal.Decimal, confidence string) error {
	if !pending.isTransaction() {
		return nil
	}
	if present(pending.tx.Extra.Get("potential_posted_match")) {
		return nil
	}
	if posted.isTransaction() && posted.tx.pending() {
		return nil
	}
	match := NewObject()
	match.Set("entry_id", posted.ID)
	match.Set("reason", reason)
	match.Set("posted_amount", bigDecimalF(postedAmount))
	match.Set("confidence", confidence)
	match.Set("detected_at", a.r.today().String())
	pending.tx.Extra = pending.tx.Extra.Merge(NewObject().Set("potential_posted_match", match))
	return a.r.saveTx(ctx, tx, pending)
}

// kindForEntry is the kind import_transaction gives a transaction with an
// automatic kind: a matched, confirmed transfer's kind for the leg, else the
// automatic one.
func (a *importAdapter) kindForEntry(ctx context.Context, db conn, entry *entryRec, autoKind string) (string, error) {
	if !entry.persisted {
		return autoKind, nil
	}
	var inflowID, status, toAccountType string
	var toClassification *string
	err := db.QueryRow(ctx, `SELECT tr.inflow_transaction_id, tr.status, COALESCE(acc.accountable_type, ''), acc.classification
		FROM transfers tr
		LEFT JOIN entries ie ON ie.entryable_type = 'Transaction' AND ie.entryable_id = tr.inflow_transaction_id
		LEFT JOIN accounts acc ON acc.id = ie.account_id
		WHERE tr.inflow_transaction_id = $1 OR tr.outflow_transaction_id = $1 LIMIT 1`, entry.tx.ID).
		Scan(&inflowID, &status, &toAccountType, &toClassification)
	if isNoRows(err) {
		return autoKind, nil
	}
	if err != nil {
		return "", fmt.Errorf("matched transfer: %w", err)
	}
	if status == "pending" {
		return autoKind, nil
	}
	if inflowID == entry.tx.ID {
		return "funds_movement", nil
	}
	switch {
	case toAccountType == "Loan":
		return "loan_payment", nil
	case deref(toClassification) == "liability":
		return "cc_payment", nil
	}
	return "funds_movement", nil
}

// findOrCreateMerchant is find_or_create_merchant: the ProviderMerchant by
// provider id, else by name, else a new one.
func (r *run) findOrCreateMerchant(ctx context.Context, providerMerchantID, name string) (*string, error) {
	if blankString(providerMerchantID) || blankString(name) {
		return nil, nil
	}
	find := func() (*string, error) {
		var id string
		err := r.pool.QueryRow(ctx, `SELECT id FROM merchants WHERE type = 'ProviderMerchant' AND provider_merchant_id = $1 AND source = 'enable_banking' LIMIT 1`,
			providerMerchantID).Scan(&id)
		if err == nil {
			return &id, nil
		}
		if !isNoRows(err) {
			return nil, err
		}
		err = r.pool.QueryRow(ctx, `SELECT id FROM merchants WHERE type = 'ProviderMerchant' AND source = 'enable_banking' AND name = $1 LIMIT 1`, name).Scan(&id)
		if isNoRows(err) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &id, nil
	}
	id, err := find()
	if err != nil || id != nil {
		return id, err
	}
	var created string
	now := r.now()
	err = r.pool.QueryRow(ctx, `INSERT INTO merchants (type, source, name, provider_merchant_id, created_at, updated_at)
		VALUES ('ProviderMerchant', 'enable_banking', $1, $2, $3, $3) RETURNING id`, name, providerMerchantID, now).Scan(&created)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return find()
	}
	if err != nil {
		return nil, fmt.Errorf("create merchant: %w", err)
	}
	return &created, nil
}
