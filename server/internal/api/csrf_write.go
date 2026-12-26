package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/railscompat"
	"github.com/guusli/visst/server/internal/store"
)

const (
	msgInvalidCSRFToken  = "Your session token is out of date. Reload and try again."
	maxWriteBody         = 1 << 20
	csrfTokenLength      = 32
	globalCSRFIdentifier = "!real_csrf_token"
)

// writeRequest is what a write handler gets once the request has passed
// what Api::V1::BaseController runs before every action.
type writeRequest struct {
	current *Current
	params  writeParams
	// session is the Rails session the CSRF check loaded; a handler that
	// changes it writes it again with rewriteRailsSession.
	session map[string]any
}

type writeHandler func(w http.ResponseWriter, r *http.Request, req *writeRequest)

type writeBodyKey struct{}

// writeRoute runs what Rails runs before a write action, in its order:
// verify_authenticity_token (the Origin check, then the authenticity_token
// param and the X-CSRF-Token header), then authenticate_user!. Like Rails it
// writes the _sure_session cookie again whenever the CSRF check read the
// session, which every passing check does.
//
// A request Go would not read exactly as Rails does goes to Rails untouched:
// a query string, a body that is not a JSON object (see parseWriteParams), a
// Forwarded header, a dot in the path (Rails reads it as a format) and a
// family whose time zone Rails does not know (it logs that in the database).
func (s *Server) writeRoute(next writeHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		original := r.Body
		body, err := io.ReadAll(io.LimitReader(original, maxWriteBody+1))
		if err != nil {
			internalError(w, r, fmt.Errorf("read body: %w", err))
			return
		}
		if len(body) > maxWriteBody {
			r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(body), original))
			s.answerByRails(w, r)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), writeBodyKey{}, body))
		params, ok := parseWriteParams(r, body)
		if !ok || r.Header.Get("Forwarded") != "" || strings.Contains(r.URL.Path, ".") {
			s.handWriteToRails(w, r)
			return
		}
		current, session, ok := s.checkWrite(w, r, params)
		if !ok {
			return
		}
		ctx := context.WithValue(r.Context(), currentKey{}, current)
		next(w, r.WithContext(ctx), &writeRequest{current: current, params: params, session: session})
	})
}

// jobsWriteRoute is writeRoute for writes that may enqueue jobs: without a
// Sidekiq Redis they all go to Rails.
func (s *Server) jobsWriteRoute(next writeHandler) http.Handler {
	write := s.writeRoute(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.jobs == nil {
			s.answerByRails(w, r)
			return
		}
		write.ServeHTTP(w, r)
	})
}

// checkWrite is verify_authenticity_token, then authenticate_user!. ok is
// false when the request was answered or handed to Rails. The session is
// the one the CSRF check loaded.
func (s *Server) checkWrite(w http.ResponseWriter, r *http.Request, params writeParams) (*Current, map[string]any, bool) {
	check, err := s.verifyAuthenticity(r, params)
	if errors.Is(err, errLeaveToRails) {
		s.handWriteToRails(w, r)
		return nil, nil, false
	}
	if err != nil {
		internalError(w, r, err)
		return nil, nil, false
	}
	if err := s.refreshRailsSession(w, check.session); err != nil {
		internalError(w, r, err)
		return nil, nil, false
	}
	if !check.valid {
		writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
		return nil, nil, false
	}
	current, err := s.writeCurrent(r)
	switch {
	case errors.Is(err, errLeaveToRails):
		s.handWriteToRails(w, r)
		return nil, nil, false
	case errors.Is(err, errUnauthenticated):
		s.deleteSessionTokenCookie(w, r)
		writeError(w, http.StatusUnauthorized, msgUnauthenticated)
		return nil, nil, false
	case err != nil:
		internalError(w, r, err)
		return nil, nil, false
	}
	return current, check.session, true
}

