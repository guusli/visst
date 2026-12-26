package ebimport

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"
)

// processAccounts is EnableBankingItem#process_accounts: every provider
// account linked to a visible account goes through
// EnableBankingAccount::Processor; one that fails is logged and the next
// goes on.
func (r *run) processAccounts(ctx context.Context) error {
	accounts, err := r.itemAccounts(ctx, r.pool, `AND a.id IS NOT NULL AND a.status IN ('draft', 'active')`)
	if err != nil {
		return err
	}
	for _, b := range accounts {
		if err := r.processBankAccount(ctx, b); err != nil {
			r.log.Error("EnableBankingItem failed to process account", "item", r.item.ID, "enable_banking_account", b.ID, "error", err)
		}
	}
	return nil
}

// processBankAccount is EnableBankingAccount::Processor#process.
func (r *run) processBankAccount(ctx context.Context, b *bankAccount) error {
	if b.Account == nil {
		return nil
	}
	date := r.today()
	transactionsFailed := false
	err := func() error {
		anchor, err := r.processAccountBalance(ctx, b)
		if err != nil {
			return err
		}
		transactionsOK, err := r.processTransactions(ctx, b)
		if err != nil {
			r.log.Error("EnableBankingAccount::Transactions::Processor failed", "enable_banking_account", b.ID, "error", err)
			transactionsFailed = true
			transactionsOK = false
		}
		if anchor == nil {
			return nil
		}
		if err := r.movePendingAdjustedAnchorForward(ctx, b, date); err != nil {
			return err
		}
		result, err := r.setCurrentBalance(ctx, b.Account, *anchor, date, transactionsOK)
		if err != nil {
			return err
		}
		if !result.Success {
			return fmt.Errorf("Failed to set current balance: %s", result.Error)
		}
		c := changes{}
		if b.BalanceVerified != b.BalanceEvidenceVerified {
			c.set("balance_verified", b.BalanceEvidenceVerified)
		}
		pending := roundScalePtr(b.PendingTotal, 4)
		if !equalDecimals(b.AnchorPendingTotal, pending) {
			c.set("anchor_pending_total", decimalArg(pending))
		}
		if err := c.update(ctx, r.pool, "enable_banking_accounts", b.ID, r.now()); err != nil {
			return err
		}
		b.BalanceVerified, b.AnchorPendingTotal = b.BalanceEvidenceVerified, pending
		return nil
	}()
	if err != nil {
		if _, updateErr := r.pool.Exec(ctx, `UPDATE enable_banking_accounts SET balance_verified = FALSE WHERE id = $1`, b.ID); updateErr != nil {
			return fmt.Errorf("%w (and clearing balance_verified: %v)", err, updateErr)
		}
		return err
	}
	if !transactionsFailed {
		r.cleanUpPendingTransactions(ctx, b)
	}
	return nil
}

// movePendingAdjustedAnchorForward is move_pending_adjusted_anchor_forward.
func (r *run) movePendingAdjustedAnchorForward(ctx context.Context, b *bankAccount, date Date) error {
	if b.AnchorPendingTotal != nil && b.AnchorPendingTotal.IsZero() {
		return nil
	}
	anchor, err := currentAnchorValuation(ctx, r.pool, b.Account.ID)
	if err != nil || anchor == nil || !anchor.Date.before(date) {
		return err
	}
	updated := *anchor
	updated.Date = date
	return r.saveValuationEntry(ctx, r.pool, b.Account.ID, anchor, &updated)
}

