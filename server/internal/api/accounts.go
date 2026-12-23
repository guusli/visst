package api

import (
	"net/http"

	"github.com/guusli/visst/server/internal/store"
)

type accountJSON struct {
	ID              string  `json:"id"`
	Name            *string `json:"name"`
	Type            string  `json:"type"`
	Subtype         *string `json:"subtype"`
	TypeLabel       string  `json:"type_label"`
	Classification  *string `json:"classification"`
	Balance         string  `json:"balance"`
	Currency        *string `json:"currency"`
	InstitutionName *string `json:"institution_name"`
	Active          bool    `json:"active"`
	Linked          bool    `json:"linked"`
}

func (s *Server) listAccounts(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	rows, err := s.queries.ListAccessibleAccounts(r.Context(), store.ListAccessibleAccountsParams{
		FamilyID:        current.Family.ID,
		UserID:          &current.User.ID,
		IncludeInactive: r.URL.Query().Get("include_inactive") == "true",
	})
	if err != nil {
		internalError(w, r, err)
		return
	}
	accounts := make([]accountJSON, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, newAccountJSON(row))
	}
	writeJSON(w, http.StatusOK, map[string]any{"accounts": accounts})
}

func newAccountJSON(row store.ListAccessibleAccountsRow) accountJSON {
	accountable := accountableTypes[deref(row.AccountableType)]
	return accountJSON{
		ID:              row.ID,
		Name:            row.Name,
		Type:            accountable.key,
		Subtype:         row.Subtype,
		TypeLabel:       accountable.label(row.Subtype),
		Classification:  row.Classification,
		Balance:         row.Balance,
		Currency:        row.Currency,
		InstitutionName: optionalString(row.InstitutionName),
		Active:          deref(row.Status) != "disabled",
		Linked:          row.Linked,
	}
}

// What Accountable gives per type: the key, the plural name and the long
// subtype labels from config/locales (English only, like the Rails API).
type accountableType struct {
	key      string
	plural   string
	subtypes map[string]string
}

func (t accountableType) label(subtype *string) string {
	if subtype != nil {
		if label, ok := t.subtypes[*subtype]; ok {
			return label
		}
	}
	return t.plural
}

var accountableTypes = map[string]accountableType{
	"Depository": {key: "depository", plural: "Cash", subtypes: map[string]string{
		"cash": "Cash", "checking": "Checking", "savings": "Savings",
		"hsa": "Health Savings Account", "cd": "Certificate of Deposit", "money_market": "Money Market",
	}},
	"CreditCard": {key: "credit_card", plural: "Credit Card", subtypes: map[string]string{
		"credit_card": "Credit Card",
	}},
	"Loan": {key: "loan", plural: "Loan", subtypes: map[string]string{
		"mortgage": "Mortgage", "student": "Student Loan", "auto": "Auto Loan", "home_equity": "Home Equity Loan",
		"line_of_credit": "Line of Credit", "business": "Business Loan", "other": "Other Loan",
	}},
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// sqlc cannot type a COALESCE over a lateral join, so it hands it over untyped.
func optionalString(value any) *string {
	if s, ok := value.(string); ok {
		return &s
	}
	return nil
}