// handWriteToRails hands a write that Go has not answered or changed
// anything for to Rails, with the body as it came and without the cookies
// Go would have set.
func (s *Server) handWriteToRails(w http.ResponseWriter, r *http.Request) {
	w.Header().Del("Set-Cookie")
	if body, ok := r.Context().Value(writeBodyKey{}).([]byte); ok {
		r.Body = io.NopCloser(bytes.NewReader(body))
	}
	s.answerByRails(w, r)
}

// writeCurrent is authenticate_user! for a write. A session that has expired
// or whose user is inactive is destroyed, as Session.find_active_by_cookie
// does, and the request is unauthenticated. Rails logs a family time zone it
// does not know; Go leaves that to it.
func (s *Server) writeCurrent(r *http.Request) (*Current, error) {
	sessionID, err := s.sessionIDFromCookie(r)
	if err != nil {
		return nil, errUnauthenticated
	}
	if _, ok := railsUUID(sessionID); !ok {
		return nil, errUnauthenticated
	}
	user, err := s.queries.GetSessionUser(r.Context(), sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, errUnauthenticated
	}
	if err != nil {
		return nil, fmt.Errorf("load session: %w", err)
	}
	if !user.Active || time.Since(user.SessionUpdatedAt.Time) > sessionInactiveAfter {
		if err := s.destroyStaleSession(r.Context(), sessionID, user.ID); err != nil {
			return nil, err
		}
		return nil, errUnauthenticated
	}
	current, err := s.loadCurrent(r)
	if err != nil {
		return nil, err
	}
	if !railsKnowsTimeZone(current.Family.Timezone) {
		return nil, errLeaveToRails
	}
	return current, nil
}

// destroyStaleSession is the session_record.destroy! of
// Session.find_active_by_cookie, with the user's counter cache.
func (s *Server) destroyStaleSession(ctx context.Context, sessionID, userID string) error {
	return s.inTx(ctx, func(q *store.Queries) error {
		deleted, err := q.DeleteSession(ctx, sessionID)
		if err != nil {
			return fmt.Errorf("delete stale session: %w", err)
		}
		return decrementSessionsCount(ctx, q, userID, deleted)
	})
}

// deleteSessionTokenCookie is the cookies.delete(:session_token) of
// Authentication#find_session_by_cookie, which only answers a cookie that
// was sent.
func (s *Server) deleteSessionTokenCookie(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(sessionTokenCookie); err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionTokenCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0),
		SameSite: http.SameSiteLaxMode, Secure: s.config.SecureCookies,
	})
}

// railsKnowsTimeZone is whether Family#resolved_time_zone takes the zone
// without logging it as invalid, for the zones Go knows by Rails' names.
func railsKnowsTimeZone(timezone *string) bool {
	if timezone == nil || rubyBlank(*timezone) {
		return true
	}
	if _, ok := railsTimeZones[*timezone]; ok {
		return true
	}
	for _, iana := range railsTimeZones {
		if iana == *timezone {
			return true
		}
	}
	return false
}

// jobTimezone is Time.zone.name while Rails handles the request: the
// family's zone as it is stored, or UTC.
func jobTimezone(current *Current) string {
	if current.Family.Timezone == nil || rubyBlank(*current.Family.Timezone) {
		return "UTC"
	}
	return *current.Family.Timezone
}

// authenticityCheck is the outcome of verified_request?. session is the
// Rails session when the check read it (and so Rails writes it again), nil
// otherwise.
type authenticityCheck struct {
	valid   bool
	session map[string]any
}

