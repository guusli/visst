package balance

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

// balanceData is Balance::BalanceData: one day's row, unrounded.
type balanceData struct {
	date                Date
	balance             decimal.Decimal
	cashBalance         decimal.Decimal
	startCashBalance    decimal.Decimal
	startNonCashBalance decimal.Decimal
	cashInflows         decimal.Decimal
	cashOutflows        decimal.Decimal
	nonCashInflows      decimal.Decimal
	nonCashOutflows     decimal.Decimal
	cashAdjustments     decimal.Decimal
	nonCashAdjustments  decimal.Decimal
}

type flows struct {
	cashInflows, cashOutflows, nonCashInflows, nonCashOutflows decimal.Decimal
}

// baseCalculator is Balance::BaseCalculator.
type baseCalculator struct {
	account *account
	cache   *syncCache
}

// flowsFor is #flows_for_date: negative amounts are inflows.
func (c *baseCalculator) flowsFor(ctx context.Context, date Date) (flows, error) {
	amounts, err := c.cache.transactionAmounts(ctx, date)
	if err != nil {
		return flows{}, err
	}
	inflows, outflows := decimal.Zero, decimal.Zero
	for _, amount := range amounts {
		if amount.IsNegative() {
			inflows = inflows.Add(amount)
		} else {
			outflows = outflows.Add(amount)
		}
	}
	inflows = inflows.Abs()
	if c.account.nonCash {
		return flows{decimal.Zero, decimal.Zero, inflows, outflows}, nil
	}
	return flows{inflows, outflows, decimal.Zero, decimal.Zero}, nil
}

func (c *baseCalculator) factor() decimal.Decimal {
	return decimal.NewFromInt32(c.account.flowsFactor())
}

func (c *baseCalculator) cashFlowsTotal(f flows) decimal.Decimal {
	return f.cashInflows.Sub(f.cashOutflows).Mul(c.factor())
}

func (c *baseCalculator) nonCashFlowsTotal(f flows) decimal.Decimal {
	return f.nonCashInflows.Sub(f.nonCashOutflows).Mul(c.factor())
}

// cashAdjustments is #cash_adjustments_for_date.
func (c *baseCalculator) cashAdjustments(start, end, netFlows decimal.Decimal) decimal.Decimal {
	if c.account.nonCash {
		return decimal.Zero
	}
	return end.Sub(start).Sub(netFlows)
}

// nonCashAdjustments is #non_cash_adjustments_for_date.
func (c *baseCalculator) nonCashAdjustments(start, end, netFlows decimal.Decimal) decimal.Decimal {
	if !c.account.nonCash {
		return decimal.Zero
	}
	return end.Sub(start).Sub(netFlows)
}

// deriveCash is #derive_cash_balance with the direction's signed flows.
func (c *baseCalculator) deriveCash(cash, signedFlows decimal.Decimal) decimal.Decimal {
	if c.account.nonCash {
		return decimal.Zero
	}
	return cash.Add(signedFlows)
}

// deriveNonCash is #derive_non_cash_balance.
func (c *baseCalculator) deriveNonCash(nonCash, signedFlows decimal.Decimal) decimal.Decimal {
	if !c.account.nonCash {
		return nonCash
	}
	return nonCash.Add(signedFlows)
}

func (c *baseCalculator) entryFlows(ctx context.Context, date Date) (decimal.Decimal, error) {
	amounts, err := c.cache.transactionAmounts(ctx, date)
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.Sum(decimal.Zero, amounts...), nil
}

// forwardCalculator is Balance::ForwardCalculator.
type forwardCalculator struct {
	baseCalculator
	windowStart *Date
	incremental bool
}

func (c *forwardCalculator) calculate(ctx context.Context) ([]balanceData, error) {
	startCash, startNonCash, err := c.resolveStartingBalances(ctx)
	if err != nil {
		return nil, err
	}
	var cacheStart *Date
	if c.incremental {
		cacheStart = c.windowStart
	}
	c.cache = newSyncCache(c.account, cacheStart)
	from, err := c.calcStartDate(ctx)
	if err != nil {
		return nil, err
	}
	through, err := c.calcEndDate(ctx)
	if err != nil {
		return nil, err
	}
	var result []balanceData
	for date := from; date <= through; date++ {
		day, err := c.day(ctx, date, startCash, startNonCash)
		if err != nil {
			return nil, err
		}
		result = append(result, day)
		startCash, startNonCash = day.cashBalance, day.balance.Sub(day.cashBalance)
	}
	return result, nil
}

