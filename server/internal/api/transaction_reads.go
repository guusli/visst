package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

// What Account#permission_for answers for one user: "owner", a share's
// permission, or "" when the account is not shared with them.
type permission string

const ownerPermission permission = "owner"

// AccountPolicy#update?
func (p permission) update() bool { return p == ownerPermission || p == "full_control" }

// AccountPolicy#annotate?
func (p permission) annotate() bool { return p.update() || p == "read_write" }

// Account#shared_with?
func (p permission) shared() bool { return p != "" }

var transferKinds = []string{"funds_movement", "cc_payment", "loan_payment"}

// errServedByRails marks a case Go leaves to Rails.
var errServedByRails = errors.New("served by rails")

// entryRoute serves a path with a transaction entry's id once signed in.
// An id with a dot holds Rails' format suffix, so Rails routes it itself,
// before it checks the session.
func (s *Server) entryRoute(next http.HandlerFunc) http.Handler {
	authenticated := s.authenticated(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.PathValue("id"), ".") && s.rails != nil {
			s.rails.ServeHTTP(w, r)
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}

// requestedEntry is TransactionJson#entry: the transaction entry with the
// path's id among Current.accessible_entries, or a 404.
func (s *Server) requestedEntry(w http.ResponseWriter, r *http.Request) (store.TransactionEntryRow, bool) {
	current := currentFrom(r.Context())
	id, ok := railsUUID(r.PathValue("id"))
	if !ok {
		writeError(w, http.StatusNotFound, msgNotFound)
		return store.TransactionEntryRow{}, false
	}
	entry, err := s.queries.TransactionEntry(r.Context(), store.TransactionEntryParams{EntryID: id, UserID: &current.User.ID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, msgNotFound)
		return entry, false
	}
	if err != nil {
		internalError(w, r, fmt.Errorf("load entry %s: %w", id, err))
		return entry, false
	}
	if entry.FamilyID != current.Family.ID || !permission(entry.Permission).shared() {
		writeError(w, http.StatusNotFound, msgNotFound)
		return entry, false
	}
	return entry, true
}

// transactionLoader renders transaction_json for any transactions, with
// what every row of one request shares.
type transactionLoader struct {
	queries    *store.Queries
	userID     string
	accessible []string
	brandfetch brandfetchSettings
}

func (s *Server) newTransactionLoader(ctx context.Context, current *Current) (*transactionLoader, error) {
	accessible, err := s.queries.AccessibleAccountIDs(ctx, store.AccessibleAccountIDsParams{FamilyID: current.Family.ID, UserID: &current.User.ID})
	if err != nil {
		return nil, fmt.Errorf("accessible accounts: %w", err)
	}
	brandfetch, err := s.loadBrandfetch(ctx)
	if err != nil {
		return nil, err
	}
	return &transactionLoader{queries: s.queries, userID: current.User.ID, accessible: accessible, brandfetch: brandfetch}, nil
}

// inOrder renders the transactions with these ids in the order given,
// leaving out ids that have none.
func (l *transactionLoader) inOrder(ctx context.Context, transactionIDs []string) ([]transactionJSON, error) {
	result := []transactionJSON{}
	if len(transactionIDs) == 0 {
		return result, nil
	}
	rows, err := l.queries.TransactionRowsByID(ctx, store.TransactionRowsByIDParams{UserID: &l.userID, TransactionIds: transactionIDs})
	if err != nil {
		return nil, fmt.Errorf("load transactions: %w", err)
	}
	byID := map[string]transactionJSON{}
	for _, row := range rows {
		byID[row.TransactionID] = newTransactionJSON(store.SearchTransactionsPageRow(row), l.accessible, l.brandfetch)
	}
	for _, id := range transactionIDs {
		if t, ok := byID[id]; ok {
			result = append(result, t)
		}
	}
	return result, nil
}

func (l *transactionLoader) one(ctx context.Context, transactionID string) (*transactionJSON, error) {
	found, err := l.inOrder(ctx, []string{transactionID})
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (s *Server) accountPermissions(ctx context.Context, userID string, accountIDs []string) (map[string]permission, error) {
	rows, err := s.queries.AccountPermissions(ctx, store.AccountPermissionsParams{UserID: &userID, AccountIds: accountIDs})
	if err != nil {
		return nil, fmt.Errorf("account permissions: %w", err)
	}
	permissions := map[string]permission{}
	for _, row := range rows {
		permissions[row.ID] = permission(row.Permission)
	}
	return permissions, nil
}

var (
	railsUUIDPattern       = regexp.MustCompile(`^(?:[a-fA-F0-9]{4}-?){8}$`)
	railsBracedUUIDPattern = regexp.MustCompile(`^\{(?:[a-fA-F0-9]{4}-?){8}\}$`)
)

// railsUUID casts an id the way Active Record's PostgreSQL uuid type does:
// braces, missing hyphens and upper case are accepted, anything else is no id.
func railsUUID(value string) (string, bool) {
	if !railsUUIDPattern.MatchString(value) && !railsBracedUUIDPattern.MatchString(value) {
		return "", false
	}
	hex := strings.ToLower(strings.NewReplacer("{", "", "}", "", "-", "").Replace(value))
	return hex[0:8] + "-" + hex[8:12] + "-" + hex[12:16] + "-" + hex[16:20] + "-" + hex[20:], true
}
