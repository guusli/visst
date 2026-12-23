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
	global := csrfHMAC(real, "!real_csrf_token")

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

// CSRFTokenLength is AUTHENTICITY_TOKEN_LENGTH: a token's bytes, unmasked.
const CSRFTokenLength = csrfTokenLength

// DecodeCSRFToken is Base64.urlsafe_decode64, as decode_csrf_token uses it:
// padding is optional, and the standard alphabet's + and / are taken too,
// since Ruby translates - and _ to them before a strict decode.
func DecodeCSRFToken(encoded string) ([]byte, bool) {
	if !strings.HasSuffix(encoded, "=") && len(encoded)%4 != 0 {
		encoded += strings.Repeat("=", 4-len(encoded)%4)
	}
	encoded = strings.NewReplacer("-", "+", "_", "/").Replace(encoded)
	decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
	return decoded, err == nil
}

// ValidCSRFToken is the comparison of
// RequestForgeryProtection#valid_authenticity_token? for a decoded token
// and the session's real token: an unmasked token against the real one, a
// masked one against the global, the real and the per-form token of this
// path (without a trailing slash) and method.
func ValidCSRFToken(token, real []byte, path, method string) bool {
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