// processAccountBalance is process_account!: the account's currency and
// cash balance (and a credit card's available credit) from the provider
// account; the balance to anchor, or nil.
func (r *run) processAccountBalance(ctx context.Context, b *bankAccount) (*decimal.Decimal, error) {
	acc := b.Account
	if b.CurrentBalance == nil {
		return nil, nil
	}
	balance := *b.CurrentBalance
	var availableCredit *decimal.Decimal
	skipBalanceUpdate := false
	accountableType := acc.accountableType()
	var card *creditCard
	if accountableType == "CreditCard" {
		var err error
		if card, err = r.loadCreditCard(ctx, acc); err != nil {
			return nil, err
		}
	}
	if accountableType == "Loan" || accountableType == "CreditCard" {
		balance = balance.Abs()
		if accountableType == "CreditCard" {
			var debt *decimal.Decimal
			debt, availableCredit, skipBalanceUpdate = r.interpretCreditCardBalance(ctx, b, card, balance)
			if debt != nil {
				balance = *debt
			}
		}
	}
	currency := parseCurrency(deref(b.Currency))
	if currency == nil {
		currency = acc.Currency
	}
	if currency == nil {
		currency = ptr("EUR")
	}
	err := inTx(ctx, r.pool, func(tx pgx.Tx) error {
		if card != nil {
			if err := r.updateAvailableCredit(ctx, tx, acc, card, availableCredit); err != nil {
				return err
			}
		}
		decimals := map[string]decimal.Decimal{}
		if !skipBalanceUpdate {
			decimals["cash_balance"] = balance
		}
		return r.updateAccount(ctx, tx, acc, decimals, currency)
	})
	if err != nil || skipBalanceUpdate {
		return nil, err
	}
	return &balance, nil
}

// creditCard is the CreditCard accountable.
type creditCard struct {
	ID              string
	AvailableCredit *decimal.Decimal
}

func (r *run) loadCreditCard(ctx context.Context, acc *account) (*creditCard, error) {
	if acc.AccountableID == nil {
		return nil, nil
	}
	var card creditCard
	var available *string
	err := r.pool.QueryRow(ctx, `SELECT id, available_credit::text FROM credit_cards WHERE id = $1`, *acc.AccountableID).Scan(&card.ID, &available)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load credit card: %w", err)
	}
	if card.AvailableCredit, err = decimalText(available); err != nil {
		return nil, err
	}
	return &card, nil
}

// updateAvailableCredit is accountable.update!(available_credit:): a change
// is written and touches the account (has_one :account, touch: true).
func (r *run) updateAvailableCredit(ctx context.Context, db conn, acc *account, card *creditCard, value *decimal.Decimal) error {
	rounded := roundScalePtr(value, 2)
	if equalDecimals(card.AvailableCredit, rounded) {
		return nil
	}
	c := changes{}
	c.set("available_credit", decimalArg(rounded))
	now := r.now()
	if err := c.update(ctx, db, "credit_cards", card.ID, now); err != nil {
		return err
	}
	card.AvailableCredit = rounded
	if _, err := db.Exec(ctx, `UPDATE accounts SET updated_at = $2 WHERE id = $1`, acc.ID, now); err != nil {
		return fmt.Errorf("touch account: %w", err)
	}
	return nil
}

// interpretCreditCardBalance is interpret_credit_card_balance: the debt
// (nil when unknown), the available credit to store, and whether to leave
// the balance alone.
func (r *run) interpretCreditCardBalance(ctx context.Context, b *bankAccount, card *creditCard, reported decimal.Decimal) (*decimal.Decimal, *decimal.Decimal, bool) {
	var cardCredit *decimal.Decimal
	if card != nil {
		cardCredit = card.AvailableCredit
	}
	if b.TreatBalanceAsAvailableCredit {
		limit := positiveCreditLimit(b.CreditLimit)
		if limit == nil {
			limit = positiveCreditLimit(cardCredit)
		}
		if card == nil {
			r.captureProcessorDebugLog(ctx, b, "CreditCard accountable missing for account")
		}
		if limit != nil {
			debt := decimal.Max(limit.Sub(reported), decimal.Zero)
			return &debt, limit, false
		}
		r.captureProcessorDebugLog(ctx, b, "Cannot compute debt from available credit because no credit limit is set (API or manual)")
		return nil, nil, true
	}
	if limit := positiveCreditLimit(b.CreditLimit); limit != nil {
		available := decimal.Max(limit.Sub(reported), decimal.Zero)
		return &reported, &available, false
	}
	return &reported, cardCredit, false
}

func positiveCreditLimit(value *decimal.Decimal) *decimal.Decimal {
	if value != nil && value.IsPositive() {
		return value
	}
	return nil
}

