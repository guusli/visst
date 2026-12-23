package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/guusli/visst/server/internal/railscompat"
)

const (
	msgInvalidCSRFToken  = "Your session token is out of date. Reload and try again."
	csrfTokenLength      = 32
	globalCSRFIdentifier = "!real_csrf_token"
)

// csrfCheck is ActionController::RequestForgeryProtection#verify_authenticity_token
// as Api::V1::BaseController runs it on a write: the Origin header must be
// the request's base URL when given, and the form's authenticity_token or the
// X-CSRF-Token header must hold the session's token (masked, global or per
// form). It answers 403 itself and returns false when the request is refused.
//
// Like Rails, it writes the _sure_session cookie again once it has read the
// session's token, with a new token when the session had none.
func (s *Server) csrfCheck(w http.ResponseWriter, r *http.Request, formToken any) (bool, error) {
	origin, hasOrigin := r.Header["Origin"]
	if hasOrigin {
		baseURL, err := railsBaseURL(r)
		if err != nil {
			return false, err
		}
		if strings.Join(origin, ", ") != baseURL {
			writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
			return false, nil
		}
	}
	session := &csrfSession{server: s, request: r}
	tokens := []any{formToken}
	if header, ok := r.Header["X-Csrf-Token"]; ok {
		tokens = append(tokens, strings.Join(header, ", "))
	}
	for _, token := range tokens {
		valid, err := session.validToken(token)
		if err != nil {
			return false, err
		}
		if valid {
			return true, session.commit(w)
		}
	}
	if err := session.commit(w); err != nil {
		return false, err
	}
	writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
	return false, nil
}

// csrfSession is the Rails cookie session, read when a token has to be
// compared with its _csrf_token.
type csrfSession struct {
	server  *Server
	request *http.Request
	loaded  bool
	raw     json.RawMessage
	values  map[string]any
	changed bool
	real    []byte
}

func (c *csrfSession) validToken(token any) (bool, error) {
	encoded, ok := token.(string)
	if !ok || encoded == "" {
		return false, nil
	}
	masked, ok := rubyURLSafeDecode(encoded)
	if !ok {
		return false, nil
	}
	switch len(masked) {
	case csrfTokenLength:
		real, err := c.realToken()
		if err != nil {
			return false, err
		}
		return secureCompare(masked, real), nil
	case 2 * csrfTokenLength:
		unmasked := make([]byte, csrfTokenLength)
		for i := range csrfTokenLength {
			unmasked[i] = masked[i] ^ masked[csrfTokenLength+i]
		}
		real, err := c.realToken()
		if err != nil {
			return false, err
		}
		perForm := strings.TrimSuffix(c.request.URL.Path, "/") + "#" + strings.ToLower(c.request.Method)
		return secureCompare(unmasked, csrfHMAC(real, globalCSRFIdentifier)) ||
			secureCompare(unmasked, real) ||
			secureCompare(unmasked, csrfHMAC(real, perForm)), nil
	default:
		return false, nil
	}
}

// realToken is real_csrf_token: the session's token, or a new one stored in
// the session.
func (c *csrfSession) realToken() ([]byte, error) {
	if c.real != nil {
		return c.real, nil
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	token, _ := c.values["_csrf_token"].(string)
	if token == "" {
		generated, err := railscompat.NewSessionCSRFToken()
		if err != nil {
			return nil, err
		}
		token = generated
		c.values["_csrf_token"] = token
		c.changed = true
	}
	real, ok := rubyURLSafeDecode(token)
	if !ok {
		return nil, fmt.Errorf("session csrf token is not base64")
	}
	c.real = real
	return real, nil
}

func (c *csrfSession) load() error {
	c.loaded = true
	c.values = map[string]any{}
	if cookie, err := c.request.Cookie(railsSessionCookie); err == nil {
		if value, err := c.server.cookies.DecryptCookie(railsSessionCookie, cookie.Value); err == nil {
			if err := json.Unmarshal(value, &c.values); err == nil && c.values != nil {
				c.raw = value
			} else {
				c.values = map[string]any{}
			}
		}
	}
	if _, ok := c.values["session_id"].(string); !ok {
		id, err := railscompat.NewSessionID()
		if err != nil {
			return err
		}
		c.values["session_id"] = id
		c.changed = true
	}
	return nil
}

// commit writes the session cookie, as Rails does once the request stored
// the CSRF token in the session.
func (c *csrfSession) commit(w http.ResponseWriter) error {
	if !c.loaded {
		return nil
	}
	var value any = c.raw
	if c.changed || c.raw == nil {
		value = c.values
	}
	encrypted, err := c.server.cookies.EncryptCookie(railsSessionCookie, value)
	if err != nil {
		return fmt.Errorf("encrypt session cookie: %w", err)
	}
	http.SetCookie(w, &http.Cookie{
		Name: railsSessionCookie, Value: encrypted, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: c.server.config.SecureCookies,
	})
	return nil
}

func csrfHMAC(key []byte, identifier string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(identifier))
	return mac.Sum(nil)
}

// ActiveSupport::SecurityUtils.fixed_length_secure_compare, which only
// compares tokens of the same length here.
func secureCompare(a, b []byte) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare(a, b) == 1
}

// rubyURLSafeDecode is Base64.urlsafe_decode64: padding is optional, and the
// standard alphabet's + and / are accepted too.
func rubyURLSafeDecode(s string) ([]byte, bool) {
	if !strings.HasSuffix(s, "=") && len(s)%4 != 0 {
		s += strings.Repeat("=", 4-len(s)%4)
	}
	s = strings.NewReplacer("-", "+", "_", "/").Replace(s)
	decoded, err := base64.StdEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, false
	}
	return decoded, true
}
