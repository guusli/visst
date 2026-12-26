package ebimport

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// valuationEntry is an entry of a Valuation, as
// Account::CurrentBalanceManager and Account::ReconciliationManager change it.
type valuationEntry struct {
	ID          string
	Date        Date
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Amount      decimal.Decimal
	Currency    *string
	Name        string
	ValuationID string
	Kind        string
}

// validationError is ActiveRecord::RecordInvalid.
type validationError struct{ messages []string }

func (e *validationError) Error() string {
	return "Validation failed: " + strings.Join(e.messages, ", ")
}

// valuationName is Valuation::Name#to_s.
func valuationName(kind, accountableType string) string {
	loan := accountableType == "Loan"
	switch kind {
	case "opening_anchor":
		if loan {
			return "Original principal"
		}
		return "Opening balance"
	case "current_anchor":
		if loan {
			return "Current loan balance"
		}
		return "Current balance"
	}
	if loan {
		return "Manual principal update"
	}
	return "Manual balance update"
}

const valuationEntryColumns = `e.id, e.date, e.created_at, e.updated_at, e.amount::text, e.currency, e.name, v.id, v.kind`

func scanValuationEntry(row pgx.Row) (*valuationEntry, error) {
	var v valuationEntry
	var date time.Time
	var amount string
	if err := row.Scan(&v.ID, &date, &v.CreatedAt, &v.UpdatedAt, &amount, &v.Currency, &v.Name, &v.ValuationID, &v.Kind); err != nil {
		return nil, err
	}
	v.Date = newDate(date)
	d, err := decimal.NewFromString(amount)
	if err != nil {
		return nil, err
	}
	v.Amount = d
	return &v, nil
}

// currentAnchorValuation is current_anchor_valuation: the newest
// current_anchor by date, created_at, id.
func currentAnchorValuation(ctx context.Context, db conn, accountID string) (*valuationEntry, error) {
	rows, err := db.Query(ctx, `SELECT `+valuationEntryColumns+` FROM entries e
		INNER JOIN valuations v ON e.entryable_type = 'Valuation' AND v.id = e.entryable_id
		WHERE e.account_id = $1 AND v.kind = 'current_anchor'`, accountID)
	if err != nil {
		return nil, fmt.Errorf("current anchor: %w", err)
	}
	defer rows.Close()
	var best *valuationEntry
	for rows.Next() {
		v, err := scanValuationEntry(rows)
		if err != nil {
			return nil, fmt.Errorf("current anchor: %w", err)
		}
		if best == nil || newerAnchor(v, best) {
			best = v
		}
	}
	return best, rows.Err()
}

func newerAnchor(a, b *valuationEntry) bool {
	if !a.Date.equal(b.Date) {
		return a.Date.after(b.Date)
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.After(b.CreatedAt)
	}
	return a.ID > b.ID
}

// valuationOnDate is account.entries.valuations.find_by(date:).
func valuationOnDate(ctx context.Context, db conn, accountID string, date Date) (*valuationEntry, error) {
	v, err := scanValuationEntry(db.QueryRow(ctx, `SELECT `+valuationEntryColumns+` FROM entries e
		INNER JOIN valuations v ON e.entryable_type = 'Valuation' AND v.id = e.entryable_id
		WHERE e.account_id = $1 AND e.date = $2 LIMIT 1`, accountID, date.String()))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("valuation on %s: %w", date, err)
	}
	return v, nil
}