func (c *forwardCalculator) day(ctx context.Context, date Date, startCash, startNonCash decimal.Decimal) (balanceData, error) {
	valuation, err := c.cache.valuation(ctx, date)
	if err != nil {
		return balanceData{}, err
	}
	var endCash, endNonCash decimal.Decimal
	if valuation != nil {
		endCash = c.account.cashFromTotal(valuation.amount)
		endNonCash = valuation.amount.Sub(endCash)
	} else {
		signed, err := c.signedEntryFlows(ctx, date)
		if err != nil {
			return balanceData{}, err
		}
		endCash = c.deriveCash(startCash, signed)
		endNonCash = c.deriveNonCash(startNonCash, signed)
	}
	f, err := c.flowsFor(ctx, date)
	if err != nil {
		return balanceData{}, err
	}
	return balanceData{
		date:                date,
		balance:             endCash.Add(endNonCash),
		cashBalance:         endCash,
		startCashBalance:    startCash,
		startNonCashBalance: startNonCash,
		cashInflows:         f.cashInflows,
		cashOutflows:        f.cashOutflows,
		nonCashInflows:      f.nonCashInflows,
		nonCashOutflows:     f.nonCashOutflows,
		cashAdjustments:     c.cashAdjustments(startCash, endCash, c.cashFlowsTotal(f)),
		nonCashAdjustments:  c.nonCashAdjustments(startNonCash, endNonCash, c.nonCashFlowsTotal(f)),
	}, nil
}

// signedEntryFlows: on an asset a negative amount raises the balance.
func (c *forwardCalculator) signedEntryFlows(ctx context.Context, date Date) (decimal.Decimal, error) {
	sum, err := c.entryFlows(ctx, date)
	if c.account.asset {
		return sum.Neg(), err
	}
	return sum, err
}

// resolveStartingBalances is #resolve_starting_balances: in incremental mode
// the persisted end of the day before the window, unless the account
// depends on exchange rates or that day has no balance.
func (c *forwardCalculator) resolveStartingBalances(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	if c.windowStart != nil {
		multiCurrency, err := c.multiCurrency(ctx)
		if err != nil {
			return decimal.Zero, decimal.Zero, err
		}
		if !multiCurrency {
			prior, err := c.account.q.BalanceOnDate(ctx, store.BalanceOnDateParams{
				AccountID: c.account.id, Currency: c.account.currency, Date: pgDate(*c.windowStart - 1),
			})
			if err == nil {
				c.incremental = true
				return priorEnds(prior)
			}
			if !errors.Is(err, pgx.ErrNoRows) {
				return decimal.Zero, decimal.Zero, fmt.Errorf("prior balance of %s: %w", c.account.id, err)
			}
		}
	}
	return c.openingStartingBalances(ctx)
}

func priorEnds(prior store.BalanceOnDateRow) (decimal.Decimal, decimal.Decimal, error) {
	cash, _, err := fromNumeric(prior.EndCashBalance)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	nonCash, _, err := fromNumeric(prior.EndNonCashBalance)
	return cash, nonCash, err
}

// multiCurrency is #multi_currency_account?.
func (c *forwardCalculator) multiCurrency(ctx context.Context) (bool, error) {
	other, err := c.account.q.HasNonPendingEntryInOtherCurrency(ctx, store.HasNonPendingEntryInOtherCurrencyParams{
		AccountID: c.account.id, Currency: c.account.currency,
	})
	if err != nil {
		return false, fmt.Errorf("entry currencies of %s: %w", c.account.id, err)
	}
	return other || c.account.familyCurrency == nil || *c.account.familyCurrency != c.account.currency, nil
}

// openingStartingBalances is #opening_starting_balances.
func (c *forwardCalculator) openingStartingBalances(ctx context.Context) (decimal.Decimal, decimal.Decimal, error) {
	start, err := c.account.calculationStartDate(ctx)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	openingDate, err := c.account.openingAnchorDate(ctx)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	if start < openingDate {
		return decimal.Zero, decimal.Zero, nil
	}
	opening, err := c.account.openingAnchorBalance(ctx)
	if err != nil {
		return decimal.Zero, decimal.Zero, err
	}
	cash := c.account.cashFromTotal(opening)
	return cash, opening.Sub(cash), nil
}

func (c *forwardCalculator) calcStartDate(ctx context.Context) (Date, error) {
	if c.incremental {
		return *c.windowStart, nil
	}
	return c.account.calculationStartDate(ctx)
}

// calcEndDate is #calc_end_date: the newest entry through today, else today.
func (c *forwardCalculator) calcEndDate(ctx context.Context) (Date, error) {
	newest, err := c.account.q.NewestNonPendingEntryDateThrough(ctx, store.NewestNonPendingEntryDateThroughParams{
		AccountID: c.account.id, Through: pgDate(c.account.today),
	})
	if err != nil {
		return 0, fmt.Errorf("newest entry of %s: %w", c.account.id, err)
	}
	d, ok, err := fromPgDate(newest)
	if err != nil || !ok {
		return c.account.today, err
	}
	return d, nil
}

