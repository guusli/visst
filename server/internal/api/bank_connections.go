package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/guusli/visst/server/internal/store"
)

const msgRequireAdmin = "Only admins can perform this action"

// EnableBankingItem::COUNTRIES
var bankCountries = []struct{ code, label string }{
	{"AT", "Austria (AT)"}, {"BE", "Belgium (BE)"}, {"BG", "Bulgaria (BG)"}, {"HR", "Croatia (HR)"},
	{"CY", "Cyprus (CY)"}, {"CZ", "Czech Republic (CZ)"}, {"DK", "Denmark (DK)"}, {"EE", "Estonia (EE)"},
	{"FI", "Finland (FI)"}, {"FR", "France (FR)"}, {"DE", "Germany (DE)"}, {"GR", "Greece (GR)"},
	{"HU", "Hungary (HU)"}, {"IS", "Iceland (IS)"}, {"IE", "Ireland (IE)"}, {"IT", "Italy (IT)"},
	{"LV", "Latvia (LV)"}, {"LI", "Liechtenstein (LI)"}, {"LT", "Lithuania (LT)"}, {"LU", "Luxembourg (LU)"},
	{"MT", "Malta (MT)"}, {"NL", "Netherlands (NL)"}, {"NO", "Norway (NO)"}, {"PL", "Poland (PL)"},
	{"PT", "Portugal (PT)"}, {"RO", "Romania (RO)"}, {"SK", "Slovakia (SK)"}, {"SI", "Slovenia (SI)"},
	{"ES", "Spain (ES)"}, {"SE", "Sweden (SE)"}, {"GB", "United Kingdom (GB)"},
}

// SyncSchedule::INTERVALS
var syncIntervals = []int{15, 30, 60, 120, 240, 360, 720}

// BankConnectionsController::ACCOUNT_TYPES, in order.
var bankAccountTypes = []string{"Depository", "CreditCard", "Loan"}

// EnableBankingAccount::CASH_ACCOUNT_TYPE_MAP
var cashAccountTypes = map[string]struct{ accountType, subtype string }{
	"CACC": {"depository", "checking"}, "SVGS": {"depository", "savings"},
	"CARD": {"credit_card", "credit_card"}, "CRCD": {"credit_card", "credit_card"},
	"LOAN": {"loan", ""}, "MORT": {"loan", "mortgage"},
	"ODFT": {"depository", "checking"}, "TRAN": {"depository", "checking"},
	"SALA": {"depository", "checking"}, "MOMA": {"depository", "savings"},
	"NREX": {"depository", "checking"}, "TAXE": {"depository", "checking"},
	"TRAS": {"depository", "checking"}, "ONDP": {"depository", "savings"},
	"CASH": {"depository", "checking"},
}

type bankConnectionJSON struct {
	ID                  string            `json:"id"`
	Bank                *string           `json:"bank"`
	Country             *string           `json:"country"`
	Status              string            `json:"status"`
	AccessUntil         *string           `json:"access_until"`
	Syncing             bool              `json:"syncing"`
	LastSyncedAt        *string           `json:"last_synced_at"`
	Imported            json.RawMessage   `json:"imported"`
	Problems            []json.RawMessage `json:"problems"`
	RateLimited         bool              `json:"rate_limited"`
	SyncIntervalMinutes *int32            `json:"sync_interval_minutes"`
	SyncStartDate       *Date             `json:"sync_start_date"`
	Accounts            []bankAccountJSON `json:"accounts"`
}

type bankAccountJSON struct {
	ID               string             `json:"id"`
	Name             *string            `json:"name"`
	IBANEnd          *string            `json:"iban_end"`
	Balance          *string            `json:"balance"`
	Currency         *string            `json:"currency"`
	Ignored          bool               `json:"ignored"`
	Account          *linkedAccountJSON `json:"account"`
	SuggestedType    *string            `json:"suggested_type"`
	SuggestedSubtype *string            `json:"suggested_subtype"`
	sortKey          string
}

type linkedAccountJSON struct {
	ID   string  `json:"id"`
	Name *string `json:"name"`
}

// errLeaveToRails marks data Go does not render exactly as Rails does, so
// Rails answers the request instead.
var errLeaveToRails = errors.New("left to Rails")

// listBankConnections is BankConnectionsController#index.
func (s *Server) listBankConnections(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	if current.User.Role != "admin" && current.User.Role != "super_admin" {
		writeError(w, http.StatusForbidden, msgRequireAdmin)
		return
	}
	if r.Header.Get("Forwarded") != "" && s.passToRails(w, r) {
		return
	}
	connections, err := s.bankConnections(r, current)
	if errors.Is(err, errLeaveToRails) && s.passToRails(w, r) {
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	base, err := railsBaseURL(r)
	if err != nil {
		internalError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"callback_url":   base + "/enable_banking_items/callback",
		"countries":      countriesJSON(),
		"sync_intervals": syncIntervals,
		"account_types":  accountTypesJSON(),
		"connections":    connections,
	})
}

