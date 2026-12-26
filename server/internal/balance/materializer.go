// Package balance computes and stores an account's daily balances as
// Account::Syncer#perform_sync does in Rails (Balance::Materializer with the
// forward or reverse calculator), and updates the account's cached balance.
package balance

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

// persistBatchSize is Balance::Materializer::PERSIST_BATCH_SIZE.
const persistBatchSize = 2000

type Strategy string

const (
	Forward Strategy = "forward"
	Reverse Strategy = "reverse"
)

type Options struct {
	// WindowStartDate is the sync's window_start_date: nil for a full sync.
	WindowStartDate *Date
	// Today is Date.current where the sync runs: Sync#perform runs in the
	// family's resolved time zone.
	Today Date
	// Now is Time.now for timestamps; time.Now when nil.
	Now func() time.Time
	// FetchRate is the provider step of ExchangeRate.find_or_fetch_rate,
	// asked when no usable rate is stored for the day or the five days
	// before it. Nil leaves such an entry without a rate, as when the
	// provider does not answer.
	FetchRate RateFetcher
}

// RateFetcher asks the exchange rate provider for the rate from one
// currency into another on a day, stores it, and returns the rate Money
// multiplies by; nil when the provider has none.
type RateFetcher func(ctx context.Context, from, to string, date Date) (*decimal.Decimal, error)

type Result struct {
	Strategy    Strategy
	Incremental bool
	Persisted   int
	Purged      int64
	// Unconvertible counts entries left out for want of an exchange rate.
	Unconvertible int
}

// Beginner starts a transaction: a *pgxpool.Pool or a *pgx.Conn.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// SyncAccount is the balance step of Account::Syncer#perform_sync, without
// import_market_data (which asks the exchange rate provider): the strategy
// from Account#linked?, then Balance::Materializer#materialize_balances in
// one transaction.
func SyncAccount(ctx context.Context, db Beginner, accountID string, opts Options) (Result, error) {
	tx, err := db.Begin(ctx)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback(ctx)
	result, err := Materialize(ctx, store.New(tx), accountID, opts)
	if err != nil {
		return result, err
	}
	return result, tx.Commit(ctx)
}

// Materialize runs Account::Syncer#materialize_balances on q, which must be
// in a transaction (Rails' Balance.transaction).
func Materialize(ctx context.Context, q *store.Queries, accountID string, opts Options) (Result, error) {
	linked, err := q.AccountIsLinked(ctx, accountID)
	if err != nil {
		return Result{}, fmt.Errorf("account providers of %s: %w", accountID, err)
	}
	strategy := Forward
	if linked {
		strategy = Reverse
	}
	a, err := lockAccount(ctx, q, accountID, opts.Today)
	if err != nil {
		return Result{}, err
	}
	a.now = railsNow(opts.Now)
	a.fetchRate = opts.FetchRate
	m := materializer{account: a, strategy: strategy, windowStart: opts.WindowStartDate}
	return m.run(ctx)
}

func railsNow(now func() time.Time) func() time.Time {
	if now == nil {
		now = time.Now
	}
	return func() time.Time { return now().UTC().Truncate(time.Microsecond) }
}

type materializer struct {
	account     *account
	strategy    Strategy
	windowStart *Date

	forward  *forwardCalculator
	balances []balanceData
}

func (m *materializer) run(ctx context.Context) (Result, error) {
	result := Result{Strategy: m.strategy}
	cache, err := m.calculate(ctx)
	if err != nil {
		return result, err
	}
	result.Unconvertible = cache.unconvertible
	result.Incremental = m.incremental()
	if err := m.persist(ctx); err != nil {
		return result, err
	}
	result.Persisted = len(m.balances)
	if result.Purged, err = m.purgeStale(ctx); err != nil {
		return result, err
	}
	if m.strategy == Forward {
		if err := m.updateAccountInfo(ctx); err != nil {
			return result, err
		}
	}
	return result, nil
}

func (m *materializer) calculate(ctx context.Context) (*syncCache, error) {
	base := baseCalculator{account: m.account}
	if m.strategy == Reverse {
		reverse := &reverseCalculator{baseCalculator: base}
		balances, err := reverse.calculate(ctx)
		m.balances = balances
		return reverse.cache, err
	}
	m.forward = &forwardCalculator{baseCalculator: base, windowStart: m.windowStart}
	balances, err := m.forward.calculate(ctx)
	m.balances = balances
	return m.forward.cache, err
}

func (m *materializer) incremental() bool {
	return m.strategy == Forward && m.forward.incremental
}

// persist is #persist_balances: upserts in batches, every row stamped with
// the same updated_at.
func (m *materializer) persist(ctx context.Context) error {
	updatedAt := pgTimestamp(m.account.now())
	for start := 0; start < len(m.balances); start += persistBatchSize {
		batch := m.balances[start:min(start+persistBatchSize, len(m.balances))]
		if err := m.account.q.UpsertBalances(ctx, m.upsertParams(batch, updatedAt)); err != nil {
			return fmt.Errorf("upsert balances of %s: %w", m.account.id, err)
		}
	}
	return nil
}

