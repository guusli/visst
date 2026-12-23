package railscompat

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
)

const csrfTokenLength = 32

// MaskedCSRFToken gives what form_authenticity_token returns: the global
// token derived from the session's _csrf_token, masked with a one-time pad.
func MaskedCSRFToken(sessionToken string) (string, error) {
	real, err := base64.URLEncoding.DecodeString(sessionToken)
	if err != nil {
		if real, err = base64.RawURLEncoding.DecodeString(sessionToken); err != nil {
			return "", fmt.Errorf("decode session csrf token: %w", err)
		}
	}
	mac := hmac.New(sha256.New, real)
	mac.Write([]byte("!real_csrf_token"))
	global := mac.Sum(nil)

	pad := make([]byte, csrfTokenLength)
	if _, err := rand.Read(pad); err != nil {
		return "", fmt.Errorf("csrf pad: %w", err)
	}
	masked := make([]byte, 0, 2*csrfTokenLength)
	masked = append(masked, pad...)
	for i := range csrfTokenLength {
		masked = append(masked, pad[i]^global[i])
	}
	return base64.RawURLEncoding.EncodeToString(masked), nil
}

// NewSessionCSRFToken is what Rails stores in the session when it has none.
func NewSessionCSRFToken() (string, error) {
	raw := make([]byte, csrfTokenLength)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("csrf token: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

// NewSessionID is the id Rack gives a new cookie session.
func NewSessionID() (string, error) {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("session id: %w", err)
	}
	return hex.EncodeToString(raw), nil
}

// ValidCSRFToken is RequestForgeryProtection#valid_authenticity_token?
// for a session whose _csrf_token is sessionToken: an unmasked token, or a
// masked one that unmasks to the global token, the real token or the
// per-form token of this path and method.
func ValidCSRFToken(sessionToken, encodedToken, path, method string) bool {
	if sessionToken == "" || encodedToken == "" {
		return false
	}
	real, err := urlsafeDecode64(sessionToken)
	if err != nil {
		return false
	}
	token, err := urlsafeDecode64(encodedToken)
	if err != nil {
		return false
	}
	switch len(token) {
	case csrfTokenLength:
		return hmac.Equal(token, real)
	case 2 * csrfTokenLength:
		unmasked := make([]byte, csrfTokenLength)
		for i := range csrfTokenLength {
			unmasked[i] = token[i] ^ token[csrfTokenLength+i]
		}
		perForm := strings.TrimSuffix(path, "/") + "#" + strings.ToLower(method)
		return hmac.Equal(unmasked, csrfHMAC(real, "!real_csrf_token")) ||
			hmac.Equal(unmasked, real) ||
			hmac.Equal(unmasked, csrfHMAC(real, perForm))
	default:
		return false
	}
}

func csrfHMAC(key []byte, identifier string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(identifier))
	return mac.Sum(nil)
}

// urlsafeDecode64 is Base64.urlsafe_decode64: padding is optional, but
// anything else outside the URL-safe alphabet is refused.
func urlsafeDecode64(s string) ([]byte, error) {
	if !strings.HasSuffix(s, "=") && len(s)%4 != 0 {
		s += strings.Repeat("=", 4-len(s)%4)
	}
	decoded, err := base64.URLEncoding.Strict().DecodeString(s)
	if err != nil {
		return nil, fmt.Errorf("decode csrf token: %w", err)
	}
	return decoded, nil
}

// CSRFTokenReadsSession is whether checking this token makes Rails read
// the session: only a token that decodes to the length of a token, masked
// or not, is compared with the session's.
func CSRFTokenReadsSession(encodedToken string) bool {
	if encodedToken == "" {
		return false
	}
	token, err := urlsafeDecode64(encodedToken)
	return err == nil && (len(token) == csrfTokenLength || len(token) == 2*csrfTokenLength)
}
