package api

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/store"
)

var perPageOptions = []int{10, 20, 30, 50, 100}

type transactionJSON struct {
	ID                string        `json:"id"`
	Date              Date          `json:"date"`
	Name              string        `json:"name"`
	Amount            string        `json:"amount"`
	Currency          *string       `json:"currency"`
	Pending           bool          `json:"pending"`
	Excluded          bool          `json:"excluded"`
	Transfer          bool          `json:"transfer"`
	TransferSuggested bool          `json:"transfer_suggested"`
	PossibleDuplicate bool          `json:"possible_duplicate"`
	SplitPart         bool          `json:"split_part"`
	Account           accountRef    `json:"account"`
	Category          *categoryJSON `json:"category"`
	Merchant          *merchantJSON `json:"merchant"`
	CanCategorize     bool          `json:"can_categorize"`
	transactionID     string
	hasTransferRecord bool
	categoryEditable  bool
}

type accountRef struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
}

type categoryJSON struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	Color    string  `json:"color"`
	ParentID *string `json:"parent_id"`
	Icon     string  `json:"icon"`
}

type merchantJSON struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	LogoURL      *string `json:"logo_url"`
	Own          bool    `json:"own"`
	Color        *string `json:"color"`
	WebsiteURL   *string `json:"website_url"`
	UploadedLogo bool    `json:"uploaded_logo"`
}

type paginationJSON struct {
	Page       int   `json:"page"`
	PerPage    int   `json:"per_page"`
	TotalPages int   `json:"total_pages"`
	TotalCount int64 `json:"total_count"`
}

func (s *Server) listTransactions(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	ctx := r.Context()

	accessible, err := s.queries.AccessibleAccountIDs(ctx, store.AccessibleAccountIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		internalError(w, r, err)
		return
	}
	filters, page, perPage, err := s.transactionFilters(r, current, accessible)
	var invalid paramError
	if errors.As(err, &invalid) {
		writeError(w, http.StatusUnprocessableEntity, invalid.Error())
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}

	count, err := s.queries.CountTransactions(ctx, filters)
	if err != nil {
		internalError(w, r, err)
		return
	}
	totalPages := max(1, int((count+int64(perPage)-1)/int64(perPage)))
	page = min(page, totalPages)

	rows, err := s.queries.SearchTransactionsPage(ctx, pageParams(filters, &current.User.ID, page, perPage))
	if err != nil {
		internalError(w, r, err)
		return
	}
	brandfetch, err := s.loadBrandfetch(ctx)
	if err != nil {
		internalError(w, r, err)
		return
	}
	transactions := make([]transactionJSON, 0, len(rows))
	for _, row := range rows {
		transactions = append(transactions, newTransactionJSON(row, accessible, brandfetch))
	}
	hints, err := s.transferHints(ctx, current, transactions)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"transactions":   transactions,
		"transfer_hints": hints,
		"pagination":     paginationJSON{Page: page, PerPage: perPage, TotalPages: totalPages, TotalCount: count},
	})
}