func (m *materializer) upsertParams(batch []balanceData, updatedAt pgtype.Timestamp) store.UpsertBalancesParams {
	p := store.UpsertBalancesParams{
		Currency: m.account.currency, FlowsFactor: m.account.flowsFactor(), UpdatedAt: updatedAt, AccountID: m.account.id,
	}
	for _, b := range batch {
		p.Dates = append(p.Dates, pgDate(b.date))
		p.Balances = append(p.Balances, columnValue(b.balance))
		p.CashBalances = append(p.CashBalances, columnValue(b.cashBalance))
		p.StartCashBalances = append(p.StartCashBalances, columnValue(b.startCashBalance))
		p.StartNonCashBalances = append(p.StartNonCashBalances, columnValue(b.startNonCashBalance))
		p.CashInflows = append(p.CashInflows, columnValue(b.cashInflows))
		p.CashOutflows = append(p.CashOutflows, columnValue(b.cashOutflows))
		p.NonCashInflows = append(p.NonCashInflows, columnValue(b.nonCashInflows))
		p.NonCashOutflows = append(p.NonCashOutflows, columnValue(b.nonCashOutflows))
		p.CashAdjustments = append(p.CashAdjustments, columnValue(b.cashAdjustments))
		p.NonCashAdjustments = append(p.NonCashAdjustments, columnValue(b.nonCashAdjustments))
	}
	return p
}

// purgeStale is #purge_stale_balances: rows of any currency outside the
// range just calculated go. With nothing calculated only an incremental
// forward sync purges, keeping what precedes its window.
func (m *materializer) purgeStale(ctx context.Context) (int64, error) {
	var calcStart Date
	if m.incremental() {
		var err error
		if calcStart, err = m.account.calculationStartDate(ctx); err != nil {
			return 0, err
		}
	}
	if len(m.balances) == 0 {
		if !m.incremental() || calcStart > *m.windowStart-1 {
			return 0, nil
		}
		return m.deleteOutside(ctx, calcStart, *m.windowStart-1)
	}
	oldest, newest := m.balances[0].date, m.balances[0].date
	for _, b := range m.balances[1:] {
		oldest, newest = min(oldest, b.date), max(newest, b.date)
	}
	if m.incremental() {
		oldest = calcStart
	}
	return m.deleteOutside(ctx, oldest, newest)
}

func (m *materializer) deleteOutside(ctx context.Context, oldest, newest Date) (int64, error) {
	deleted, err := m.account.q.DeleteBalancesOutside(ctx, store.DeleteBalancesOutsideParams{
		AccountID: m.account.id, Oldest: pgDate(oldest), Newest: pgDate(newest),
	})
	if err != nil {
		return 0, fmt.Errorf("purge balances of %s: %w", m.account.id, err)
	}
	return deleted, nil
}

// updateAccountInfo is #update_account_info: the newest balance through
// today becomes the account's balance and cash balance, through
// account.update! (default owner, validations, and a write only of what
// changed).
func (m *materializer) updateAccountInfo(ctx context.Context) error {
	a := m.account
	balance, cash := decimal.Zero, decimal.Zero
	latest, err := a.q.LatestBalanceThrough(ctx, store.LatestBalanceThroughParams{
		AccountID: a.id, Currency: a.currency, Through: pgDate(a.today),
	})
	switch {
	case err == nil:
		if balance, _, err = fromNumeric(latest.EndBalance); err != nil {
			return err
		}
		if cash, _, err = fromNumeric(latest.EndCashBalance); err != nil {
			return err
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("latest balance of %s: %w", a.id, err)
	}
	return m.updateAccount(ctx, balance.Round(4), cash.Round(4))
}

func (m *materializer) updateAccount(ctx context.Context, balance, cash decimal.Decimal) error {
	a := m.account
	params := store.UpdateAccountCachedBalancesParams{
		ID:             a.id,
		SetBalance:     a.cachedBalance == nil || !a.cachedBalance.Equal(balance),
		Balance:        toNumeric(balance),
		SetCashBalance: a.cachedCashBalance == nil || !a.cachedCashBalance.Equal(cash),
		CashBalance:    toNumeric(cash),
	}
	ownerID, err := m.assignDefaultOwner(ctx)
	if err != nil {
		return err
	}
	if ownerID != nil {
		params.SetOwner, params.OwnerID = true, ownerID
	}
	if err := m.validateAccount(ctx); err != nil {
		return err
	}
	if !params.SetBalance && !params.SetCashBalance && !params.SetOwner {
		return nil
	}
	params.UpdatedAt = pgTimestamp(a.now())
	if err := a.q.UpdateAccountCachedBalances(ctx, params); err != nil {
		return fmt.Errorf("update account %s: %w", a.id, err)
	}
	return nil
}

// assignDefaultOwner is Account#assign_default_owner without Current.user:
// the owner a blank owner_id gets, if the family has users.
func (m *materializer) assignDefaultOwner(ctx context.Context) (*string, error) {
	a := m.account
	if a.ownerID != nil {
		return nil, nil
	}
	owner, err := a.q.DefaultAccountOwner(ctx, a.familyID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("default owner of %s: %w", a.id, err)
	}
	a.ownerID = &owner
	return &owner, nil
}

// validateAccount runs Account's validations as save! does; Rails raises
// (and the sync fails) when one fails.
func (m *materializer) validateAccount(ctx context.Context) error {
	a := m.account
	if a.name == nil || rubyBlank(*a.name) {
		return &RubyError{Context: "account " + a.id, Message: "Validation failed: Name can't be blank"}
	}
	if rubyBlank(a.currency) {
		return &RubyError{Context: "account " + a.id, Message: "Validation failed: Currency can't be blank"}
	}
	if a.ownerID == nil {
		return nil
	}
	ownerFamily, err := a.q.LockAccountOwner(ctx, *a.ownerID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("owner of %s: %w", a.id, err)
	}
	if err != nil || ownerFamily != a.familyID {
		return &RubyError{Context: "account " + a.id, Message: "Validation failed: Owner must belong to the same family as the account"}
	}
	return nil
}
