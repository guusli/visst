package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/guusli/visst/server/internal/railscompat"
)

const msgInvalidCSRFToken = "Your session token is out of date. Reload and try again."

const csrfTokenBytes = 32

// writeParams is the JSON body of a write, as Rails' params see it.
type writeParams map[string]json.RawMessage

type writeParamsKey struct{}

func paramsFrom(ctx context.Context) writeParams {
	params, _ := ctx.Value(writeParamsKey{}).(writeParams)
	return params
}

// writeRoute runs what Api::V1::BaseController runs before a write action:
// verify_authenticity_token (Origin, then the authenticity_token param and
// the X-CSRF-Token header), then authenticate_user!. Like Rails it sends the
// _sure_session cookie again whenever the check read the session. Requests
// whose params Go does not read as Rails does go to Rails untouched.
func (s *Server) writeRoute(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			internalError(w, r, fmt.Errorf("read body: %w", err))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		params, ok := parseWriteParams(r, body)
		if !ok {
			s.writeToRails(w, r)
			return
		}
		check, err := s.verifyAuthenticity(r, params)
		if errors.Is(err, errLeaveToRails) {
			s.writeToRails(w, r)
			return
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		if !check.valid {
			if err := s.refreshRailsSession(w, check.session); err != nil {
				internalError(w, r, err)
				return
			}
			writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
			return
		}
		current, err := s.loadCurrent(r)
		if errors.Is(err, errUnauthenticated) {
			if leave, err := s.sessionNeedsRails(r); err != nil || leave {
				s.handleLeave(w, r, err)
				return
			}
		} else if err != nil {
			internalError(w, r, err)
			return
		}
		if err := s.refreshRailsSession(w, check.session); err != nil {
			internalError(w, r, err)
			return
		}
		if current == nil {
			deleteSessionTokenCookie(w, r)
			writeError(w, http.StatusUnauthorized, msgUnauthenticated)
			return
		}
		ctx := context.WithValue(r.Context(), currentKey{}, current)
		next(w, r.WithContext(context.WithValue(ctx, writeParamsKey{}, params)))
	})
}

// writeToRails hands a write to Rails before Go has written anything, with
// the body as it came.
func (s *Server) writeToRails(w http.ResponseWriter, r *http.Request) {
	if s.rails == nil {
		internalError(w, r, errLeaveToRails)
		return
	}
	w.Header().Del("Set-Cookie")
	s.rails.ServeHTTP(w, r)
}

func (s *Server) handleLeave(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		internalError(w, r, err)
		return
	}
	s.writeToRails(w, r)
}

// parseWriteParams reads a JSON object body. A query string, a body of
// another type and JSON that is not an object are left to Rails.
func parseWriteParams(r *http.Request, body []byte) (writeParams, bool) {
	if r.URL.RawQuery != "" || r.Header.Get("Forwarded") != "" {
		return nil, false
	}
	params := writeParams{}
	if len(body) == 0 {
		return params, true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&params); err != nil || params == nil || decoder.More() {
		return nil, false
	}
	return params, true
}

type authenticityCheck struct {
	valid bool
	// session is the Rails session when the check read it, nil otherwise.
	session map[string]any
}

// verifyAuthenticity is RequestForgeryProtection#verified_request? for a
// write, with per-form tokens and the origin check on, as in Rails 8.1.
func (s *Server) verifyAuthenticity(r *http.Request, params writeParams) (authenticityCheck, error) {
	origin, hasOrigin := r.Header["Origin"]
	if hasOrigin {
		joined := strings.Join(origin, ", ")
		if joined == "null" {
			return authenticityCheck{}, nil
		}
		base, err := railsBaseURL(r)
		if err != nil {
			return authenticityCheck{}, errLeaveToRails
		}
		if joined != base {
			return authenticityCheck{}, nil
		}
	}
	check := authenticityCheck{}
	for _, token := range requestAuthenticityTokens(r, params) {
		masked, ok := decodeCSRFToken(token)
		if !ok || (len(masked) != csrfTokenBytes && len(masked) != 2*csrfTokenBytes) {
			continue
		}
		if check.session == nil {
			check.session = s.loadRailsSession(r)
		}
		real, err := realCSRFToken(check.session)
		if err != nil {
			return authenticityCheck{}, err
		}
		if validCSRFToken(masked, real, r) {
			check.valid = true
			return check, nil
		}
	}
	return check, nil
}

