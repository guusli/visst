package api

import (
	"errors"
	"math"
	"net/http"
	"sort"
)

const (
	colorSuccess     = "var(--color-success)"
	colorDestructive = "var(--color-destructive)"
)

type sankeyNode struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	CategoryID *string `json:"category_id"`
	Value      float64 `json:"value"`
	Percentage float64 `json:"percentage"`
	Color      string  `json:"color"`
}

type sankeyLink struct {
	Source     int     `json:"source"`
	Target     int     `json:"target"`
	Value      float64 `json:"value"`
	Color      string  `json:"color"`
	Percentage float64 `json:"percentage"`
}

type outflowCategory struct {
	CategoryID string  `json:"category_id"`
	Name       string  `json:"name"`
	Amount     float64 `json:"amount"`
	Percentage float64 `json:"percentage"`
	Color      string  `json:"color"`
	Icon       string  `json:"icon"`
}

func (s *Server) getDashboard(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	period, err := s.requestedPeriod(r, current)
	var invalid paramError
	if errors.As(err, &invalid) {
		writeError(w, http.StatusUnprocessableEntity, invalid.Error())
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	statement, err := s.buildIncomeStatement(r.Context(), current, period)
	if err != nil {
		internalError(w, r, err)
		return
	}
	nodes, links := cashflow(statement)
	currency := deref(current.Family.Currency)
	writeJSON(w, http.StatusOK, map[string]any{
		"period":          period,
		"currency":        currency,
		"currency_symbol": currencySymbols[currency],
		"cashflow":        map[string]any{"nodes": nodes, "links": links},
		"outflows": map[string]any{
			"total":      round(statement.net.totalNetExpense.InexactFloat64(), 2),
			"categories": outflows(statement.net),
		},
	})
}

func outflows(net netCategoryTotals) []outflowCategory {
	totals := make([]categoryTotal, 0, len(net.expenseCategories))
	for _, ct := range net.expenseCategories {
		if !ct.Total.IsZero() {
			totals = append(totals, ct)
		}
	}
	sort.SliceStable(totals, func(i, j int) bool { return totals[i].Total.GreaterThan(totals[j].Total) })
	result := make([]outflowCategory, 0, len(totals))
	for _, ct := range totals {
		result = append(result, outflowCategory{
			CategoryID: ct.Category.param(),
			Name:       ct.Category.Name,
			Amount:     round(ct.Total.InexactFloat64(), 2),
			Percentage: round(ct.Weight, 1),
			Color:      ct.Category.colorOr(uncategorizedColor),
			Icon:       ct.Category.Icon,
		})
	}
	return result
}

type netSubcategory struct {
	category  category
	total     float64
	direction string
}

type sankey struct {
	nodes   []sankeyNode
	links   []sankeyLink
	indices map[string]int
}

func (s *sankey) node(key, name string, value, percentage float64, color string, c *category) int {
	if index, ok := s.indices[key]; ok {
		return index
	}
	var categoryID *string
	if c != nil {
		param := c.param()
		categoryID = &param
	}
	s.nodes = append(s.nodes, sankeyNode{key, name, categoryID, round(value, 2), round(percentage, 1), color})
	s.indices[key] = len(s.nodes) - 1
	return len(s.nodes) - 1
}

func (s *sankey) link(source, target int, value float64, color string, percentage float64) {
	s.links = append(s.links, sankeyLink{source, target, value, color, percentage})
}

// cashflow is Dashboard#cashflow: income flows into one Cash Flow node and
// out to expenses, with the difference as surplus or deficit.
func cashflow(statement incomeStatement) ([]sankeyNode, []sankeyLink) {
	graph := &sankey{indices: map[string]int{}, nodes: []sankeyNode{}, links: []sankeyLink{}}
	totalIncome := round(statement.net.totalNetIncome.InexactFloat64(), 2)
	totalExpense := round(statement.net.totalNetExpense.InexactFloat64(), 2)
	capacity := math.Max(totalIncome, totalExpense)
	cashFlow := graph.node("cash_flow_node", "Cash Flow", capacity, 100, colorSuccess, nil)

	subsByParent := netSubcategories(statement.expense, statement.income)
	graph.addCategoryNodes(statement.net.incomeCategories, totalIncome, "income", subsByParent, cashFlow, true)
	graph.addCategoryNodes(statement.net.expenseCategories, totalExpense, "expense", subsByParent, cashFlow, false)

	net := round(totalIncome-totalExpense, 2)
	switch {
	case net > 0:
		percentage := 0.0
		if totalIncome != 0 {
			percentage = round(net/totalIncome*100, 1)
		}
		surplus := graph.node("surplus_node", "Surplus", net, percentage, colorSuccess, nil)
		graph.link(cashFlow, surplus, net, colorSuccess, percentage)
	case net < 0:
		deficit := math.Abs(net)
		percentage := 0.0
		if capacity != 0 {
			percentage = round(deficit/capacity*100, 1)
		}
		node := graph.node("deficit_node", "Deficit", deficit, percentage, colorDestructive, nil)
		graph.link(node, cashFlow, deficit, colorDestructive, percentage)
	}
	return graph.nodes, graph.links
}

// Dashboard#build_net_subcategories
func netSubcategories(expense, income periodTotal) map[string][]netSubcategory {
	expenseSubs, incomeSubs := map[string]categoryTotal{}, map[string]categoryTotal{}
	ids := []string{}
	seen := map[string]bool{}
	collect := func(totals []categoryTotal, into map[string]categoryTotal) {
		for _, ct := range totals {
			if ct.Category.ParentID == nil {
				continue
			}
			into[ct.Category.ID] = ct
			if !seen[ct.Category.ID] {
				seen[ct.Category.ID] = true
				ids = append(ids, ct.Category.ID)
			}
		}
	}
	collect(expense.categoryTotals, expenseSubs)
	collect(income.categoryTotals, incomeSubs)

	result := map[string][]netSubcategory{}
	for _, id := range ids {
		exp, hasExp := expenseSubs[id]
		inc := incomeSubs[id]
		net := exp.Total.Sub(inc.Total)
		if net.IsZero() {
			continue
		}
		c := inc.Category
		if hasExp {
			c = exp.Category
		}
		direction := "income"
		if net.IsPositive() {
			direction = "expense"
		}
		result[*c.ParentID] = append(result[*c.ParentID], netSubcategory{c, net.Abs().InexactFloat64(), direction})
	}
	return result
}

// Dashboard#process_net_category_nodes
func (s *sankey) addCategoryNodes(totals []categoryTotal, total float64, prefix string, subsByParent map[string][]netSubcategory, cashFlow int, inbound bool) {
	matching, oppositePrefix := "expense", "income"
	if inbound {
		matching, oppositePrefix = "income", "expense"
	}
	flow := func(from, to int, value float64, color string, percentage float64) {
		if inbound {
			s.link(from, to, value, color, percentage)
		} else {
			s.link(to, from, value, color, percentage)
		}
	}

	for _, ct := range totals {
		value := round(ct.Total.InexactFloat64(), 2)
		if value == 0 {
			continue
		}
		percentage := percentOf(value, total)
		color := ct.Category.colorOr(uncategorizedColor)
		key := prefix + "_" + ct.Category.param()
		if ct.Category.uncategorized() {
			key = prefix + "_" + ct.Category.Name
		}

		var same, opposite []netSubcategory
		if !ct.Category.uncategorized() {
			for _, sub := range subsByParent[ct.Category.ID] {
				if sub.direction == matching {
					same = append(same, sub)
				} else {
					opposite = append(opposite, sub)
				}
			}
		}

		c := ct.Category
		parent := s.node(key, c.Name, value, percentage, color, &c)
		flow(parent, cashFlow, value, color, percentage)
		for _, sub := range same {
			subValue := round(sub.total, 2)
			subPercentage := percentOf(subValue, value)
			subColor := sub.category.colorOr(color)
			subCategory := sub.category
			index := s.node(prefix+"_sub_"+sub.category.ID, sub.category.Name, subValue, subPercentage, subColor, &subCategory)
			flow(index, parent, subValue, subColor, subPercentage)
		}

		for _, sub := range opposite {
			subValue := round(sub.total, 2)
			subPercentage := percentOf(subValue, total)
			subColor := sub.category.colorOr(color)
			subCategory := sub.category
			index := s.node(oppositePrefix+"_sub_"+sub.category.ID, sub.category.Name, subValue, subPercentage, subColor, &subCategory)
			flow(cashFlow, index, subValue, subColor, subPercentage)
		}
	}
}

func percentOf(value, total float64) float64 {
	if total == 0 {
		return 0
	}
	return round(value/total*100, 1)
}

// round is Ruby's Float#round: half away from zero.
func round(value float64, places int) float64 {
	scale := math.Pow(10, float64(places))
	return math.Round(value*scale) / scale
}