// validateValuationDate is Entry's validations of a valuation's date:
// unique among the account's valuations (checked for a new entry and a
// changed date) and after Entry.min_supported_date.
func (r *run) validateValuationDate(ctx context.Context, db conn, accountID string, checkUnique bool, exceptID *string, date Date) error {
	var messages []string
	if checkUnique {
		var taken bool
		err := db.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM entries WHERE account_id = $1 AND entryable_type = 'Valuation'
			AND date = $2 AND ($3::uuid IS NULL OR id <> $3::uuid))`, accountID, date.String(), exceptID).Scan(&taken)
		if err != nil {
			return fmt.Errorf("check valuation date: %w", err)
		}
		if taken {
			messages = append(messages, "Date has already been taken")
		}
	}
	minDate := Date{r.today().AddDate(-30, 0, 0)}
	if !date.after(minDate) {
		messages = append(messages, "Date must be greater than "+minDate.String())
	}
	if len(messages) > 0 {
		return &validationError{messages: messages}
	}
	return nil
}

// createValuationEntry is account.entries.create! of a valuation.
func (r *run) createValuationEntry(ctx context.Context, db conn, acc *account, kind, name string, amount decimal.Decimal, date Date) error {
	if err := r.validateValuationDate(ctx, db, acc.ID, true, nil, date); err != nil {
		return err
	}
	now := r.now()
	var valuationID string
	err := db.QueryRow(ctx, `INSERT INTO valuations (kind, locked_attributes, created_at, updated_at) VALUES ($1, '{}', $2, $2) RETURNING id`, kind, now).Scan(&valuationID)
	if err != nil {
		return fmt.Errorf("insert valuation: %w", err)
	}
	_, err = db.Exec(ctx, `INSERT INTO entries (account_id, amount, currency, date, entryable_id, entryable_type, name, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, 'Valuation', $6, $7, $7)`,
		acc.ID, roundScale(amount, 4).String(), acc.Currency, date.String(), valuationID, name, now)
	if err != nil {
		return fmt.Errorf("insert valuation entry: %w", err)
	}
	return nil
}

// saveValuationEntry is entry.save! of a changed valuation entry.
func (r *run) saveValuationEntry(ctx context.Context, db conn, accountID string, before, after *valuationEntry) error {
	dateChanged := !after.Date.equal(before.Date)
	if !dateChanged && roundScale(after.Amount, 4).Equal(before.Amount) && equalPtr(after.Currency, before.Currency) && after.Name == before.Name {
		return nil
	}
	if err := r.validateValuationDate(ctx, db, accountID, dateChanged, &after.ID, after.Date); err != nil {
		return err
	}
	c := changes{}
	if dateChanged {
		c.set("date", after.Date.String())
	}
	if !roundScale(after.Amount, 4).Equal(before.Amount) {
		c.set("amount", roundScale(after.Amount, 4).String())
	}
	if !equalPtr(after.Currency, before.Currency) {
		c.set("currency", after.Currency)
	}
	if after.Name != before.Name {
		c.set("name", after.Name)
	}
	return c.update(ctx, db, "entries", after.ID, r.now())
}

// balanceResult is Account::CurrentBalanceManager::Result.
type balanceResult struct {
	Success bool
	Error   string
}

// setCurrentBalance is Account#set_current_balance(balance, date:,
// reuse_explained_anchor:) for a linked account, then sync_later when it
// succeeds. A failure is the result's error, as Rails rescues it.
func (r *run) setCurrentBalance(ctx context.Context, acc *account, balance decimal.Decimal, date Date, reuseExplainedAnchor bool) (balanceResult, error) {
	var linked bool
	if err := r.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM account_providers WHERE account_id = $1)`, acc.ID).Scan(&linked); err != nil {
		return balanceResult{}, fmt.Errorf("account providers: %w", err)
	}
	if !linked {
		return balanceResult{}, fmt.Errorf("set_current_balance: manual account %s not ported", acc.ID)
	}
	err := inTx(ctx, r.pool, func(tx pgx.Tx) error {
		return r.setLinkedBalance(ctx, tx, acc, balance, date, reuseExplainedAnchor)
	})
	if err != nil {
		return balanceResult{Success: false, Error: err.Error()}, nil
	}
	if err := r.syncLater(ctx, syncTarget{Type: "Account", ID: acc.ID, FamilyID: acc.FamilyID}, nil, nil, nil); err != nil {
		return balanceResult{}, err
	}
	return balanceResult{Success: true}, nil
}