// reverseCalculator is Balance::ReverseCalculator.
type reverseCalculator struct {
	baseCalculator
	openingAnchorDate *Date
}

func (c *reverseCalculator) calculate(ctx context.Context) ([]balanceData, error) {
	c.cache = newSyncCache(c.account, nil)
	current, err := c.account.currentAnchorBalance(ctx)
	if err != nil {
		return nil, err
	}
	endCash := c.account.cashFromTotal(current)
	endNonCash := current.Sub(endCash)
	from, err := c.account.currentAnchorDate(ctx)
	if err != nil {
		return nil, err
	}
	through, err := c.account.calculationStartDate(ctx)
	if err != nil {
		return nil, err
	}
	if err := c.loadOpeningAnchorDate(ctx, from >= through); err != nil {
		return nil, err
	}
	var result []balanceData
	for date := from; date >= through; date-- {
		day, err := c.day(ctx, date, endCash, endNonCash)
		if err != nil {
			return nil, err
		}
		result = append(result, day)
		endCash, endNonCash = day.startCashBalance, day.startNonCashBalance
	}
	return result, nil
}

// loadOpeningAnchorDate is #opening_anchor_date_if_anchored, which Rails
// first reads inside the loop.
func (c *reverseCalculator) loadOpeningAnchorDate(ctx context.Context, looping bool) error {
	if !looping {
		return nil
	}
	anchored, err := c.account.hasOpeningAnchor(ctx)
	if err != nil || !anchored {
		return err
	}
	date, err := c.account.openingAnchorDate(ctx)
	c.openingAnchorDate = &date
	return err
}

func (c *reverseCalculator) day(ctx context.Context, date Date, endCash, endNonCash decimal.Decimal) (balanceData, error) {
	f, err := c.flowsFor(ctx, date)
	if err != nil {
		return balanceData{}, err
	}
	valuation, err := c.cache.valuation(ctx, date)
	if err != nil {
		return balanceData{}, err
	}
	cashAdjustments, nonCashAdjustments := decimal.Zero, decimal.Zero
	var startCash, startNonCash decimal.Decimal
	switch {
	case c.openingAnchorDate != nil && date == *c.openingAnchorDate:
		opening, err := c.account.openingAnchorBalance(ctx)
		if err != nil {
			return balanceData{}, err
		}
		endCash = c.account.cashFromTotal(opening)
		endNonCash = opening.Sub(endCash)
		startCash, startNonCash = endCash, endNonCash
	default:
		reconciliation := false
		if valuation != nil {
			if reconciliation, err = valuation.reconciliation(); err != nil {
				return balanceData{}, err
			}
		}
		if reconciliation {
			endCash = c.account.cashFromTotal(valuation.amount)
			endNonCash = valuation.amount.Sub(endCash)
		}
		signed, err := c.signedEntryFlows(ctx, date)
		if err != nil {
			return balanceData{}, err
		}
		startCash = c.deriveCash(endCash, signed)
		startNonCash = c.deriveNonCash(endNonCash, signed)
	}
	if c.openingAnchorDate != nil && date == *c.openingAnchorDate+1 {
		opening, err := c.account.openingAnchorBalance(ctx)
		if err != nil {
			return balanceData{}, err
		}
		startCash = c.account.cashFromTotal(opening)
		startNonCash = opening.Sub(startCash)
		cashAdjustments = c.cashAdjustments(startCash, endCash, c.cashFlowsTotal(f))
		nonCashAdjustments = c.nonCashAdjustments(startNonCash, endNonCash, c.nonCashFlowsTotal(f))
	}
	return balanceData{
		date:                date,
		balance:             endCash.Add(endNonCash),
		cashBalance:         endCash,
		startCashBalance:    startCash,
		startNonCashBalance: startNonCash,
		cashInflows:         f.cashInflows,
		cashOutflows:        f.cashOutflows,
		nonCashInflows:      f.nonCashInflows,
		nonCashOutflows:     f.nonCashOutflows,
		cashAdjustments:     cashAdjustments,
		nonCashAdjustments:  nonCashAdjustments,
	}, nil
}

// signedEntryFlows: walking back, a negative amount on an asset lowers the
// start of the day.
func (c *reverseCalculator) signedEntryFlows(ctx context.Context, date Date) (decimal.Decimal, error) {
	sum, err := c.entryFlows(ctx, date)
	if c.account.asset {
		return sum, err
	}
	return sum.Neg(), err
}
