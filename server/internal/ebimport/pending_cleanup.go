package ebimport

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// reconcilePendingDuplicates is Entry.reconcile_pending_duplicates(account:)
// with its defaults: a pending entry with exactly one booked twin (same
// amount and currency, dated up to 8 days later, the twin's only pending)
// is excluded; otherwise one booked entry within 25% and 3 days with the
// same first three name words is stored as a suggestion.
func (r *run) reconcilePendingDuplicates(ctx context.Context, acc *account) error {
	pendings, err := loadEntries(ctx, r.pool, `e.entryable_type = 'Transaction' AND t.id IS NOT NULL AND `+pendingSQLFor("t")+`
		AND e.excluded = FALSE AND e.account_id = $1 ORDER BY e.id`, acc.ID)
	if err != nil {
		return err
	}
	for _, pending := range pendings {
		if err := r.reconcilePending(ctx, acc, pending); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) reconcilePending(ctx context.Context, acc *account, pending *entryRec) error {
	if pending.Date == nil || pending.Amount == nil {
		return nil
	}
	exact, err := loadEntries(ctx, r.pool, `e.account_id = $1 AND e.entryable_type = 'Transaction' AND t.id IS NOT NULL AND e.id <> $2
		AND e.currency IS NOT DISTINCT FROM $3 AND e.amount = $4 AND e.source IS NOT DISTINCT FROM $5
		AND e.date BETWEEN $6 AND $7 AND NOT `+pendingSQLFor("t")+` LIMIT 2`,
		acc.ID, pending.ID, pending.Currency, pending.Amount.String(), pending.Source,
		pending.Date.String(), pending.Date.addDays(8).String())
	if err != nil {
		return err
	}
	if len(exact) == 1 {
		sole, err := r.solePendingFor(ctx, exact[0])
		if err != nil || !sole {
			return err
		}
		pending.setExcluded(true)
		return inTx(ctx, r.pool, func(tx pgx.Tx) error { return r.saveEntry(ctx, tx, pending) })
	}
	if len(exact) > 1 {
		return nil
	}
	abs := pending.Amount.Abs()
	max := abs.Mul(decimal.RequireFromString("1.25"))
	candidates, err := loadEntries(ctx, r.pool, `e.account_id = $1 AND e.entryable_type = 'Transaction' AND t.id IS NOT NULL AND e.id <> $2
		AND e.currency IS NOT DISTINCT FROM $3 AND e.source IS NOT DISTINCT FROM $4 AND e.date BETWEEN $5 AND $6
		AND ABS(e.amount) BETWEEN $7 AND $8 AND NOT `+pendingSQLFor("t"),
		acc.ID, pending.ID, pending.Currency, pending.Source, pending.Date.String(), pending.Date.addDays(3).String(), abs.String(), max.String())
	if err != nil {
		return err
	}
	words := nameWords(deref(pending.Name))
	if words == "" {
		return nil
	}
	var matches []*entryRec
	for _, c := range candidates {
		if nameWords(deref(c.Name)) == words {
			matches = append(matches, c)
		}
	}
	if len(matches) != 1 || !pending.isTransaction() {
		return nil
	}
	if present(pending.tx.Extra.Get("potential_posted_match")) {
		return nil
	}
	match := NewObject()
	match.Set("entry_id", matches[0].ID)
	match.Set("reason", "fuzzy_amount_match")
	match.Set("posted_amount", bigDecimalF(*matches[0].Amount))
	match.Set("confidence", "medium")
	match.Set("dismissed", false)
	match.Set("detected_at", r.today().String())
	pending.tx.Extra = pending.tx.Extra.Merge(NewObject().Set("potential_posted_match", match))
	return inTx(ctx, r.pool, func(tx pgx.Tx) error { return r.saveTx(ctx, tx, pending) })
}

// solePendingFor is Entry.sole_pending_for?(posted_entry, date_window: 8).
func (r *run) solePendingFor(ctx context.Context, posted *entryRec) (bool, error) {
	var count int
	err := r.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM entries e
		INNER JOIN transactions t ON t.id = e.entryable_id AND e.entryable_type = 'Transaction'
		WHERE e.account_id = $1 AND `+pendingSQLFor("t")+` AND e.excluded = FALSE AND e.currency IS NOT DISTINCT FROM $2
		AND e.amount = $3 AND e.source IS NOT DISTINCT FROM $4 AND e.date BETWEEN $5 AND $6 LIMIT 2) s`,
		posted.AccountID, posted.Currency, posted.Amount.String(), posted.Source,
		posted.Date.addDays(-8).String(), posted.Date.String()).Scan(&count)
	if err != nil {
		return false, fmt.Errorf("sole pending: %w", err)
	}
	return count == 1, nil
}
