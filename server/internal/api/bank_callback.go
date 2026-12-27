package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"

	"github.com/jackc/pgx/v5/pgxpool"
)

// BankAuthorizer finishes connecting a bank once the user is back from it.
type BankAuthorizer interface {
	CompleteAuthorization(ctx context.Context, pool *pgxpool.Pool, connectionID, code string) error
}

const (
	bankConnected = "connected"
	bankDenied    = "denied"
	bankFailed    = "failed"
)

// returnFromBank is where the bank sends the user's browser. It answers
// with the banks page, which shows the result.
func (s *Server) returnFromBank(w http.ResponseWriter, r *http.Request) {
	current, err := s.loadCurrent(r)
	if errors.Is(err, errUnauthenticated) {
		http.Redirect(w, r, "/sign-in", http.StatusFound)
		return
	}
	if err != nil {
		internalError(w, r, err)
		return
	}
	query := r.URL.Query()
	if reason := query.Get("error"); reason != "" {
		slog.Warn("bank authorization denied", "error", reason, "description", query.Get("error_description"))
		redirectToBanks(w, r, bankDenied)
		return
	}
	result := bankConnected
	if err := s.finishBankConnection(w, r, current, query); err != nil {
		slog.Error("finish bank connection", "err", err)
		result = bankFailed
	}
	redirectToBanks(w, r, result)
}

func redirectToBanks(w http.ResponseWriter, r *http.Request, result string) {
	http.Redirect(w, r, "/settings/banks?result="+url.QueryEscape(result), http.StatusFound)
}

func (s *Server) finishBankConnection(w http.ResponseWriter, r *http.Request, current *Current, query url.Values) error {
	code, state := query.Get("code"), query.Get("state")
	if code == "" || state == "" {
		return errors.New("bank callback without code or state")
	}
	if s.config.BankAuthorizer == nil {
		return errors.New("no Enable Banking client is set up")
	}
	connectionID, err := s.consumeOAuthState(w, r, state)
	if err != nil {
		return err
	}
	ctx := r.Context()
	connection, err := s.bankConnectionByID(ctx, s.queries, current, connectionID)
	if err != nil {
		return fmt.Errorf("bank connection of the callback: %w", err)
	}
	flow := &bankAuthorization{s: s, connection: connection, remoteIP: clientIP(r)}
	if _, err := flow.rememberPsuIP(ctx, connection); err != nil {
		return err
	}
	if err := s.config.BankAuthorizer.CompleteAuthorization(ctx, s.pool, connection.ID, code); err != nil {
		return err
	}
	target := syncable{Type: "EnableBankingItem", ID: connection.ID, FamilyID: connection.FamilyID}
	return s.syncUnlessSyncing(ctx, current, target)
}

// consumeOAuthState is the connection the state was made for. The state must
// be from this browser's session, so a link made by someone else cannot
// attach their bank to this family; it works once.
func (s *Server) consumeOAuthState(w http.ResponseWriter, r *http.Request, state string) (string, error) {
	session := s.loadRailsSession(r)
	states, err := s.pendingOAuthStates(r, session)
	if err != nil {
		return "", err
	}
	connectionID := ""
	kept := []oauthState{}
	for _, pending := range states {
		if subtle.ConstantTimeCompare([]byte(pending.state), []byte(state)) == 1 {
			connectionID, _ = pending.item.(string)
			continue
		}
		kept = append(kept, pending)
	}
	if connectionID == "" {
		return "", errors.New("bank callback with an unknown state")
	}
	encoded, err := encodeOAuthStates(kept)
	if err != nil {
		return "", err
	}
	session[oauthStatesSessionKey] = encoded
	return connectionID, s.rewriteRailsSession(w, session)
}
