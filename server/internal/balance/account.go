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

var ErrAccountNotFound = errors.New("account not found")

// account is the locked account row and what the calculators ask of it
// (Account, Account::Anchorable and the two balance managers). Anchors are
// read once, as the managers memoize them.
type account struct {
	q         *store.Queries
	today     Date
	now       func() time.Time
	fetchRate RateFetcher

	id                 string
	familyID           string
	currency           string
	familyCurrency     *string
	asset              bool
	nonCash            bool
	cachedBalance      *decimal.Decimal
	cachedCashBalance  *decimal.Decimal
	ownerID            *string
	name               *string
	excludeFromReports bool

	openingAnchorLoaded bool
	openingAnchor       *anchor
	currentAnchorLoaded bool
	currentAnchor       *anchor
	calcStartLoaded     bool
	calcStart           Date
}

type anchor struct {
	date   Date
	amount decimal.Decimal
}

func lockAccount(ctx context.Context, q *store.Queries, id string, today Date) (*account, error) {
	row, err := q.LockAccountForBalances(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrAccountNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("lock account %s: %w", id, err)
	}
	a := &account{
		q: q, today: today, id: row.ID, familyID: row.FamilyID, familyCurrency: row.FamilyCurrency,
		ownerID: row.OwnerID, name: row.Name, excludeFromReports: row.ExcludeFromReports,
	}
	if row.Currency == nil {
		return nil, fmt.Errorf("account %s has no currency", id)
	}
	a.currency = *row.Currency
	if a.nonCash, err = nonCashType(row.AccountableType); err != nil {
		return nil, err
	}
	a.asset = row.Classification != nil && *row.Classification == "asset"
	if a.cachedBalance, err = optionalDecimal(row.Balance); err != nil {
		return nil, fmt.Errorf("account %s balance: %w", id, err)
	}
	if a.cachedCashBalance, err = optionalDecimal(row.CashBalance); err != nil {
		return nil, fmt.Errorf("account %s cash balance: %w", id, err)
	}
	return a, nil
}

// nonCashType is Account#balance_type == :non_cash; Rails raises on any
// other accountable type.
func nonCashType(accountableType *string) (bool, error) {
	if accountableType != nil {
		switch *accountableType {
		case "Depository", "CreditCard":
			return false, nil
		case "Loan":
			return true, nil
		}
	}
	return false, fmt.Errorf("unknown account type: %v", accountableType)
}

func optionalDecimal(n pgtype.Numeric) (*decimal.Decimal, error) {
	value, ok, err := fromNumeric(n)
	if err != nil || !ok {
		return nil, err
	}
	return &value, nil
}

// flowsFactor is Balance::BaseCalculator#flows_factor.
func (a *account) flowsFactor() int32 {
	if a.asset {
		return 1
	}
	return -1
}

func (a *account) loadOpeningAnchor(ctx context.Context) (*anchor, error) {
	if a.openingAnchorLoaded {
		return a.openingAnchor, nil
	}
	row, err := a.q.OpeningAnchorEntry(ctx, a.id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("opening anchor of %s: %w", a.id, err)
	}
	if err == nil {
		if a.openingAnchor, err = newAnchor(row.Date, row.Amount); err != nil {
			return nil, fmt.Errorf("opening anchor of %s: %w", a.id, err)
		}
	}
	a.openingAnchorLoaded = true
	return a.openingAnchor, nil
}

func (a *account) hasOpeningAnchor(ctx context.Context) (bool, error) {
	opening, err := a.loadOpeningAnchor(ctx)
	return opening != nil, err
}

// openingAnchorDate is Account::OpeningBalanceManager#opening_date.
func (a *account) openingAnchorDate(ctx context.Context) (Date, error) {
	opening, err := a.loadOpeningAnchor(ctx)
	if err != nil {
		return 0, err
	}
	if opening != nil {
		return opening.date, nil
	}
	row, err := a.q.OldestEntryDates(ctx, a.id)
	if err != nil {
		return 0, fmt.Errorf("oldest entries of %s: %w", a.id, err)
	}
	candidates := []Date{}
	if d, ok, err := fromPgDate(row.OldestValuationDate); err != nil {
		return 0, err
	} else if ok {
		candidates = append(candidates, d)
	}
	if d, ok, err := fromPgDate(row.OldestOtherDate); err != nil {
		return 0, err
	} else if ok {
		candidates = append(candidates, d-1)
	}
	if len(candidates) == 0 {
		return a.today, nil
	}
	return minDate(candidates...), nil
}

// openingAnchorBalance is Account::OpeningBalanceManager#opening_balance.
func (a *account) openingAnchorBalance(ctx context.Context) (decimal.Decimal, error) {
	opening, err := a.loadOpeningAnchor(ctx)
	if err != nil || opening == nil {
		return decimal.Zero, err
	}
	return opening.amount, nil
}

func (a *account) loadCurrentAnchor(ctx context.Context) (*anchor, error) {
	if a.currentAnchorLoaded {
		return a.currentAnchor, nil
	}
	row, err := a.q.CurrentAnchorEntry(ctx, a.id)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("current anchor of %s: %w", a.id, err)
	}
	if err == nil {
		if a.currentAnchor, err = newAnchor(row.Date, row.Amount); err != nil {
			return nil, fmt.Errorf("current anchor of %s: %w", a.id, err)
		}
	}
	a.currentAnchorLoaded = true
	return a.currentAnchor, nil
}

// currentAnchorBalance is Account::CurrentBalanceManager#current_balance:
// without an anchor, the cached balance.
func (a *account) currentAnchorBalance(ctx context.Context) (decimal.Decimal, error) {
	current, err := a.loadCurrentAnchor(ctx)
	if err != nil {
		return decimal.Zero, err
	}
	if current != nil {
		return current.amount, nil
	}
	if a.cachedBalance == nil {
		return decimal.Zero, fmt.Errorf("account %s has neither a current anchor nor a balance", a.id)
	}
	return *a.cachedBalance, nil
}

// currentAnchorDate is Account::CurrentBalanceManager#current_date.
func (a *account) currentAnchorDate(ctx context.Context) (Date, error) {
	current, err := a.loadCurrentAnchor(ctx)
	if err != nil || current == nil {
		return a.today, err
	}
	return current.date, nil
}

// calculationStartDate is Balance::BaseCalculator#calculation_start_date.
func (a *account) calculationStartDate(ctx context.Context) (Date, error) {
	if a.calcStartLoaded {
		return a.calcStart, nil
	}
	openingDate, err := a.openingAnchorDate(ctx)
	if err != nil {
		return 0, err
	}
	oldest, err := a.q.OldestNonPendingEntryDate(ctx, a.id)
	if err != nil {
		return 0, fmt.Errorf("oldest entry of %s: %w", a.id, err)
	}
	start := min(openingDate, a.today)
	if d, ok, err := fromPgDate(oldest); err != nil {
		return 0, err
	} else if ok {
		start = min(start, d)
	}
	a.calcStart, a.calcStartLoaded = start, true
	return start, nil
}

// cashFromTotal is #derive_cash_balance_on_date_from_total.
func (a *account) cashFromTotal(total decimal.Decimal) decimal.Decimal {
	if a.nonCash {
		return decimal.Zero
	}
	return total
}

func newAnchor(date pgtype.Date, amount pgtype.Numeric) (*anchor, error) {
	d, ok, err := fromPgDate(date)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("anchor entry has no date")
	}
	value, ok, err := fromNumeric(amount)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, errors.New("anchor entry has no amount")
	}
	return &anchor{date: d, amount: value}, nil
}
