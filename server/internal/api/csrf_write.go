package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/railscompat"
)

const (
	msgInvalidCSRFToken = "Your session token is out of date. Reload and try again."
	maxWriteBody        = 1 << 20
)

// writeRequest is what a write handler gets once the request has passed
// the checks Api::V1::BaseController runs before every action.
type writeRequest struct {
	current *Current
	params  jsonParams
	body    []byte
}

type writeHandler func(w http.ResponseWriter, r *http.Request, req *writeRequest)

// writeRoute runs what Rails runs before a write action, in its order:
// verify_authenticity_token (with the Origin check), then
// authenticate_user!. Like Rails it writes the session cookie again
// whenever the CSRF check read the session, which every passing check does.
//
// Requests whose parameters Go does not read as Rails would (a query
// string, a body that is not a JSON object) go to Rails untouched.
func (s *Server) writeRoute(next writeHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, params, ok := s.readWriteParams(w, r)
		if !ok {
			return
		}
		check, err := s.verifyCSRF(r, params)
		if errors.Is(err, errLeaveToRails) {
			s.handToRails(w, r, body)
			return
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		if check.sessionRead {
			if err := s.refreshRailsSession(w, check.session); err != nil {
				internalError(w, r, err)
				return
			}
		}
		if !check.verified {
			writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
			return
		}
		current, ok := s.authenticateWrite(w, r, body)
		if !ok {
			return
		}
		ctx := context.WithValue(r.Context(), currentKey{}, current)
		next(w, r.WithContext(ctx), &writeRequest{current: current, params: params, body: body})
	})
}

// readWriteParams reads the JSON body as Rails' params. ok is false when
// the request was handed to Rails or refused.
func (s *Server) readWriteParams(w http.ResponseWriter, r *http.Request) ([]byte, jsonParams, bool) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWriteBody+1))
	if err != nil {
		internalError(w, r, fmt.Errorf("read body: %w", err))
		return nil, nil, false
	}
	params, parsed := parseJSONParams(r, body)
	if !parsed || len(body) > maxWriteBody || r.URL.RawQuery != "" {
		s.handToRails(w, r, body)
		return nil, nil, false
	}
	return body, params, true
}

// parseJSONParams reads a body Rails would parse into params the same way.
func parseJSONParams(r *http.Request, body []byte) (jsonParams, bool) {
	if len(bytes.TrimSpace(body)) == 0 {
		return jsonParams{}, true
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	var params map[string]any
	if err := decoder.Decode(&params); err != nil || params == nil {
		return nil, false
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, false
	}
	return params, true
}

// handToRails passes a request on to Rails as it came, without the session
// cookie Go may have set already.
func (s *Server) handToRails(w http.ResponseWriter, r *http.Request, body []byte) {
	w.Header().Del("Set-Cookie")
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	s.answerByRails(w, r)
}

// csrfCheck is the outcome of verified_request?. sessionRead says whether
// Rails loaded the session for it, and so writes the session cookie again.
type csrfCheck struct {
	session     map[string]any
	verified    bool
	sessionRead bool
}

// verifyCSRF is verified_request? for a write: the Origin, when sent, must
// be the request's own base URL, and the authenticity_token parameter or
// the X-CSRF-Token header must match the session's token. A session
// without a token gets a new one once a token is compared with it.
func (s *Server) verifyCSRF(r *http.Request, params jsonParams) (csrfCheck, error) {
	check := csrfCheck{session: s.railsSession(r)}
	if origin, hasOrigin := r.Header["Origin"]; hasOrigin {
		if len(origin) != 1 || origin[0] == "null" {
			return check, nil
		}
		baseURL, err := railsBaseURL(r)
		if err != nil {
			return check, fmt.Errorf("%w: %w", errLeaveToRails, err)
		}
		if origin[0] != baseURL {
			return check, nil
		}
	}
	for _, token := range []any{params["authenticity_token"], r.Header.Get("X-CSRF-Token")} {
		encoded, isString := token.(string)
		if !isString || !railscompat.CSRFTokenReadsSession(encoded) {
			continue
		}
		sessionToken, err := s.sessionCSRFToken(check.session)
		if err != nil {
			return check, err
		}
		check.sessionRead = true
		if railscompat.ValidCSRFToken(sessionToken, encoded, r.URL.EscapedPath(), r.Method) {
			check.verified = true
			return check, nil
		}
	}
	return check, nil
}

// sessionCSRFToken is real_csrf_token: the session's, or a new one stored
// in it.
func (s *Server) sessionCSRFToken(session map[string]any) (string, error) {
	if token, ok := session["_csrf_token"].(string); ok && token != "" {
		return token, nil
	}
	token, err := railscompat.NewSessionCSRFToken()
	if err != nil {
		return "", err
	}
	session["_csrf_token"] = token
	return token, nil
}

// railsSession is the decrypted Rails session cookie, empty when there is
// none or it does not decrypt, as Rails starts a new one then.
func (s *Server) railsSession(r *http.Request) map[string]any {
	session := map[string]any{}
	cookie, err := r.Cookie(railsSessionCookie)
	if err != nil {
		return session
	}
	value, err := s.cookies.DecryptCookie(railsSessionCookie, cookie.Value)
	if err != nil {
		return session
	}
	if err := json.Unmarshal(value, &session); err != nil || session == nil {
		return map[string]any{}
	}
	return session
}

// refreshRailsSession writes the session cookie again, as Rails' cookie
// store does for every request that loaded the session.
func (s *Server) refreshRailsSession(w http.ResponseWriter, session map[string]any) error {
	if _, ok := session["session_id"].(string); !ok {
		id, err := railscompat.NewSessionID()
		if err != nil {
			return err
		}
		session["session_id"] = id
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

// authenticateWrite is authenticate_user! for a write. A session Rails
// would destroy (expired, or of an inactive user) goes to Rails, and so
// does a family whose time zone Go cannot name as Rails does.
func (s *Server) authenticateWrite(w http.ResponseWriter, r *http.Request, body []byte) (*Current, bool) {
	current, err := s.loadCurrent(r)
	if errors.Is(err, errUnauthenticated) {
		s.refuseUnauthenticatedWrite(w, r, body)
		return nil, false
	}
	if err != nil {
		internalError(w, r, err)
		return nil, false
	}
	if !railsKnowsTimeZone(current.Family.Timezone) {
		s.handToRails(w, r, body)
		return nil, false
	}
	return current, true
}

func (s *Server) refuseUnauthenticatedWrite(w http.ResponseWriter, r *http.Request, body []byte) {
	if sessionID, err := s.sessionIDFromCookie(r); err == nil {
		_, err := s.queries.GetSessionUser(r.Context(), sessionID)
		if err == nil {
			s.handToRails(w, r, body)
			return
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			internalError(w, r, fmt.Errorf("load session: %w", err))
			return
		}
	}
	if _, err := r.Cookie(sessionTokenCookie); err == nil {
		http.SetCookie(w, &http.Cookie{
			Name: sessionTokenCookie, Path: "/", MaxAge: -1, Expires: time.Unix(0, 0),
			SameSite: http.SameSiteLaxMode,
		})
	}
	writeError(w, http.StatusUnauthorized, msgUnauthenticated)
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
