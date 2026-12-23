package railscompat

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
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