func countriesJSON() []map[string]string {
	countries := make([]map[string]string, 0, len(bankCountries))
	for _, country := range bankCountries {
		countries = append(countries, map[string]string{"value": country.code, "label": country.label})
	}
	return countries
}

type accountTypeJSON struct {
	ID       string        `json:"id"`
	Name     string        `json:"name"`
	Subtypes []subtypeJSON `json:"subtypes"`
}

func accountTypesJSON() []accountTypeJSON {
	types := make([]accountTypeJSON, 0, len(bankAccountTypes))
	for _, name := range bankAccountTypes {
		accountable := accountableTypes[name]
		types = append(types, accountTypeJSON{ID: accountable.key, Name: accountable.plural, Subtypes: subtypesOf(name)})
	}
	return types
}

func (s *Server) bankConnections(r *http.Request, current *Current) ([]bankConnectionJSON, error) {
	ctx := r.Context()
	now := time.Now()
	items, err := s.queries.ListBankConnections(ctx, store.ListBankConnectionsParams{
		VisibleAfter: pgtype.Timestamp{Time: now.UTC().Add(-syncVisibleFor), Valid: true},
		FamilyID:     current.Family.ID,
	})
	if err != nil {
		return nil, fmt.Errorf("list bank connections: %w", err)
	}
	accountRows, err := s.queries.ListBankConnectionAccounts(ctx, current.Family.ID)
	if err != nil {
		return nil, fmt.Errorf("list bank accounts: %w", err)
	}
	accountsByItem := map[string][]bankAccountJSON{}
	for _, row := range accountRows {
		account, err := s.newBankAccountJSON(row)
		if err != nil {
			return nil, err
		}
		accountsByItem[row.EnableBankingItemID] = append(accountsByItem[row.EnableBankingItemID], account)
	}
	connections := make([]bankConnectionJSON, 0, len(items))
	for _, item := range items {
		connection, err := s.newBankConnectionJSON(item, current.Location, now)
		if err != nil {
			return nil, err
		}
		connection.Accounts = sortedBankAccounts(accountsByItem[item.ID])
		connections = append(connections, connection)
	}
	return connections, nil
}

func (s *Server) newBankConnectionJSON(item store.ListBankConnectionsRow, location *time.Location, now time.Time) (bankConnectionJSON, error) {
	sessionID, err := s.decryptOptional(item.SessionID)
	if err != nil {
		return bankConnectionJSON{}, fmt.Errorf("bank connection %s: %w", item.ID, err)
	}
	stats, err := parseSyncStats(item.LatestSyncStats)
	if err != nil {
		return bankConnectionJSON{}, err
	}
	syncError := item.LatestSyncError
	if syncError == nil {
		syncError = item.ChildSyncError
	}
	problems, err := syncProblems(syncError, stats)
	if err != nil {
		return bankConnectionJSON{}, err
	}
	imported := stats["tx_imported"]
	if imported == nil {
		imported = json.RawMessage("null")
	}
	session := bankSession{ID: sessionID, ExpiresAt: item.SessionExpiresAt, Status: deref(item.Status)}
	return bankConnectionJSON{
		ID:                  item.ID,
		Bank:                item.AspspName,
		Country:             item.CountryCode,
		Status:              session.connectionStatus(now),
		AccessUntil:         optionalRailsTime(item.SessionExpiresAt, location),
		Syncing:             item.Syncing,
		LastSyncedAt:        optionalRailsTime(item.LastSyncedAt, location),
		Imported:            imported,
		Problems:            problems,
		RateLimited:         jsonPresent(rubyOr(stats["rate_limited"], stats["rate_limited_at"])),
		SyncIntervalMinutes: item.SyncIntervalMinutes,
		SyncStartDate:       optionalDate(item.SyncStartDate),
	}, nil
}

// BankConnectionsController#status
func (b bankSession) connectionStatus(now time.Time) string {
	switch {
	case !b.present():
		return "not_connected"
	case b.expired(now):
		return "expired"
	case b.Status == "requires_update":
		return "needs_renewal"
	default:
		return "connected"
	}
}

// parseSyncStats reads Sync#sync_stats (serialized with JSON) as Rails
// does, where the controller treats nil as {}. Anything but an object would
// make Rails fail, and is left to it.
func parseSyncStats(raw *string) (map[string]json.RawMessage, error) {
	if raw == nil || *raw == "" {
		return map[string]json.RawMessage{}, nil
	}
	trimmed := bytes.TrimSpace([]byte(*raw))
	if string(trimmed) == "null" {
		return map[string]json.RawMessage{}, nil
	}
	var stats map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &stats); err != nil {
		return nil, fmt.Errorf("sync stats: %w: %w", errLeaveToRails, err)
	}
	if stats == nil {
		stats = map[string]json.RawMessage{}
	}
	return stats, nil
}