// verifyAuthenticity is RequestForgeryProtection#verified_request? for a
// write, with the origin check and per-form tokens on, as in Rails 8.1: the
// Origin, when sent, must be the request's own base URL, and the
// authenticity_token param or the X-CSRF-Token header must hold the
// session's token, masked or not, global or for this form. Only a token
// that decodes to a token's length makes Rails read the session; one
// without a token gets a new one then.
func (s *Server) verifyAuthenticity(r *http.Request, params writeParams) (authenticityCheck, error) {
	if valid, err := validRequestOrigin(r); err != nil || !valid {
		return authenticityCheck{}, err
	}
	check := authenticityCheck{}
	for _, token := range requestAuthenticityTokens(r, params) {
		decoded, ok := railscompat.DecodeCSRFToken(token)
		if !ok || (len(decoded) != railscompat.CSRFTokenLength && len(decoded) != 2*railscompat.CSRFTokenLength) {
			continue
		}
		if check.session == nil {
			check.session = s.loadRailsSession(r)
		}
		real, err := realCSRFToken(check.session)
		if err != nil {
			return check, err
		}
		if railscompat.ValidCSRFToken(decoded, real, r.URL.EscapedPath(), r.Method) {
			check.valid = true
			return check, nil
		}
	}
	return check, nil
}

// validRequestOrigin is RequestForgeryProtection#valid_request_origin?. A
// "null" Origin raises InvalidAuthenticityToken, which the API answers as
// any refused token.
func validRequestOrigin(r *http.Request) (bool, error) {
	values, hasOrigin := r.Header["Origin"]
	if !hasOrigin {
		return true, nil
	}
	origin := strings.Join(values, ", ")
	if origin == "null" {
		return false, nil
	}
	base, err := railsBaseURL(r)
	if err != nil {
		return false, fmt.Errorf("%w: %w", errLeaveToRails, err)
	}
	return origin == base, nil
}

// requestAuthenticityTokens is [form_authenticity_param,
// request.x_csrf_token], keeping only non-empty strings, the only tokens
// valid_authenticity_token? looks at. Rack joins repeated headers with ", ".
func requestAuthenticityTokens(r *http.Request, params writeParams) []string {
	tokens := []string{}
	if param, ok := params.stringValue("authenticity_token"); ok && param != "" {
		tokens = append(tokens, param)
	}
	if values, ok := r.Header["X-Csrf-Token"]; ok {
		if header := strings.Join(values, ", "); header != "" {
			tokens = append(tokens, header)
		}
	}
	return tokens
}

// loadRailsSession is the cookie store's session as Rack loads it: an
// unreadable cookie is an empty session.
func (s *Server) loadRailsSession(r *http.Request) map[string]any {
	session := map[string]any{}
	cookie, err := r.Cookie(railsSessionCookie)
	if err != nil {
		return session
	}
	value, err := s.cookies.DecryptCookie(railsSessionCookie, cookie.Value)
	if err != nil {
		return session
	}
	decoder := json.NewDecoder(bytes.NewReader(value))
	decoder.UseNumber()
	if err := decoder.Decode(&session); err != nil || session == nil {
		return map[string]any{}
	}
	return session
}

// realCSRFToken is RequestForgeryProtection#real_csrf_token: the session's
// token, or a new one stored in the session. A stored token Rails cannot
// compare (not Base64, or not a token's length) makes it raise; Go leaves
// that to Rails.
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
	real, ok := railscompat.DecodeCSRFToken(token)
	if !ok || len(real) != railscompat.CSRFTokenLength {
		return nil, fmt.Errorf("session csrf token: %w", errLeaveToRails)
	}
	return real, nil
}

// rewriteRailsSession replaces the session cookie already set for this
// response with one for the changed session, as Rails writes a session an
// action changed.
func (s *Server) rewriteRailsSession(w http.ResponseWriter, session map[string]any) error {
	kept := []string{}
	for _, cookie := range w.Header().Values("Set-Cookie") {
		if !strings.HasPrefix(cookie, railsSessionCookie+"=") {
			kept = append(kept, cookie)
		}
	}
	w.Header()["Set-Cookie"] = kept
	return s.refreshRailsSession(w, session)
}

// refreshRailsSession writes a loaded session's cookie again, as Rack's
// cookie store does for every request that loaded the session: with an id,
// and without nil values.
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
