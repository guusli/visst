package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

// valuationAccount is what Account::ReconciliationManager and
// Account::OpeningBalanceManager read of the account.
type valuationAccount struct {
	ID              string
	AccountableType string
	Currency        string
}

// valuationEntry is an entry of a valuation, as the managers change it.
type valuationEntry struct {
	ID       string
	Date     Date
	Amount   decimal.Decimal
	Currency *string
	Name     string
	Kind     string
}

// Valuation::Name#to_s
func valuationName(kind, accountableType string) string {
	loan := accountableType == "Loan"
	switch {
	case kind == "opening_anchor" && loan:
		return "Original principal"
	case kind == "opening_anchor":
		return "Opening balance"
	case loan:
		return "Manual principal update"
	default:
		return "Manual balance update"
	}
}

// validationError is a RecordInvalid message, which the managers return as
// their result's error.
type validationError struct{ message string }

func (e validationError) Error() string { return e.message }

// reconcileBalance is Account::ReconciliationManager#reconcile_balance:
// the valuation on that date (or the given one) gets the balance, or a new
// reconciliation is made. It returns the entry's id.
func reconcileBalance(ctx context.Context, q *store.Queries, account valuationAccount, existing *valuationEntry, balance decimal.Decimal, date Date, current *Current, now time.Time) (string, error) {
	if existing == nil {
		found, err := findValuationOnDate(ctx, q, account.ID, date)
		if err != nil {
			return "", err
		}
		existing = found
	}
	if existing == nil {
		return createValuationEntry(ctx, q, account, "reconciliation", balance, date, current, now)
	}
	updated := *existing
	updated.Date, updated.Amount, updated.Currency = date, balance, &account.Currency
	if updated.Kind == "reconciliation" {
		updated.Name = valuationName("reconciliation", account.AccountableType)
	}
	return updated.ID, saveValuationEntry(ctx, q, account, *existing, updated, current, now)
}

func findValuationOnDate(ctx context.Context, q *store.Queries, accountID string, date Date) (*valuationEntry, error) {
	row, err := q.FindValuationEntryOnDate(ctx, store.FindValuationEntryOnDateParams{AccountID: accountID, Date: date.pg()})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("find valuation on %s: %w", date, err)
	}
	amount, err := decimal.NewFromString(row.Amount)
	if err != nil {
		return nil, fmt.Errorf("valuation amount %q: %w", row.Amount, err)
	}
	return &valuationEntry{
		ID: row.ID, Date: Date{row.Date.Time}, Amount: amount, Currency: row.Currency, Name: row.Name, Kind: row.Kind,
	}, nil
}

// createValuationEntry is entries.create! with a new Valuation, after
// Entry's validations of the date.
func createValuationEntry(ctx context.Context, q *store.Queries, account valuationAccount, kind string, amount decimal.Decimal, date Date, current *Current, now time.Time) (string, error) {
	if err := validateValuationDate(ctx, q, account.ID, true, nil, date, current); err != nil {
		return "", err
	}
	valuationID, err := q.InsertValuation(ctx, store.InsertValuationParams{Kind: kind, Now: pgTimestamp(now)})
	if err != nil {
		return "", fmt.Errorf("insert valuation: %w", err)
	}
	entryID, err := q.InsertValuationEntry(ctx, store.InsertValuationEntryParams{
		AccountID:   account.ID,
		Date:        date.pg(),
		Name:        valuationName(kind, account.AccountableType),
		Amount:      amount.String(),
		Currency:    &account.Currency,
		ValuationID: &valuationID,
		Now:         pgTimestamp(now),
	})
	if err != nil {
		return "", fmt.Errorf("insert valuation entry: %w", err)
	}
	return entryID, nil
}

// saveValuationEntry is entry.save! of a changed valuation entry: the
// validations run, and the row is written only when something changed.
func saveValuationEntry(ctx context.Context, q *store.Queries, account valuationAccount, before, after valuationEntry, current *Current, now time.Time) error {
	dateChanged := !after.Date.Equal(before.Date.Time)
	if err := validateValuationDate(ctx, q, account.ID, dateChanged, &after.ID, after.Date, current); err != nil {
		return err
	}
	unchanged := after.Date.Equal(before.Date.Time) && after.Amount.Equal(before.Amount) &&
		deref(after.Currency) == deref(before.Currency) && (before.Currency != nil) == (after.Currency != nil) &&
		after.Name == before.Name
	if unchanged {
		return nil
	}
	err := q.UpdateValuationEntry(ctx, store.UpdateValuationEntryParams{
		ID: after.ID, Date: after.Date.pg(), Amount: after.Amount.String(), Currency: after.Currency,
		Name: after.Name, Now: pgTimestamp(now),
	})
	if err != nil {
		return fmt.Errorf("update valuation entry: %w", err)
	}
	return nil
}

// validateValuationDate is Entry's validations of a valuation's date: unique
// among the account's valuations, and after Entry.min_supported_date.
// The uniqueness query runs for a new entry and for one whose date changes;
// exceptID is the entry itself.
func validateValuationDate(ctx context.Context, q *store.Queries, accountID string, checkUnique bool, exceptID *string, date Date, current *Current) error {
	var messages []string
	if checkUnique {
		taken, err := q.ValuationDateTaken(ctx, store.ValuationDateTakenParams{AccountID: accountID, Date: date.pg(), ExceptID: exceptID})
		if err != nil {
			return fmt.Errorf("check valuation date: %w", err)
		}
		if taken {
			messages = append(messages, "Date has already been taken")
		}
	}
	minDate := today(current.Location).addMonths(-30 * 12)
	if !date.After(minDate.Time) {
		messages = append(messages, "Date must be greater than "+minDate.String())
	}
	if len(messages) == 0 {
		return nil
	}
	return validationError{message: "Validation failed: " + strings.Join(messages, ", ")}
}