// syncProblems is the problems list of connection_json: the sync error and
// the messages in the stats' errors and data_quality_details, without
// blanks and repeats.
func syncProblems(syncError *string, stats map[string]json.RawMessage) ([]json.RawMessage, error) {
	texts := []string{}
	if syncError != nil {
		texts = append(texts, *syncError)
	}
	for _, key := range []string{"errors", "data_quality_details"} {
		messages, err := syncMessages(stats[key])
		if err != nil {
			return nil, err
		}
		texts = append(texts, messages...)
	}
	problems := []json.RawMessage{}
	seen := []string{}
	for _, text := range texts {
		if rubyBlank(text) || slices.Contains(seen, text) {
			continue
		}
		seen = append(seen, text)
		encoded, err := json.Marshal(text)
		if err != nil {
			return nil, err
		}
		problems = append(problems, encoded)
	}
	return problems, nil
}

// syncMessages is BankConnectionsController#messages for the shapes Go
// renders as Rails does: strings, integers, booleans, nulls and objects with
// a string or null message, alone or in a list. Others are left to Rails.
func syncMessages(raw json.RawMessage) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	value, err := decodeJSON(raw)
	if err != nil {
		return nil, err
	}
	details, isList := value.([]any)
	if !isList {
		if _, isObject := value.(map[string]any); isObject {
			return nil, fmt.Errorf("sync stats hash: %w", errLeaveToRails)
		}
		if value == nil {
			return nil, nil
		}
		details = []any{value}
	}
	messages := []string{}
	for _, detail := range details {
		if object, ok := detail.(map[string]any); ok {
			switch message := object["message"].(type) {
			case nil:
			case string:
				messages = append(messages, message)
			default:
				return nil, fmt.Errorf("sync stats message: %w", errLeaveToRails)
			}
			continue
		}
		text, err := rubyToS(detail)
		if err != nil {
			return nil, err
		}
		messages = append(messages, text)
	}
	return messages, nil
}

func decodeJSON(raw json.RawMessage) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, fmt.Errorf("sync stats: %w", err)
	}
	return value, nil
}

// rubyToS is Object#to_s for the JSON values whose Ruby form Go can spell.
func rubyToS(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	case bool:
		return strconv.FormatBool(v), nil
	case json.Number:
		if _, err := strconv.ParseInt(v.String(), 10, 64); err == nil {
			return v.String(), nil
		}
	}
	return "", fmt.Errorf("sync stats detail %T: %w", value, errLeaveToRails)
}

// rubyOr is Ruby's `a || b` on JSON values: b when a is missing, null or false.
func rubyOr(a, b json.RawMessage) json.RawMessage {
	trimmed := strings.TrimSpace(string(a))
	if a == nil || trimmed == "null" || trimmed == "false" {
		return b
	}
	return a
}

// jsonPresent is Object#present? on a JSON value.
func jsonPresent(raw json.RawMessage) bool {
	if raw == nil {
		return false
	}
	value, err := decodeJSON(raw)
	if err != nil {
		return false
	}
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return !rubyBlank(v)
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return true
	}
}

func (s *Server) newBankAccountJSON(row store.ListBankConnectionAccountsRow) (bankAccountJSON, error) {
	iban, err := s.decryptOptional(row.Iban)
	if err != nil {
		return bankAccountJSON{}, fmt.Errorf("bank account %s: %w", row.ID, err)
	}
	balance, err := numericMoney(row.CurrentBalance)
	if err != nil {
		return bankAccountJSON{}, err
	}
	account := bankAccountJSON{
		ID:       row.ID,
		Name:     row.Name,
		IBANEnd:  lastChars(iban, 4),
		Balance:  balance,
		Currency: row.Currency,
		Ignored:  row.Ignored,
		sortKey:  strings.ToLower(deref(row.Name)),
	}
	if row.LinkedAccountID != nil {
		account.Account = &linkedAccountJSON{ID: *row.LinkedAccountID, Name: row.LinkedAccountName}
	}
	if row.AccountType != nil {
		if suggestion, ok := cashAccountTypes[strings.ToUpper(*row.AccountType)]; ok {
			account.SuggestedType = &suggestion.accountType
			if suggestion.subtype != "" {
				account.SuggestedSubtype = &suggestion.subtype
			}
		}
	}
	return account, nil
}

// String#last(n)
func lastChars(s *string, n int) *string {
	if s == nil {
		return nil
	}
	runes := []rune(*s)
	last := string(runes[max(0, len(runes)-n):])
	return &last
}

// Sorted by name.downcase, as connection_json does.
func sortedBankAccounts(accounts []bankAccountJSON) []bankAccountJSON {
	if accounts == nil {
		return []bankAccountJSON{}
	}
	sort.SliceStable(accounts, func(i, j int) bool { return accounts[i].sortKey < accounts[j].sortKey })
	return accounts
}
