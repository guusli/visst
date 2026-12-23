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
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/guusli/visst/server/internal/railscompat"
)

const msgInvalidCSRFToken = "Your session token is out of date. Reload and try again."

const maxWriteBody = 1 << 20

// writeRoute serves a write as Api::V1::BaseController does: the CSRF check
// (verify_authenticity_token, with the Origin check) comes before signing in,
// and every response carries the Rails session cookie again, as Rails writes
// it whenever the check has loaded the session. A request whose parameters Go
// would not read exactly as Rails does goes to Rails untouched.
func (s *Server) writeRoute(next func(http.ResponseWriter, *http.Request, writeParams)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxWriteBody+1))
		if err != nil {
			internalError(w, r, fmt.Errorf("read body: %w", err))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		params, ok := parseWriteParams(r, body)
		if !ok || len(body) > maxWriteBody || r.Header.Get("Forwarded") != "" {
			s.answerByRails(w, r)
			return
		}
		session, err := s.railsSession(r)
		if err != nil {
			internalError(w, r, err)
			return
		}
		cookie, err := s.railsSessionCookie(session.values)
		if err != nil {
			internalError(w, r, err)
			return
		}
		sw := &sessionCookieWriter{ResponseWriter: w, cookie: cookie}
		verified, sessionLoaded := verifiedRequest(r, params, session.token)
		if !verified {
			if !sessionLoaded {
				sw.cookie = nil
			}
			writeError(sw, http.StatusForbidden, msgInvalidCSRFToken)
			return
		}
		current, err := s.writeCurrent(r)
		if errors.Is(err, errLeftToRails) {
			s.answerByRails(w, r)
			return
		}
		if errors.Is(err, errUnauthenticated) {
			deleteSessionTokenCookie(sw, r)
			writeError(sw, http.StatusUnauthorized, msgUnauthenticated)
			return
		}
		if err != nil {
			internalError(w, r, err)
			return
		}
		next(sw, r.WithContext(context.WithValue(r.Context(), currentKey{}, current)), params)
	})
}

// handWriteToRails hands a write that Go has started on, but not answered or
// changed anything for, to Rails, without the session cookie Go would set.
func (s *Server) handWriteToRails(w http.ResponseWriter, r *http.Request) {
	if sw, ok := w.(*sessionCookieWriter); ok {
		w = sw.ResponseWriter
	}
	s.answerByRails(w, r)
}

// writeCurrent signs in as authenticate_user! does. Rails destroys a session
// it finds expired or whose user is inactive; Go leaves those to it.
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
		return nil, errLeftToRails
	}
	return s.loadCurrent(r)
}

func deleteSessionTokenCookie(w http.ResponseWriter, r *http.Request) {
	if _, err := r.Cookie(sessionTokenCookie); err != nil {
		return
	}
	http.SetCookie(w, &http.Cookie{Name: sessionTokenCookie, Value: "", Path: "/", MaxAge: -1, Expires: time.Unix(0, 0)})
}

type railsSession struct {
	values map[string]any
	token  string
}

// railsSession is the Rails session with a CSRF token, generated and stored
// the way real_csrf_token does when the session has none.
func (s *Server) railsSession(r *http.Request) (railsSession, error) {
	values := map[string]any{}
	if cookie, err := r.Cookie(railsSessionCookie); err == nil {
		if value, err := s.cookies.DecryptCookie(railsSessionCookie, cookie.Value); err == nil {
			if err := json.Unmarshal(value, &values); err != nil || values == nil {
				values = map[string]any{}
			}
		}
	}
	token, _ := values["_csrf_token"].(string)
	if token == "" {
		generated, err := railscompat.NewSessionCSRFToken()
		if err != nil {
			return railsSession{}, err
		}
		token = generated
		values["_csrf_token"] = token
	}
	if _, ok := values["session_id"].(string); !ok {
		id, err := railscompat.NewSessionID()
		if err != nil {
			return railsSession{}, err
		}
		values["session_id"] = id
	}
	return railsSession{values: values, token: token}, nil
}

func (s *Server) railsSessionCookie(values map[string]any) (*http.Cookie, error) {
	value, err := s.cookies.EncryptCookie(railsSessionCookie, values)
	if err != nil {
		return nil, fmt.Errorf("session cookie: %w", err)
	}
	return &http.Cookie{
		Name: railsSessionCookie, Value: value, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: s.config.SecureCookies,
	}, nil
}

// sessionCookieWriter adds the session cookie to whatever Go answers.
type sessionCookieWriter struct {
	http.ResponseWriter
	cookie      *http.Cookie
	wroteHeader bool
}

func (w *sessionCookieWriter) WriteHeader(status int) {
	if !w.wroteHeader && w.cookie != nil {
		http.SetCookie(w.ResponseWriter, w.cookie)
	}
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *sessionCookieWriter) Write(data []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(data)
}