// transactionFilters reads the query the way TransactionsController#filters
// does, refusing values Rails refuses.
func (s *Server) transactionFilters(r *http.Request, current *Current, accessible []string) (store.CountTransactionsParams, int, int, error) {
	query := r.URL.Query()
	params := store.CountTransactionsParams{FamilyID: current.Family.ID, AccessibleAccountIds: accessible, CategoryIds: []string{}}

	start, err := dateParam(query.Get("start_date"), "start_date")
	if err != nil {
		return params, 0, 0, err
	}
	end, err := dateParam(query.Get("end_date"), "end_date")
	if err != nil {
		return params, 0, 0, err
	}
	if start != nil {
		params.StartDate = start.pg()
	}
	if end != nil {
		params.EndDate = end.pg()
	}
	if search := query.Get("search"); strings.TrimSpace(search) != "" {
		params.SearchPattern = "%" + escapeLike(search) + "%"
	}

	accountIDs, err := listParam(query, "account_ids", nil)
	if err != nil {
		return params, 0, 0, err
	}
	params.AccountIds = uuidsOrNoMatch(accountIDs)

	if err := s.applyCategoryFilter(r, current, query, &params); err != nil {
		return params, 0, 0, err
	}
	if err := applyTypeFilter(query, &params); err != nil {
		return params, 0, 0, err
	}
	statuses, err := listParam(query, "status", []string{"pending", "confirmed"})
	if err != nil {
		return params, 0, 0, err
	}
	if len(statuses) == 1 {
		params.Status = statuses[0]
	}

	page, err := positiveIntParam(query, "page", 1)
	if err != nil {
		return params, 0, 0, err
	}
	perPage, err := positiveIntParam(query, "per_page", 50)
	if err != nil {
		return params, 0, 0, err
	}
	if !slices.Contains(perPageOptions, perPage) {
		return params, 0, 0, invalidParam("per_page")
	}
	return params, page, perPage, nil
}

func (s *Server) applyCategoryFilter(r *http.Request, current *Current, query url.Values, params *store.CountTransactionsParams) error {
	ids, err := listParam(query, "category_ids", nil)
	if err != nil || len(ids) == 0 {
		return err
	}
	real := []string{}
	for _, id := range ids {
		if id == uncategorizedParam {
			params.IncludeUncategorized = true
			continue
		}
		if !uuidPattern.MatchString(id) {
			return invalidParam("category_ids")
		}
		real = append(real, id)
	}
	found, err := s.queries.CategoryIDsInFamily(r.Context(), store.CategoryIDsInFamilyParams{FamilyID: current.Family.ID, Ids: real})
	if err != nil {
		return err
	}
	if len(found) != len(real) {
		return invalidParam("category_ids")
	}
	params.FilterCategories = true
	params.CategoryIds = real
	return nil
}

func applyTypeFilter(query url.Values, params *store.CountTransactionsParams) error {
	types, err := listParam(query, "types", []string{"income", "expense", "transfer"})
	if err != nil || len(types) == 0 || len(types) == 3 {
		return err
	}
	params.FilterTypes = true
	params.WantIncome = slices.Contains(types, "income")
	params.WantExpense = slices.Contains(types, "expense")
	params.WantTransfer = slices.Contains(types, "transfer")
	return nil
}

func pageParams(f store.CountTransactionsParams, userID *string, page, perPage int) store.SearchTransactionsPageParams {
	return store.SearchTransactionsPageParams{
		UserID: userID, FamilyID: f.FamilyID, AccessibleAccountIds: f.AccessibleAccountIds,
		FilterCategories: f.FilterCategories, CategoryIds: f.CategoryIds, IncludeUncategorized: f.IncludeUncategorized,
		FilterTypes: f.FilterTypes, WantTransfer: f.WantTransfer, WantExpense: f.WantExpense, WantIncome: f.WantIncome,
		Status: f.Status, SearchPattern: f.SearchPattern, StartDate: f.StartDate, EndDate: f.EndDate, AccountIds: f.AccountIds,
		PageLimit: int32(perPage), PageOffset: int32((page - 1) * perPage),
	}
}

