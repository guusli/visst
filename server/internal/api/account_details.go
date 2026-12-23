package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/store"
)

const (
	msgNotFound      = "Not found."
	msgNotAuthorized = "You don't have permission to manage this account"
	// Sync::VISIBLE_FOR: how long a sync counts as running.
	syncVisibleFor = 5 * time.Minute
)

type accountDetailsJSON struct {
	Account accountJSON `json:"account"`
	Details detailsJSON `json:"details"`
}

type detailsJSON struct {
	InstitutionDomain  any              `json:"institution_domain"`
	Notes              string           `json:"notes"`
	ExcludeFromReports bool             `json:"exclude_from_reports"`
	Subtypes           []subtypeJSON    `json:"subtypes"`
	AvailableCredit    *string          `json:"available_credit"`
	Syncing            bool             `json:"syncing"`
	Bank               *accountBankJSON `json:"bank"`
	CanEdit            bool             `json:"can_edit"`
	Owned              bool             `json:"owned"`
	IncludeInFinances  *bool            `json:"include_in_finances"`
}

type subtypeJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type accountBankJSON struct {
	LastSyncedAt       *string `json:"last_synced_at"`
	NeedsAuthorization bool    `json:"needs_authorization"`
}

// The SUBTYPES of each Accountable, in their order.
var accountableSubtypeOrder = map[string][]string{
	"Depository": {"cash", "checking", "savings", "hsa", "cd", "money_market"},
	"CreditCard": {"credit_card"},
	"Loan":       {"mortgage", "student", "auto", "home_equity", "line_of_credit", "business", "other"},
}

func subtypesOf(accountableType string) []subtypeJSON {
	labels := accountableTypes[accountableType].subtypes
	subtypes := []subtypeJSON{}
	for _, id := range accountableSubtypeOrder[accountableType] {
		subtypes = append(subtypes, subtypeJSON{ID: id, Name: labels[id]})
	}
	return subtypes
}

// accountID is the :id of a Rails route. One with a dot would be split into
// an id and a format by Rails, so ok is false and the request goes there.
func accountID(r *http.Request, name string) (id string, ok bool) {
	id = r.PathValue(name)
	return id, !strings.Contains(id, ".")
}

// visibleAccount is AccountsController#account: one the user may see that
// is not being deleted. found is false where Rails raises RecordNotFound.
func (s *Server) visibleAccount(ctx context.Context, current *Current, id string) (store.GetAccessibleAccountRow, bool, error) {
	if !uuidPattern.MatchString(id) {
		return store.GetAccessibleAccountRow{}, false, nil
	}
	row, err := s.queries.GetAccessibleAccount(ctx, store.GetAccessibleAccountParams{
		UserID: current.User.ID, AccountID: id, FamilyID: current.Family.ID, ExcludePendingDeletion: true,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return row, false, nil
	}
	if err != nil {
		return row, false, fmt.Errorf("load account: %w", err)
	}
	return row, true, nil
}

func (s *Server) passToRails(w http.ResponseWriter, r *http.Request) bool {
	if s.rails == nil {
		return false
	}
	s.rails.ServeHTTP(w, r)
	return true
}

func (s *Server) getAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := accountID(r, "id")
	if !ok && s.passToRails(w, r) {
		return
	}
	current := currentFrom(r.Context())
	row, found, err := s.visibleAccount(r.Context(), current, id)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	body, err := s.accountDetails(r.Context(), current, row)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) accountDetails(ctx context.Context, current *Current, row store.GetAccessibleAccountRow) (accountDetailsJSON, error) {
	account, err := detailedAccountJSON(row)
	if err != nil {
		return accountDetailsJSON{}, err
	}
	availableCredit, err := availableCredit(row)
	if err != nil {
		return accountDetailsJSON{}, err
	}
	visibleAfter := pgtype.Timestamp{Time: time.Now().UTC().Add(-syncVisibleFor), Valid: true}
	syncing, err := s.queries.IsSyncing(ctx, store.IsSyncingParams{SyncableType: "Account", SyncableID: row.ID, VisibleAfter: visibleAfter})
	if err != nil {
		return accountDetailsJSON{}, fmt.Errorf("account syncing: %w", err)
	}
	bank, bankSyncing, err := s.accountBank(ctx, current, row.EnableBankingItemID, visibleAfter)
	if err != nil {
		return accountDetailsJSON{}, err
	}
	institutionDomain := row.ProviderInstitutionDomain
	if domain := normalizeInstitutionDomain(row.InstitutionDomain); domain != nil {
		institutionDomain = *domain
	}
	owned := row.OwnerID != nil && *row.OwnerID == current.User.ID
	return accountDetailsJSON{
		Account: account,
		Details: detailsJSON{
			InstitutionDomain:  institutionDomain,
			Notes:              deref(row.Notes),
			ExcludeFromReports: row.ExcludeFromReports,
			Subtypes:           subtypesOf(deref(row.AccountableType)),
			AvailableCredit:    availableCredit,
			Syncing:            syncing || bankSyncing,
			Bank:               bank,
			CanEdit:            owned || deref(row.SharePermission) == "full_control",
			Owned:              owned,
			IncludeInFinances:  row.ShareIncludeInFinances,
		},
	}, nil
}

