package api

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/guusli/visst/server/internal/store"
)

// UncategorizedTransactionsController::GROUP_SIZE
const uncategorizedGroupSize = 100

// I18n.t("transactions.unknown_name")
const unknownTransactionName = "Unknown transaction"

type uncategorizedGroupJSON struct {
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	Count        int               `json:"count"`
	Transactions []transactionJSON `json:"transactions"`
}

// getUncategorizedGroup is UncategorizedTransactionsController#show.
func (s *Server) getUncategorizedGroup(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	current := currentFrom(ctx)
	skip, err := groupSkipParam(r.URL.Query())
	if errors.Is(err, errServedByRails) && s.rails != nil {
		s.rails.ServeHTTP(w, r)
		return
	}
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	entries, err := s.queries.UncategorizedEntries(ctx, store.UncategorizedEntriesParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		internalError(w, r, fmt.Errorf("uncategorized entries: %w", err))
		return
	}
	canAutoCategorize, err := s.canAutoCategorize(ctx, current)
	if err != nil {
		internalError(w, r, err)
		return
	}
	var group *uncategorizedGroupJSON
	if groups := groupUncategorized(entries); skip < len(groups) {
		if group, err = s.uncategorizedGroupJSON(ctx, current, groups[skip]); err != nil {
			internalError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"remaining":           len(entries),
		"can_auto_categorize": canAutoCategorize,
		"group":               group,
	})
}

func (s *Server) uncategorizedGroupJSON(ctx context.Context, current *Current, group uncategorizedGroup) (*uncategorizedGroupJSON, error) {
	ids := []string{}
	for _, entry := range group.entries[:min(len(group.entries), uncategorizedGroupSize)] {
		ids = append(ids, entry.TransactionID)
	}
	loader, err := s.newTransactionLoader(ctx, current)
	if err != nil {
		return nil, err
	}
	transactions, err := loader.inOrder(ctx, ids)
	if err != nil {
		return nil, err
	}
	return &uncategorizedGroupJSON{Name: group.name, Type: group.transactionType, Count: len(group.entries), Transactions: transactions}, nil
}

type uncategorizedGroup struct {
	name            string
	transactionType string
	entries         []store.UncategorizedEntriesRow
}

type groupingKey struct{ key, transactionType string }

// groupUncategorized is Transaction::Grouper::ByMerchantOrName over entries
// newest first: by merchant, else by name (a generic name stays alone), and
// by income or expense; biggest groups first, then by name.
func groupUncategorized(entries []store.UncategorizedEntriesRow) []uncategorizedGroup {
	order := []groupingKey{}
	byKey := map[groupingKey][]store.UncategorizedEntriesRow{}
	for _, entry := range entries {
		key := groupingKeyFor(entry)
		if _, seen := byKey[key]; !seen {
			order = append(order, key)
		}
		byKey[key] = append(byKey[key], entry)
	}
	groups := make([]uncategorizedGroup, 0, len(order))
	for _, key := range order {
		groups = append(groups, newUncategorizedGroup(key.transactionType, byKey[key]))
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if len(groups[i].entries) != len(groups[j].entries) {
			return len(groups[i].entries) > len(groups[j].entries)
		}
		return groups[i].name < groups[j].name
	})
	return groups
}

func groupingKeyFor(entry store.UncategorizedEntriesRow) groupingKey {
	transactionType := "expense"
	if entry.Negative {
		transactionType = "income"
	}
	key := entry.Name
	if merchant := presence(entry.MerchantName); merchant != nil {
		key = *merchant
	} else if genericName(entry.Name) {
		key = "entry:" + entry.ID
	}
	return groupingKey{key: key, transactionType: transactionType}
}

// Entry#generic_name? for an uncategorized transaction.
func genericName(name string) bool {
	return strings.EqualFold(strings.Trim(name, rubyWhitespace), unknownTransactionName)
}

func newUncategorizedGroup(transactionType string, entries []store.UncategorizedEntriesRow) uncategorizedGroup {
	name := entries[0].Name
	for _, entry := range entries {
		if entry.MerchantID != nil {
			if entry.MerchantName != nil {
				name = *entry.MerchantName
			}
			break
		}
	}
	return uncategorizedGroup{name: name, transactionType: transactionType, entries: entries}
}

