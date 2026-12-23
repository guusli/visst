package api

import (
	"context"
	"fmt"

	"github.com/shopspring/decimal"

	"github.com/guusli/visst/server/internal/store"
)

const (
	uncategorizedName  = "Uncategorized"
	uncategorizedColor = "#737373"
	uncategorizedIcon  = "circle-dashed"
	uncategorizedParam = "uncategorized"
)

// category is a family category, or the synthetic "Uncategorized" one
// (empty ID) that Category.uncategorized builds.
type category struct {
	ID       string
	Name     string
	Color    string
	Icon     string
	ParentID *string
	isSub    bool
}

func (c category) uncategorized() bool { return c.ID == "" }

func (c category) param() string {
	if c.uncategorized() {
		return uncategorizedParam
	}
	return c.ID
}

func (c category) colorOr(fallback string) string {
	if c.Color != "" {
		return c.Color
	}
	return fallback
}

type categoryTotal struct {
	Category category
	Total    decimal.Decimal
	Weight   float64
}

type periodTotal struct {
	categoryTotals []categoryTotal
}

type netCategoryTotals struct {
	expenseCategories []categoryTotal
	incomeCategories  []categoryTotal
	totalNetExpense   decimal.Decimal
	totalNetIncome    decimal.Decimal
}

type incomeStatement struct {
	expense periodTotal
	income  periodTotal
	net     netCategoryTotals
}

type totalsRow struct {
	categoryID       *string
	parentCategoryID *string
	classification   string
	total            decimal.Decimal
}

// buildIncomeStatement is IncomeStatement#net_category_totals and the
// expense and income totals it builds on, for one user and period.
func (s *Server) buildIncomeStatement(ctx context.Context, current *Current, period Period) (incomeStatement, error) {
	categories, err := s.familyCategories(ctx, current.Family.ID)
	if err != nil {
		return incomeStatement{}, err
	}
	totals, err := s.periodTotals(ctx, current, period)
	if err != nil {
		return incomeStatement{}, err
	}
	expense := buildPeriodTotal(categories, totals, "expense")
	income := buildPeriodTotal(categories, totals, "income")
	return incomeStatement{expense: expense, income: income, net: netTotals(expense, income)}, nil
}

func (s *Server) familyCategories(ctx context.Context, familyID string) ([]category, error) {
	rows, err := s.queries.FamilyCategories(ctx, familyID)
	if err != nil {
		return nil, fmt.Errorf("load categories: %w", err)
	}
	ids := make(map[string]bool, len(rows))
	for _, row := range rows {
		ids[row.ID] = true
	}
	categories := make([]category, 0, len(rows)+1)
	for _, row := range rows {
		categories = append(categories, category{
			ID: row.ID, Name: row.Name, Color: row.Color, Icon: row.LucideIcon, ParentID: row.ParentID,
			isSub: row.ParentID != nil && ids[*row.ParentID],
		})
	}
	uncategorized := category{Name: uncategorizedName, Color: uncategorizedColor, Icon: uncategorizedIcon}
	return append(categories, uncategorized), nil
}

func (s *Server) periodTotals(ctx context.Context, current *Current, period Period) ([]totalsRow, error) {
	accountIDs, err := s.queries.FinanceAccountIDs(ctx, store.FinanceAccountIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		return nil, fmt.Errorf("finance accounts: %w", err)
	}
	if len(accountIDs) == 0 {
		return nil, nil
	}
	rows, err := s.queries.IncomeStatementTotals(ctx, store.IncomeStatementTotalsParams{
		Currency:   deref(current.Family.Currency),
		FamilyID:   current.Family.ID,
		AccountIds: accountIDs,
		Today:      today(current.Location).pg(),
		StartDate:  period.StartDate.pg(),
		EndDate:    period.EndDate.pg(),
	})
	if err != nil {
		return nil, fmt.Errorf("income statement totals: %w", err)
	}
	totals := make([]totalsRow, 0, len(rows))
	for _, row := range rows {
		total, err := decimal.NewFromString(row.Total)
		if err != nil {
			return nil, fmt.Errorf("parse total %q: %w", row.Total, err)
		}
		totals = append(totals, totalsRow{row.CategoryID, row.ParentCategoryID, row.Classification, total})
	}
	return totals, nil
}

// IncomeStatement#build_period_total: each category's own total plus its
// subcategories'.
func buildPeriodTotal(categories []category, totals []totalsRow, classification string) periodTotal {
	classificationTotal := decimal.Zero
	for _, t := range totals {
		if t.classification == classification {
			classificationTotal = classificationTotal.Add(t.total)
		}
	}
	result := periodTotal{categoryTotals: make([]categoryTotal, 0, len(categories))}
	for _, c := range categories {
		total := decimal.Zero
		for _, t := range totals {
			if t.classification != classification {
				continue
			}
			own := (c.uncategorized() && t.categoryID == nil) || (!c.uncategorized() && t.categoryID != nil && *t.categoryID == c.ID)
			child := !c.uncategorized() && t.parentCategoryID != nil && *t.parentCategoryID == c.ID
			if own || child {
				total = total.Add(t.total)
			}
		}
		weight := 0.0
		if !total.IsZero() {
			weight = total.InexactFloat64() / classificationTotal.InexactFloat64() * 100
		}
		result.categoryTotals = append(result.categoryTotals, categoryTotal{Category: c, Total: total, Weight: weight})
	}
	return result
}

// IncomeStatement#net_category_totals: top-level categories netted, so
// refunds reduce spending instead of counting as income.
func netTotals(expense, income periodTotal) netCategoryTotals {
	expenseByKey, incomeByKey := map[string]categoryTotal{}, map[string]categoryTotal{}
	keys := []string{}
	index := func(totals []categoryTotal, into map[string]categoryTotal) {
		for _, ct := range totals {
			if ct.Category.isSub {
				continue
			}
			key := ct.Category.param()
			if _, seen := expenseByKey[key]; !seen {
				if _, seen := incomeByKey[key]; !seen {
					keys = append(keys, key)
				}
			}
			into[key] = ct
		}
	}
	index(expense.categoryTotals, expenseByKey)
	index(income.categoryTotals, incomeByKey)

	var result netCategoryTotals
	for _, key := range keys {
		exp, inc := expenseByKey[key], incomeByKey[key]
		c := exp.Category
		if _, ok := expenseByKey[key]; !ok {
			c = inc.Category
		}
		net := exp.Total.Sub(inc.Total)
		switch net.Sign() {
		case 1:
			result.expenseCategories = append(result.expenseCategories, categoryTotal{Category: c, Total: net})
			result.totalNetExpense = result.totalNetExpense.Add(net)
		case -1:
			result.incomeCategories = append(result.incomeCategories, categoryTotal{Category: c, Total: net.Abs()})
			result.totalNetIncome = result.totalNetIncome.Add(net.Abs())
		}
	}
	setWeights(result.expenseCategories, result.totalNetExpense)
	setWeights(result.incomeCategories, result.totalNetIncome)
	return result
}

func setWeights(totals []categoryTotal, sum decimal.Decimal) {
	for i := range totals {
		if !sum.IsZero() {
			totals[i].Weight = totals[i].Total.InexactFloat64() / sum.InexactFloat64() * 100
		}
	}
}