// [form_authenticity_param, request.x_csrf_token], keeping only strings.
func requestAuthenticityTokens(r *http.Request, params writeParams) []string {
	tokens := []string{}
	var param string
	if raw, ok := params["authenticity_token"]; ok && json.Unmarshal(raw, &param) == nil && param != "" {
		tokens = append(tokens, param)
	}
	if values, ok := r.Header["X-Csrf-Token"]; ok {
		if header := strings.Join(values, ", "); header != "" {
			tokens = append(tokens, header)
		}
	}
	return tokens
}

// decodeCSRFToken is Base64.urlsafe_decode64.
func decodeCSRFToken(token string) ([]byte, bool) {
	if !strings.HasSuffix(token, "=") && len(token)%4 != 0 {
		token += strings.Repeat("=", 4-len(token)%4)
	}
	token = strings.NewReplacer("-", "+", "_", "/").Replace(token)
	decoded, err := base64.StdEncoding.Strict().DecodeString(token)
	return decoded, err == nil
}

func validCSRFToken(masked, real []byte, r *http.Request) bool {
	if len(masked) == csrfTokenBytes {
		return subtle.ConstantTimeCompare(masked, real) == 1
	}
	token := make([]byte, csrfTokenBytes)
	for i := range csrfTokenBytes {
		token[i] = masked[i] ^ masked[csrfTokenBytes+i]
	}
	perForm := strings.TrimSuffix(r.URL.Path, "/") + "#" + strings.ToLower(r.Method)
	return subtle.ConstantTimeCompare(token, csrfHMAC(real, "!real_csrf_token")) == 1 ||
		subtle.ConstantTimeCompare(token, real) == 1 ||
		subtle.ConstantTimeCompare(token, csrfHMAC(real, perForm)) == 1
}

func csrfHMAC(real []byte, identifier string) []byte {
	mac := hmac.New(sha256.New, real)
	mac.Write([]byte(identifier))
	return mac.Sum(nil)
}

// loadRailsSession is the cookie store's session as Rack loads it: an
// unreadable cookie is an empty session, and every loaded session gets an id.
func (s *Server) loadRailsSession(r *http.Request) map[string]any {
	session := map[string]any{}
	if cookie, err := r.Cookie(railsSessionCookie); err == nil {
		if value, err := s.cookies.DecryptCookie(railsSessionCookie, cookie.Value); err == nil {
			if err := json.Unmarshal(value, &session); err != nil || session == nil {
				session = map[string]any{}
			}
		}
	}
	return session
}

// realCSRFToken is RequestForgeryProtection#real_csrf_token: the session's
// token, or a new one stored in the session.
func realCSRFToken(session map[string]any) ([]byte, error) {
	token, _ := session["_csrf_token"].(string)
	if token == "" {
		generated, err := railscompat.NewSessionCSRFToken()
		if err != nil {
			return nil, err
		}
		session["_csrf_token"] = generated
		token = generated
	}
	real, ok := decodeCSRFToken(token)
	if !ok {
		return nil, fmt.Errorf("session csrf token: %w", errLeaveToRails)
	}
	return real, nil
}

// refreshRailsSession writes the session cookie again, as Rack does for a
// session that was loaded.
func (s *Server) refreshRailsSession(w http.ResponseWriter, session map[string]any) error {
	if session == nil {
		return nil
	}
	if _, ok := session["session_id"].(string); !ok {
		id, err := railscompat.NewSessionID()
		if err != nil {
			return err
		}
		session["session_id"] = id
	}
	for key, value := range session {
		if value == nil {
			delete(session, key)
		}
	}
	value, err := s.cookies.EncryptCookie(railsSessionCookie, session)
	if err != nil {
		return fmt.Errorf("encrypt session cookie: %w", err)
	}
	http.SetCookie(w, &http.Cookie{
		Name: railsSessionCookie, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.config.SecureCookies,
	})
	return nil
}

// sessionNeedsRails: Rails destroys a session row it refuses (expired or
// inactive user); Go leaves that to Rails.
func (s *Server) sessionNeedsRails(r *http.Request) (bool, error) {
	raw, err := s.sessionIDFromCookie(r)
	if err != nil {
		return false, nil
	}
	id, ok := railsUUID(raw)
	if !ok {
		return false, nil
	}
	exists, err := s.queries.SessionExists(r.Context(), id)
	if err != nil {
		return false, fmt.Errorf("find session: %w", err)
	}
	return exists, nil
}

// cookies.delete(:session_token), which only answers a cookie that was sent.
func deleteSessionTokenCookie(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(sessionTokenCookie); err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionTokenCookie, Value: "", Path: "/", MaxAge: -1,
		Expires: time.Unix(0, 0), SameSite: http.SameSiteLaxMode,
	})
}