func newTransactionJSON(row store.SearchTransactionsPageRow, accessible []string, brandfetch brandfetchSettings) transactionJSON {
	hasInflowTransfer := row.InflowTransferID != nil
	hasOutflowTransfer := row.OutflowTransferID != nil
	isTransferKind := slices.Contains([]string{"funds_movement", "cc_payment", "loan_payment"}, row.Kind)

	// Transaction#category_set_on_transfer_outflow?
	setOnOutflow := hasInflowTransfer && row.InflowTransferCategorizable
	transferStatus := row.InflowTransferStatus
	if !hasInflowTransfer {
		transferStatus = row.OutflowTransferStatus
	}
	categoryEditable := !setOnOutflow && (!isTransferKind ||
		(!hasInflowTransfer && !hasOutflowTransfer) ||
		(!hasInflowTransfer && row.OutflowTransferCategorizable))

	return transactionJSON{
		ID:                row.EntryID,
		Date:              Date{row.Date.Time},
		Name:              row.Name,
		Amount:            row.Amount,
		Currency:          row.Currency,
		Pending:           row.Pending,
		Excluded:          row.Excluded,
		Transfer:          isTransferKind,
		TransferSuggested: transferStatus != nil && *transferStatus == "pending",
		PossibleDuplicate: row.Pending && row.HasPotentialDuplicate,
		SplitPart:         row.SplitPart,
		Account:           accountRef{ID: row.AccountID, Name: row.AccountName},
		Category:          shownCategory(row, setOnOutflow, accessible),
		Merchant:          newMerchantJSON(row, brandfetch),
		CanCategorize:     categoryEditable && row.Annotatable,
		transactionID:     row.TransactionID,
		hasTransferRecord: hasInflowTransfer || hasOutflowTransfer,
		categoryEditable:  categoryEditable,
	}
}

// The category the API shows: a loan payment's comes from its outflow leg
// when the user can see that account.
func shownCategory(row store.SearchTransactionsPageRow, setOnOutflow bool, accessible []string) *categoryJSON {
	if setOnOutflow && row.OutflowLegAccountID != nil && slices.Contains(accessible, *row.OutflowLegAccountID) {
		if row.OutflowCategoryID == nil {
			return nil
		}
		return &categoryJSON{*row.OutflowCategoryID, deref(row.OutflowCategoryName), deref(row.OutflowCategoryColor), row.OutflowCategoryParentID, deref(row.OutflowCategoryIcon)}
	}
	if row.CategoryID == nil {
		return nil
	}
	return &categoryJSON{*row.CategoryID, deref(row.CategoryName), deref(row.CategoryColor), row.CategoryParentID, deref(row.CategoryIcon)}
}

func newMerchantJSON(row store.SearchTransactionsPageRow, brandfetch brandfetchSettings) *merchantJSON {
	if row.MerchantID == nil {
		return nil
	}
	return &merchantJSON{
		ID:           *row.MerchantID,
		Name:         deref(row.MerchantName),
		LogoURL:      brandfetch.transform(presence(row.MerchantLogoUrl)),
		Own:          deref(row.MerchantType) == "FamilyMerchant",
		Color:        row.MerchantColor,
		WebsiteURL:   presence(row.MerchantWebsiteUrl),
		UploadedLogo: row.MerchantUploadedLogo,
	}
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Rails casts an id that is not a UUID to NULL, which matches nothing.
func uuidsOrNoMatch(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if uuidPattern.MatchString(id) {
			out = append(out, id)
		} else {
			out = append(out, "00000000-0000-0000-0000-000000000000")
		}
	}
	return out
}

// listParam is BaseController#list_param: name[]=a&name[]=b, unique, and
// only allowed values. A plain name=a is not a list and is refused.
func listParam(query url.Values, name string, allowed []string) ([]string, error) {
	if values, ok := query[name]; ok && strings.Join(values, "") != "" {
		return nil, invalidParam(name)
	}
	values := query[name+"[]"]
	result := []string{}
	for _, v := range values {
		if allowed != nil && !slices.Contains(allowed, v) {
			return nil, invalidParam(name)
		}
		if !slices.Contains(result, v) {
			result = append(result, v)
		}
	}
	return result, nil
}

func positiveIntParam(query url.Values, name string, fallback int) (int, error) {
	raw := query.Get(name)
	if strings.TrimSpace(raw) == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value <= 0 {
		return 0, invalidParam(name)
	}
	return value, nil
}

// ActiveRecord::Base.sanitize_sql_like
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func pgDate(d pgtype.Date) Date { return Date{d.Time} }
