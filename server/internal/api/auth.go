package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/store"
)

const (
	sessionTokenCookie   = "session_token"
	railsSessionCookie   = "_sure_session"
	sessionInactiveAfter = 30 * 24 * time.Hour
	sessionTouchInterval = time.Hour
)

// Current is what Rails keeps in Current.user and Current.family.
type Current struct {
	SessionID string
	User      store.GetSessionUserRow
	Family    store.GetFamilyRow
	Location  *time.Location
}

type currentKey struct{}

func currentFrom(ctx context.Context) *Current {
	return ctx.Value(currentKey{}).(*Current)
}

// authenticated finds the session the way Authentication#find_session_by_cookie
// does. Rails still destroys expired sessions; Go only refuses them.
func (s *Server) authenticated(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current, err := s.loadCurrent(r)
		if errors.Is(err, errUnauthenticated) {
			writeError(w, http.StatusUnauthorized, msgUnauthenticated)
			return
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), currentKey{}, current)))
	})
}

var errUnauthenticated = errors.New("unauthenticated")

func (s *Server) loadCurrent(r *http.Request) (*Current, error) {
	sessionID, err := s.sessionIDFromCookie(r)
	if err != nil {
		return nil, errUnauthenticated
	}
	ctx := r.Context()
	user, err := s.queries.GetSessionUser(ctx, sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errUnauthenticated
	}
	if err != nil {
		return nil, fmt.Errorf("load session: %w", err)
	}
	updatedAt := user.SessionUpdatedAt.Time
	if !user.Active || time.Since(updatedAt) > sessionInactiveAfter {
		return nil, errUnauthenticated
	}
	if time.Since(updatedAt) > sessionTouchInterval {
		if err := s.queries.TouchSession(ctx, sessionID); err != nil {
			return nil, fmt.Errorf("touch session: %w", err)
		}
	}
	if err := s.decryptUser(&user); err != nil {
		return nil, err
	}
	family, err := s.queries.GetFamily(ctx, user.FamilyID)
	if err != nil {
		return nil, fmt.Errorf("load family: %w", err)
	}
	return &Current{SessionID: sessionID, User: user, Family: family, Location: familyLocation(family.Timezone)}, nil
}

func (s *Server) sessionIDFromCookie(r *http.Request) (string, error) {
	cookie, err := r.Cookie(sessionTokenCookie)
	if err != nil {
		return "", err
	}
	value, err := s.cookies.VerifySigned(sessionTokenCookie, cookie.Value)
	if err != nil {
		return "", err
	}
	var id string
	if err := json.Unmarshal(value, &id); err != nil {
		return "", fmt.Errorf("session token: %w", err)
	}
	return id, nil
}

func (s *Server) decryptUser(user *store.GetSessionUserRow) error {
	for _, field := range []**string{&user.Email, &user.UnconfirmedEmail, &user.FirstName, &user.LastName} {
		if *field == nil {
			continue
		}
		plain, err := s.decryptor.Decrypt(**field)
		if err != nil {
			return fmt.Errorf("decrypt user %s: %w", user.ID, err)
		}
		*field = &plain
	}
	return nil
}