func detailedAccountJSON(row store.GetAccessibleAccountRow) (accountJSON, error) {
	balance, err := rubyMoney(row.Balance)
	if err != nil {
		return accountJSON{}, err
	}
	return newAccountJSON(store.ListAccessibleAccountsRow{
		ID: row.ID, Name: row.Name, AccountableType: row.AccountableType, Subtype: row.Subtype,
		Classification: row.Classification, Balance: balance, Currency: row.Currency,
		InstitutionName: row.InstitutionName, Status: row.Status, Linked: row.Linked,
	}), nil
}

func availableCredit(row store.GetAccessibleAccountRow) (*string, error) {
	if deref(row.AccountableType) != "CreditCard" {
		return nil, nil
	}
	return numericMoney(row.AvailableCredit)
}

// accountBank is the enable_banking_item of the account's first provider:
// whether it syncs, and what details.bank shows of it.
func (s *Server) accountBank(ctx context.Context, current *Current, itemID *string, visibleAfter pgtype.Timestamp) (*accountBankJSON, bool, error) {
	if itemID == nil {
		return nil, false, nil
	}
	state, err := s.queries.GetBankConnectionState(ctx, *itemID)
	if err != nil {
		return nil, false, fmt.Errorf("load bank connection: %w", err)
	}
	syncing, err := s.queries.IsSyncing(ctx, store.IsSyncingParams{SyncableType: "EnableBankingItem", SyncableID: *itemID, VisibleAfter: visibleAfter})
	if err != nil {
		return nil, false, fmt.Errorf("bank connection syncing: %w", err)
	}
	sessionID, err := s.decryptOptional(state.SessionID)
	if err != nil {
		return nil, false, err
	}
	session := bankSession{ID: sessionID, ExpiresAt: state.SessionExpiresAt, Status: deref(state.Status)}
	return &accountBankJSON{
		LastSyncedAt:       railsTime(state.LastSyncedAt, current.Location),
		NeedsAuthorization: session.needsAuthorization(time.Now()),
	}, syncing, nil
}

func (s *Server) decryptOptional(value *string) (*string, error) {
	if value == nil {
		return nil, nil
	}
	plain, err := s.decryptor.Decrypt(*value)
	if err != nil {
		return nil, fmt.Errorf("decrypt: %w", err)
	}
	return &plain, nil
}

// bankSession holds what EnableBankingItem's session checks read.
type bankSession struct {
	ID        *string
	ExpiresAt pgtype.Timestamp
	Status    string
}

func (b bankSession) present() bool { return b.ID != nil && !rubyBlank(*b.ID) }

func (b bankSession) valid(now time.Time) bool {
	return b.present() && (!b.ExpiresAt.Valid || utcWall(b.ExpiresAt).After(now))
}

func (b bankSession) expired(now time.Time) bool {
	return b.present() && b.ExpiresAt.Valid && !utcWall(b.ExpiresAt).After(now)
}

func (b bankSession) needsAuthorization(now time.Time) bool {
	return !b.valid(now) || b.Status == "requires_update"
}

// utcWall reads a timestamp without time zone as the UTC time Rails stored.
func utcWall(value pgtype.Timestamp) time.Time {
	t := value.Time
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC)
}

type balancePoint struct {
	Date    Date    `json:"date"`
	Balance float64 `json:"balance"`
}

// getAccountBalances is AccountsController#balances, which reads the period
// before it looks for the account.
func (s *Server) getAccountBalances(w http.ResponseWriter, r *http.Request) {
	id, ok := accountID(r, "id")
	if !ok && s.passToRails(w, r) {
		return
	}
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
	row, found, err := s.visibleAccount(r.Context(), current, id)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if !found {
		writeError(w, http.StatusNotFound, msgNotFound)
		return
	}
	balances, err := s.balanceSeries(r.Context(), row, period)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"period":   period,
		"currency": row.Currency,
		"balances": balances,
	})
}

// balanceSeries is Account#balance_series: the balance at the end of each
// day, week or month, liabilities as positive amounts.
func (s *Server) balanceSeries(ctx context.Context, row store.GetAccessibleAccountRow, period Period) ([]balancePoint, error) {
	currency := deref(row.Currency)
	signMultiplier := int32(-1)
	if deref(row.Classification) == "asset" {
		signMultiplier = 1
	}
	rows, err := s.queries.AccountBalanceSeries(ctx, store.AccountBalanceSeriesParams{
		TargetCurrency: currency,
		SignMultiplier: signMultiplier,
		AccountID:      row.ID,
		StartDate:      period.StartDate.pg(),
		EndDate:        period.EndDate.pg(),
		Step:           seriesInterval(period),
	})
	if err != nil {
		return nil, fmt.Errorf("balance series: %w", err)
	}
	points := make([]balancePoint, 0, len(rows))
	for _, point := range rows {
		balance, err := displayAmount(point.EndBalance, currency)
		if err != nil {
			return nil, err
		}
		points = append(points, balancePoint{Date: Date{point.Date.Time}, Balance: balance})
	}
	return points, nil
}

// Period#interval: monthly beyond five years, weekly beyond one.
func seriesInterval(period Period) pgtype.Interval {
	switch {
	case period.EndDate.After(period.StartDate.addMonths(60).Time):
		return pgtype.Interval{Months: 1, Valid: true}
	case period.EndDate.After(period.StartDate.addMonths(12).Time):
		return pgtype.Interval{Days: 7, Valid: true}
	default:
		return pgtype.Interval{Days: 1, Valid: true}
	}
}