// setLinkedBalance is set_current_balance_for_linked_account inside
// account.with_lock.
func (r *run) setLinkedBalance(ctx context.Context, tx pgx.Tx, acc *account, balance decimal.Decimal, date Date, reuse bool) error {
	if err := r.lockAccount(ctx, tx, acc); err != nil {
		return err
	}
	anchor, err := currentAnchorValuation(ctx, tx, acc.ID)
	if err != nil {
		return err
	}
	if anchor != nil && anchor.Date.after(date) {
		return r.reconcileBalance(ctx, tx, acc, balance, date)
	}
	if anchor != nil && anchor.Date.before(date) {
		explains := false
		if reuse {
			if explains, err = r.ledgerExplains(ctx, tx, acc, anchor, balance, date); err != nil {
				return err
			}
		}
		if !explains {
			if err := r.preserveAnchorAsReconciliation(ctx, tx, acc, anchor, date); err != nil {
				return err
			}
			anchor = nil
		}
	}
	if anchor != nil {
		updated := *anchor
		updated.Amount, updated.Date = balance, date
		if err := r.saveValuationEntry(ctx, tx, acc.ID, anchor, &updated); err != nil {
			return err
		}
	} else {
		name := valuationName("current_anchor", acc.accountableType())
		if err := r.createValuationEntry(ctx, tx, acc, "current_anchor", name, balance, date); err != nil {
			return err
		}
	}
	return r.updateAccount(ctx, tx, acc, map[string]decimal.Decimal{"balance": balance}, nil)
}

// lockAccount is account.with_lock / lock!: the row locked and read again.
func (r *run) lockAccount(ctx context.Context, tx pgx.Tx, acc *account) error {
	var balance, cash *string
	err := tx.QueryRow(ctx, `SELECT name, status, accountable_type, accountable_id, classification, currency, balance::text, cash_balance::text
		FROM accounts WHERE id = $1 FOR UPDATE`, acc.ID).
		Scan(&acc.Name, &acc.Status, &acc.AccountableType, &acc.AccountableID, &acc.Classification, &acc.Currency, &balance, &cash)
	if err != nil {
		return fmt.Errorf("lock account %s: %w", acc.ID, err)
	}
	if acc.Balance, err = decimalText(balance); err != nil {
		return err
	}
	acc.CashBalance, err = decimalText(cash)
	return err
}

// updateAccount is account.update! of decimal columns (scale 4) and the
// currency: only what changed is written, with updated_at.
func (r *run) updateAccount(ctx context.Context, db conn, acc *account, decimals map[string]decimal.Decimal, currency *string) error {
	c := changes{}
	if currency != nil && !equalPtr(acc.Currency, currency) {
		c.set("currency", *currency)
		acc.Currency = currency
	}
	for _, column := range []string{"balance", "cash_balance"} {
		value, ok := decimals[column]
		if !ok {
			continue
		}
		value = roundScale(value, 4)
		field := &acc.Balance
		if column == "cash_balance" {
			field = &acc.CashBalance
		}
		if *field == nil || !(*field).Equal(value) {
			c.set(column, value.String())
			*field = &value
		}
	}
	return c.update(ctx, db, "accounts", acc.ID, r.now())
}

// reconcileBalance is record_historical_balance:
// Account::ReconciliationManager#reconcile_balance with the valuation on
// that date.
func (r *run) reconcileBalance(ctx context.Context, tx pgx.Tx, acc *account, balance decimal.Decimal, date Date) error {
	existing, err := valuationOnDate(ctx, tx, acc.ID, date)
	if err != nil {
		return err
	}
	if existing == nil {
		name := valuationName("reconciliation", acc.accountableType())
		return r.createValuationEntry(ctx, tx, acc, "reconciliation", name, balance, date)
	}
	updated := *existing
	updated.Date, updated.Amount, updated.Currency = date, balance, acc.Currency
	if updated.Kind == "reconciliation" {
		updated.Name = valuationName("reconciliation", acc.accountableType())
	}
	return r.saveValuationEntry(ctx, tx, acc.ID, existing, &updated)
}