// verifiedRequest is verified_request?: the Origin, when sent, must be the
// request's own base URL, and the authenticity_token parameter or the
// X-CSRF-Token header must hold the session's token. sessionLoaded says
// whether Rails would have read the session for it, after which it writes
// the session cookie again.
func verifiedRequest(r *http.Request, params writeParams, sessionToken string) (verified, sessionLoaded bool) {
	if !validRequestOrigin(r) {
		return false, false
	}
	paramToken, _ := params.text("authenticity_token")
	for _, token := range []string{paramToken, headerValue(r, "X-CSRF-Token")} {
		valid, compared := validAuthenticityToken(token, sessionToken)
		sessionLoaded = sessionLoaded || compared
		if valid {
			return true, true
		}
	}
	return false, sessionLoaded
}

func validRequestOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	origin := strings.Join(origins, ", ")
	if origin == "null" {
		return false
	}
	base, err := railsBaseURL(r)
	return err == nil && origin == base
}

const csrfTokenLength = 32

// validAuthenticityToken is valid_authenticity_token?; compared says whether
// the session's token was read, which only a token of the right length gets.
func validAuthenticityToken(encoded, sessionToken string) (valid, compared bool) {
	if encoded == "" {
		return false, false
	}
	masked, err := decodeCSRFToken(encoded)
	if err != nil || (len(masked) != csrfTokenLength && len(masked) != 2*csrfTokenLength) {
		return false, false
	}
	real, err := decodeCSRFToken(sessionToken)
	if err != nil {
		return false, true
	}
	if len(masked) == csrfTokenLength {
		return secureCompare(masked, real), true
	}
	token := make([]byte, csrfTokenLength)
	for i := range token {
		token[i] = masked[i] ^ masked[csrfTokenLength+i]
	}
	return secureCompare(token, globalCSRFToken(real)) || secureCompare(token, real), true
}

func globalCSRFToken(real []byte) []byte {
	mac := hmac.New(sha256.New, real)
	mac.Write([]byte("!real_csrf_token"))
	return mac.Sum(nil)
}

func secureCompare(a, b []byte) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1
}

// decodeCSRFToken is Base64.urlsafe_decode64: padding is added when missing.
func decodeCSRFToken(encoded string) ([]byte, error) {
	if !strings.HasSuffix(encoded, "=") && len(encoded)%4 != 0 {
		encoded += strings.Repeat("=", 4-len(encoded)%4)
	}
	return base64.URLEncoding.Strict().DecodeString(encoded)
}

// writeParams are the top-level JSON body parameters of a write.
type writeParams map[string]json.RawMessage

var unpairedSurrogateEscape = regexp.MustCompile(`\\u[dD][89a-fA-F]`)

// parseWriteParams reads the parameters as Rails would only for a JSON object
// body and no query string; anything else (form bodies, arrays, query
// parameters, NUL bytes Postgres refuses, invalid UTF-8) is not ok.
func parseWriteParams(r *http.Request, body []byte) (writeParams, bool) {
	if r.URL.RawQuery != "" {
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
	if !utf8.Valid(body) || bytes.Contains(body, []byte(`\u0000`)) || unpairedSurrogateEscape.Match(body) {
		return nil, false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	if err := decoder.Decode(&params); err != nil || params == nil {
		return nil, false
	}
	if decoder.More() || jsonDepth(body) > maxJSONNesting {
		return nil, false
	}
	return params, true
}

// Ruby's JSON parser refuses documents nested deeper than this.
const maxJSONNesting = 100

func jsonDepth(body []byte) int {
	decoder := json.NewDecoder(bytes.NewReader(body))
	depth, deepest := 0, 0
	for {
		token, err := decoder.Token()
		if err != nil {
			return deepest
		}
		switch token {
		case json.Delim('{'), json.Delim('['):
			depth++
			deepest = max(deepest, depth)
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
	}
}

func (p writeParams) has(key string) bool {
	_, ok := p[key]
	return ok
}

func (p writeParams) isNull(key string) bool {
	raw, ok := p[key]
	return ok && string(bytes.TrimSpace(raw)) == "null"
}

// text is text_param: only a JSON string is text.
func (p writeParams) text(key string) (string, bool) {
	raw, ok := p[key]
	if !ok {
		return "", false
	}
	raw = bytes.TrimSpace(raw)
	var value string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
		return "", false
	}
	return value, true
}

// boolean is boolean_param: only true and false.
func (p writeParams) boolean(key string) (bool, bool) {
	raw, ok := p[key]
	if !ok {
		return false, false
	}
	switch string(bytes.TrimSpace(raw)) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// number is a JSON number as Ruby's JSON reads it: integral when written
// without a fraction or exponent.
func (p writeParams) number(key string) (json.Number, bool) {
	raw, ok := p[key]
	if !ok {
		return "", false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return "", false
	}
	number, ok := value.(json.Number)
	return number, ok
}

func isIntegerLiteral(number json.Number) bool {
	return !strings.ContainsAny(string(number), ".eE")
}

func writeInvalidParam(w http.ResponseWriter, name string) {
	writeError(w, http.StatusUnprocessableEntity, fmt.Sprintf(msgInvalidParam, name))
}
