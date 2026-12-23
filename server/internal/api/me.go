package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/guusli/visst/server/internal/railscompat"
)

type meResponse struct {
	ID               string     `json:"id"`
	Name             string     `json:"name"`
	FirstName        *string    `json:"first_name"`
	LastName         *string    `json:"last_name"`
	Email            *string    `json:"email"`
	UnconfirmedEmail *string    `json:"unconfirmed_email"`
	PictureURL       *string    `json:"picture_url"`
	Role             string     `json:"role"`
	DefaultPeriod    string     `json:"default_period"`
	Theme            string     `json:"theme"`
	AIEnabled        bool       `json:"ai_enabled"`
	ManagesServer    bool       `json:"manages_server"`
	Family           familyJSON `json:"family"`
	CSRFToken        string     `json:"csrf_token"`
}

type familyJSON struct {
	ID       string  `json:"id"`
	Name     *string `json:"name"`
	Currency *string `json:"currency"`
}

var errPictureNotPorted = errors.New("picture_url needs Active Storage variant URLs, not ported in the spike")

func (s *Server) getMe(w http.ResponseWriter, r *http.Request) {
	current := currentFrom(r.Context())
	user := current.User

	hasPicture, err := s.queries.HasProfileImage(r.Context(), user.ID)
	if err != nil {
		internalError(w, r, err)
		return
	}
	if hasPicture && s.rails != nil {
		s.rails.ServeHTTP(w, r)
		return
	}
	if hasPicture {
		internalError(w, r, errPictureNotPorted)
		return
	}
	managesServer, err := s.managesServer(r, user.Role)
	if err != nil {
		internalError(w, r, err)
		return
	}
	csrfToken, err := s.csrfToken(w, r)
	if err != nil {
		internalError(w, r, err)
		return
	}

	theme := "system"
	if user.Theme != nil && *user.Theme != "" {
		theme = *user.Theme
	}
	writeJSON(w, http.StatusOK, meResponse{
		ID:               user.ID,
		Name:             displayName(user.FirstName, user.LastName, user.Email),
		FirstName:        user.FirstName,
		LastName:         user.LastName,
		Email:            user.Email,
		UnconfirmedEmail: presence(user.UnconfirmedEmail),
		Role:             user.Role,
		DefaultPeriod:    user.DefaultPeriod,
		Theme:            theme,
		AIEnabled:        user.AiEnabled,
		ManagesServer:    managesServer,
		Family:           familyJSON{ID: current.Family.ID, Name: current.Family.Name, Currency: current.Family.Currency},
		CSRFToken:        csrfToken,
	})
}

// User#manages_instance_settings?
func (s *Server) managesServer(r *http.Request, role string) (bool, error) {
	if role == "super_admin" {
		return true, nil
	}
	if role != "admin" || !s.config.SelfHosted {
		return false, nil
	}
	count, err := s.queries.CountFamiliesUpToTwo(r.Context())
	if err != nil {
		return false, fmt.Errorf("count families: %w", err)
	}
	return count == 1, nil
}

// csrfToken is form_authenticity_token: it reads the token from the Rails
// session cookie, and starts a session the way Rails would when there is none.
func (s *Server) csrfToken(w http.ResponseWriter, r *http.Request) (string, error) {
	session := map[string]any{}
	if cookie, err := r.Cookie(railsSessionCookie); err == nil {
		if value, err := s.cookies.DecryptCookie(railsSessionCookie, cookie.Value); err == nil {
			if err := json.Unmarshal(value, &session); err != nil || session == nil {
				session = map[string]any{}
			}
		}
	}
	token, _ := session["_csrf_token"].(string)
	if token == "" {
		var err error
		if token, err = s.startRailsSession(w, session); err != nil {
			return "", err
		}
	}
	return railscompat.MaskedCSRFToken(token)
}

func (s *Server) startRailsSession(w http.ResponseWriter, session map[string]any) (string, error) {
	token, err := railscompat.NewSessionCSRFToken()
	if err != nil {
		return "", err
	}
	if _, ok := session["session_id"].(string); !ok {
		id, err := railscompat.NewSessionID()
		if err != nil {
			return "", err
		}
		session["session_id"] = id
	}
	session["_csrf_token"] = token
	value, err := s.cookies.EncryptCookie(railsSessionCookie, session)
	if err != nil {
		return "", err
	}
	http.SetCookie(w, &http.Cookie{
		Name: railsSessionCookie, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.config.SecureCookies,
	})
	return token, nil
}

// User#display_name
func displayName(first, last, email *string) string {
	parts := []string{}
	for _, p := range []*string{first, last} {
		if p != nil {
			parts = append(parts, *p)
		}
	}
	if name := strings.Join(parts, " "); !rubyBlank(name) {
		return name
	}
	if email != nil {
		return *email
	}
	return ""
}

func presence(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}