// preserveAnchorAsReconciliation is preserve_anchor_as_reconciliation_if_stale.
// The valuation's save touches its entry (has_one :entry, touch: true).
func (r *run) preserveAnchorAsReconciliation(ctx context.Context, tx pgx.Tx, acc *account, anchor *valuationEntry, date Date) error {
	if anchor.Date.equal(date) {
		return nil
	}
	now := r.now()
	if _, err := tx.Exec(ctx, `UPDATE valuations SET kind = 'reconciliation', updated_at = $2 WHERE id = $1`, anchor.ValuationID, now); err != nil {
		return fmt.Errorf("convert anchor: %w", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE entries SET updated_at = $2 WHERE id = $1`, anchor.ID, now); err != nil {
		return fmt.Errorf("touch anchor entry: %w", err)
	}
	updated := *anchor
	updated.Name = valuationName("reconciliation", acc.accountableType())
	return r.saveValuationEntry(ctx, tx, acc.ID, anchor, &updated)
}

// ledgerExplains is ledger_explains?: the imported flows since the anchor
// account for the whole move to the new reading.
func (r *run) ledgerExplains(ctx context.Context, tx pgx.Tx, acc *account, anchor *valuationEntry, balance decimal.Decimal, date Date) (bool, error) {
	if !*r.opts.ReuseExplainedAnchor {
		return false, nil
	}
	accountableType := acc.accountableType()
	if accountableType != "Depository" && accountableType != "CreditCard" {
		if accountableType == "Loan" {
			return false, nil
		}
		return false, fmt.Errorf("Unknown account type: %s", accountableType)
	}
	if !equalPtr(anchor.Currency, acc.Currency) {
		return false, nil
	}
	rows, err := tx.Query(ctx, `SELECT entries.currency, entries.amount::text FROM entries
		WHERE entries.account_id = $1
		AND (entries.entryable_type != 'Transaction' OR NOT EXISTS (SELECT 1 FROM transactions t WHERE t.id = entries.entryable_id AND `+pendingCheckSQL+`))
		AND NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = entries.id)
		AND entries.date BETWEEN $2 AND $3
		AND entries.entryable_type != 'Valuation'
		AND (entries.date > $2 OR COALESCE((SELECT pe.created_at FROM entries pe WHERE pe.id = entries.parent_entry_id), entries.created_at) > $4)`,
		acc.ID, anchor.Date.String(), date.String(), anchor.UpdatedAt)
	if err != nil {
		return false, fmt.Errorf("ledger flows: %w", err)
	}
	defer rows.Close()
	net := decimal.Zero
	for rows.Next() {
		var currency *string
		var amount string
		if err := rows.Scan(&currency, &amount); err != nil {
			return false, err
		}
		if !equalPtr(currency, acc.Currency) {
			return false, nil
		}
		d, err := decimal.NewFromString(amount)
		if err != nil {
			return false, err
		}
		net = net.Add(d)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	expected := anchor.Amount.Add(net)
	if deref(acc.Classification) == "asset" {
		expected = anchor.Amount.Sub(net)
	}
	tolerance := decimal.New(1, -currencyPrecision(deref(acc.Currency)))
	return expected.Sub(balance).Abs().LessThanOrEqual(tolerance), nil
}

// currencyPrecision is Money::Currency#default_precision from
// config/currencies.yml, where every currency not listed has 2.
func currencyPrecision(currency string) int32 {
	if precision, ok := currencyPrecisions[currency]; ok {
		return precision
	}
	return 2
}

var currencyPrecisions = map[string]int32{
	"BIF": 0, "BYR": 0, "CLP": 0, "DJF": 0, "GBX": 0, "GNF": 0, "HUF": 0, "ISK": 0, "JPY": 0,
	"KMF": 0, "KRW": 0, "PYG": 0, "RWF": 0, "UGX": 0, "VND": 0, "VUV": 0, "XAF": 0, "XAG": 0,
	"XAU": 0, "XBA": 0, "XBB": 0, "XBC": 0, "XBD": 0, "XDR": 0, "XOF": 0, "XPD": 0, "XPF": 0,
	"XPT": 0, "XTS": 0,
	"MGA": 1, "MRU": 1,
	"BHD": 3, "IQD": 3, "JOD": 3, "KWD": 3, "LYD": 3, "OMR": 3, "TND": 3,
	"CLF": 4,
	"BTC": 8, "DOGE": 8, "ETH": 8,
}

// pendingFalseValues are Transaction::PENDING_FLAG_FALSE_VALUES as SQL.
const pendingFalseValuesSQL = `'f', 'F', 'false', 'FALSE', 'off', 'OFF', '0', ''`

// pendingCheckSQL is Transaction::PENDING_CHECK_SQL (alias t).
const pendingCheckSQL = `(COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN (` + pendingFalseValuesSQL + `))`

// pendingSQL is Transaction.pending_sql("transactions").
const pendingSQL = `(COALESCE("transactions".extra -> 'enable_banking' ->> 'pending', '') NOT IN (` + pendingFalseValuesSQL + `))`