// captureProcessorDebugLog is the processor's capture_debug_log.
func (r *run) captureProcessorDebugLog(ctx context.Context, b *bankAccount, message string) {
	metadata := NewObject()
	metadata.Set("enable_banking_account_id", b.ID)
	metadata.Set("enable_banking_item_id", b.ItemID)
	r.captureDebugLog(ctx, r.pool, debugLog{
		Category:          "sync",
		Level:             "warn",
		Message:           message,
		Source:            "EnableBankingAccount::Processor",
		AccountID:         &b.Account.ID,
		AccountProviderID: b.AccountProviderID,
		Metadata:          metadata,
	})
}

// cleanUpPendingTransactions is clean_up_pending_transactions:
// Entry.reconcile_pending_duplicates and auto_exclude_stale_pending(mark:
// true); a failure is logged, not raised.
func (r *run) cleanUpPendingTransactions(ctx context.Context, b *bankAccount) {
	err := r.reconcilePendingDuplicates(ctx, b.Account)
	if err == nil {
		err = r.autoExcludeStalePending(ctx, b.Account)
	}
	if err != nil {
		r.log.Warn("EnableBankingAccount::Processor - pending cleanup failed", "account", b.Account.ID, "error", err)
		r.captureProcessorDebugLog(ctx, b, fmt.Sprintf("Pending transaction cleanup failed: %s", err))
	}
}

// autoExcludeStalePending is Entry.auto_exclude_stale_pending(account:,
// mark: true): pending entries over 8 days old are excluded and marked.
func (r *run) autoExcludeStalePending(ctx context.Context, acc *account) error {
	cutoff := newDate(r.opts.Now().In(r.loc).AddDate(0, 0, -8))
	stale := `SELECT entries.id, entries.entryable_id FROM entries
		INNER JOIN transactions ON transactions.id = entries.entryable_id AND entries.entryable_type = 'Transaction'
		WHERE entries.account_id = $1 AND ` + pendingSQL + ` AND entries.date < $2 AND entries.excluded = FALSE`
	var count int
	if err := r.pool.QueryRow(ctx, `SELECT count(*) FROM (`+stale+`) s`, acc.ID, cutoff.String()).Scan(&count); err != nil {
		return fmt.Errorf("count stale pending: %w", err)
	}
	if count == 0 {
		return nil
	}
	return inTx(ctx, r.pool, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT transactions.id FROM transactions WHERE transactions.id IN (SELECT entryable_id FROM (`+stale+`) s)
			ORDER BY transactions.id FOR UPDATE`, acc.ID, cutoff.String())
		if err != nil {
			return fmt.Errorf("lock stale pending transactions: %w", err)
		}
		transactionIDs, err := collectStrings(rows)
		if err != nil {
			return err
		}
		rows, err = tx.Query(ctx, `SELECT entries.id FROM entries
			INNER JOIN transactions ON transactions.id = entries.entryable_id AND entries.entryable_type = 'Transaction'
			WHERE entries.account_id = $1 AND `+pendingSQL+` AND entries.date < $2 AND entries.excluded = FALSE
			AND entries.entryable_id = ANY($3) ORDER BY entries.id FOR UPDATE OF entries`, acc.ID, cutoff.String(), transactionIDs)
		if err != nil {
			return fmt.Errorf("lock stale pending entries: %w", err)
		}
		ids, err := collectStrings(rows)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE transactions SET extra = COALESCE(extra, '{}'::jsonb) || jsonb_build_object('auto_excluded_stale_pending'::text, true)
			WHERE transactions.id IN (SELECT entryable_id FROM entries WHERE entries.id = ANY($1))`, ids)
		if err != nil {
			return fmt.Errorf("mark stale pending: %w", err)
		}
		_, err = tx.Exec(ctx, `UPDATE entries SET excluded = TRUE, updated_at = $2 WHERE entries.id = ANY($1)`, ids, r.now())
		if err != nil {
			return fmt.Errorf("exclude stale pending: %w", err)
		}
		return nil
	})
}