// UncategorizedTransactionsController#auto_categorize_refusal is nil.
func (s *Server) canAutoCategorize(ctx context.Context, current *Current) (bool, error) {
	configured, err := s.openaiConfigured(ctx)
	if err != nil || !configured || !current.User.AiEnabled {
		return false, err
	}
	hasCategories, err := s.queries.FamilyHasCategories(ctx, current.Family.ID)
	if err != nil {
		return false, fmt.Errorf("family categories: %w", err)
	}
	return hasCategories, nil
}

// Provider::Openai.configured?: environment variables win over settings.
func (s *Server) openaiConfigured(ctx context.Context) (bool, error) {
	values := map[string]string{}
	for env, setting := range map[string]string{
		"OPENAI_ACCESS_TOKEN": "openai_access_token",
		"OPENAI_URI_BASE":     "openai_uri_base",
		"OPENAI_MODEL":        "openai_model",
	} {
		value := os.Getenv(env)
		if strings.TrimSpace(value) == "" {
			stored, err := s.setting(ctx, setting, "")
			if err != nil {
				return false, err
			}
			value = stored
		}
		values[setting] = strings.TrimSpace(value)
	}
	modelMissing := customOpenAIEndpoint(values["openai_uri_base"]) && values["openai_model"] == ""
	return values["openai_access_token"] != "" && !modelMissing, nil
}

var hostedOpenAIHost = regexp.MustCompile(`^(?:[a-z0-9-]+\.)?api\.openai\.com$`)

// Provider::Openai.custom_endpoint?
func customOpenAIEndpoint(uriBase string) bool {
	if uriBase == "" {
		return false
	}
	u, err := url.Parse(uriBase)
	if err != nil {
		return true
	}
	port := u.Port()
	if port == "" && u.Scheme == "https" {
		port = "443"
	}
	path := strings.TrimRight(u.EscapedPath(), "/")
	hosted := u.Scheme == "https" && hostedOpenAIHost.MatchString(strings.ToLower(u.Hostname())) && port == "443" && (path == "" || path == "/v1")
	return !hosted
}

// groupSkipParam reads skip: "0", or a positive integer the way
// BaseController#positive_integer_param reads it. One too big for a long
// fails in Rails' Array#drop, which is left to Rails.
func groupSkipParam(query url.Values) (int, error) {
	for key := range query {
		if strings.HasPrefix(key, "skip[") {
			return 0, invalidParam("skip")
		}
	}
	values := query["skip"]
	if len(values) == 0 {
		return 0, nil
	}
	value := values[len(values)-1]
	if value == "0" || strings.TrimSpace(value) == "" {
		return 0, nil
	}
	skip, ok := rubyInteger(value)
	if !ok || skip <= 0 {
		return 0, invalidParam("skip")
	}
	if skip == math.MaxInt {
		return 0, errServedByRails
	}
	return skip, nil
}

const rubyWhitespace = "\x00\t\n\v\f\r "

var rubyIntegerPattern = regexp.MustCompile(`^[+-]?(?:0[dD])?[0-9]+(?:_[0-9]+)*$`)

// rubyInteger is Integer(value, 10): surrounding whitespace, a sign, a 0d
// prefix and single underscores between digits are allowed. A number too
// big for an int saturates.
func rubyInteger(value string) (int, bool) {
	trimmed := strings.Trim(value, "\t\n\v\f\r ")
	if !rubyIntegerPattern.MatchString(trimmed) {
		return 0, false
	}
	negative := strings.HasPrefix(trimmed, "-")
	digits := strings.TrimLeft(trimmed, "+-")
	if len(digits) > 1 && (digits[1] == 'd' || digits[1] == 'D') {
		digits = digits[2:]
	}
	digits = strings.ReplaceAll(digits, "_", "")
	number, err := strconv.Atoi(digits)
	if err != nil {
		number = math.MaxInt
	}
	if negative {
		return -number, true
	}
	return number, true
}
