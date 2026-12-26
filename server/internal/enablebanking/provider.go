package enablebanking

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// ErrUnreadableKey is a stored key Go does not read as OpenSSL would; the
// caller leaves the request to Rails.
var ErrUnreadableKey = errors.New("private key not read by Go as OpenSSL reads it")

// ParsePrivateKey reads a connection's client_certificate as
// OpenSSL::PKey::RSA.new does, for the forms Go reads alike: one
// unencrypted PEM RSA private key, PKCS #1 or PKCS #8. Anything else is
// ErrUnreadableKey, also when OpenSSL would refuse it, since the message
// Rails shows then is OpenSSL's.
func ParsePrivateKey(text string) (*rsa.PrivateKey, error) {
	block, rest := pem.Decode([]byte(text))
	if block == nil || len(block.Headers) > 0 || bytes.Contains(rest, []byte("-----BEGIN")) {
		return nil, ErrUnreadableKey
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, ErrUnreadableKey
		}
		return key, nil
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, ErrUnreadableKey
		}
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, ErrUnreadableKey
		}
		return key, nil
	}
	return nil, ErrUnreadableKey
}

// Provider is Provider::EnableBanking for one connection's credentials.
type Provider struct {
	client        *Client
	applicationID string
	key           *rsa.PrivateKey
}

func (c *Client) Provider(applicationID string, key *rsa.PrivateKey) *Provider {
	return &Provider{client: c, applicationID: applicationID, key: key}
}

// jwt is generate_jwt: RS256 with the application id as kid, valid for an
// hour.
func (p *Provider) jwt(now time.Time) (string, error) {
	header, err := marshalOrdered([][2]any{{"typ", "JWT"}, {"alg", "RS256"}, {"kid", p.applicationID}})
	if err != nil {
		return "", err
	}
	issued := now.Unix()
	claims, err := marshalOrdered([][2]any{
		{"iss", "enablebanking.com"}, {"aud", "api.enablebanking.com"}, {"iat", issued}, {"exp", issued + 3600},
	})
	if err != nil {
		return "", err
	}
	encode := base64.RawURLEncoding.EncodeToString
	signingInput := encode(header) + "." + encode(claims)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, p.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign enable banking jwt: %w", err)
	}
	return signingInput + "." + encode(signature), nil
}

// marshalOrdered writes a JSON object with its keys in the given order and
// without escaping HTML characters, as Ruby's JSON.generate does.
func marshalOrdered(pairs [][2]any) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, pair := range pairs {
		if i > 0 {
			buf.WriteByte(',')
		}
		for j, part := range pair {
			if j == 1 {
				buf.WriteByte(':')
			}
			if err := writeJSON(&buf, part); err != nil {
				return nil, err
			}
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func writeJSON(buf *bytes.Buffer, value any) error {
	if raw, ok := value.(json.RawMessage); ok {
		buf.Write(raw)
		return nil
	}
	encoder := json.NewEncoder(buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return fmt.Errorf("encode json: %w", err)
	}
	buf.Truncate(buf.Len() - 1)
	return nil
}

// ASPSPs is get_aspsps: GET /aspsps?country=.
func (p *Provider) ASPSPs(ctx context.Context, country string) (any, error) {
	return p.do(ctx, "GET", "/aspsps", url.Values{"country": {country}}, nil)
}

// DeleteSession is delete_session: DELETE /sessions/{id}, the id as it is.
func (p *Provider) DeleteSession(ctx context.Context, sessionID string) error {
	_, err := p.do(ctx, "DELETE", "/sessions/"+sessionID, nil, nil)
	return err
}

// Authorization is what start_authorization sends.
type Authorization struct {
	ASPSPName    string
	ASPSPCountry *string
	RedirectURL  string
	State        string
	PSUType      *string
	// MaximumConsentValidity is the ASPSP's limit in seconds, if known.
	MaximumConsentValidity *int64
	Language               string
	AuthMethod             any
	// ConsentDays is config.x.enable_banking.consent_days.
	ConsentDays int64
	// Location is Time.zone, in which valid_until is written.
	Location *time.Location
}

// Started is the answer to an authorization, with the consent's end that
// was asked for.
type Started struct {
	Response   map[string]any
	ValidUntil time.Time
}

const (
	consentSafetyMarginSeconds = 60
	day                        = int64(24 * 60 * 60)
)

// consentFallbackDays is CONSENT_FALLBACK_DAYS.
var consentFallbackDays = []int64{180, 90, 45, 30}

// StartAuthorization is start_authorization: POST /auth, asking for a
// shorter consent each time the ASPSP refuses its validity.
func (p *Provider) StartAuthorization(ctx context.Context, auth Authorization) (Started, error) {
	var lastErr error
	for _, seconds := range consentSecondsLadder(auth.MaximumConsentValidity, auth.ConsentDays) {
		validUntil := time.Now().Add(time.Duration(seconds) * time.Second).Truncate(time.Microsecond)
		body, err := authorizationBody(auth, validUntil)
		if err != nil {
			return Started{}, err
		}
		answer, err := p.do(ctx, "POST", "/auth", nil, body)
		var ebErr *Error
		if errors.As(err, &ebErr) && ebErr.WrongConsentValidity() {
			lastErr = err
			continue
		}
		if err != nil {
			return Started{}, err
		}
		response, ok := answer.(map[string]any)
		if !ok {
			return Started{}, fmt.Errorf("enable banking /auth answered %T, which Rails cannot merge", answer)
		}
		return Started{Response: response, ValidUntil: validUntil}, nil
	}
	return Started{}, lastErr
}

// consentSecondsLadder is consent_seconds_ladder.
func consentSecondsLadder(maximum *int64, consentDays int64) []int64 {
	capSeconds := consentDays * day
	primary := capSeconds
	if maximum != nil && *maximum > 0 && *maximum < capSeconds {
		primary = *maximum
	}
	rungs := []int64{primary}
	for _, days := range consentFallbackDays {
		if days*day < primary {
			rungs = append(rungs, days*day)
		}
	}
	ladder := []int64{}
	seen := map[int64]bool{}
	for _, seconds := range rungs {
		shaved := seconds - min(consentSafetyMarginSeconds, seconds-1)
		if !seen[shaved] {
			seen[shaved] = true
			ladder = append(ladder, shaved)
		}
	}
	return ladder
}

// authorizationBody is build_authorization_body, with its key order and
// the nils compacted away.
func authorizationBody(auth Authorization, validUntil time.Time) ([]byte, error) {
	access, err := marshalOrdered([][2]any{
		{"valid_until", rubyISO8601(validUntil.In(auth.Location))}, {"balances", true}, {"transactions", true},
	})
	if err != nil {
		return nil, err
	}
	aspsp, err := marshalOrdered([][2]any{{"name", auth.ASPSPName}, {"country", auth.ASPSPCountry}})
	if err != nil {
		return nil, err
	}
	pairs := [][2]any{
		{"access", json.RawMessage(access)}, {"aspsp", json.RawMessage(aspsp)},
		{"state", auth.State}, {"redirect_url", auth.RedirectURL},
	}
	if auth.PSUType != nil {
		pairs = append(pairs, [2]any{"psu_type", *auth.PSUType})
	}
	if auth.Language != "" {
		pairs = append(pairs, [2]any{"language", auth.Language})
	}
	if present(auth.AuthMethod) {
		pairs = append(pairs, [2]any{"auth_method", auth.AuthMethod})
	}
	return marshalOrdered(pairs)
}

// rubyISO8601 is TimeWithZone#iso8601: whole seconds, and Z for a zero
// offset in any zone.
func rubyISO8601(t time.Time) string {
	if _, offset := t.Zone(); offset == 0 {
		return t.Format("2006-01-02T15:04:05Z")
	}
	return t.Format("2006-01-02T15:04:05-07:00")
}

// present is Object#present? on a JSON value.
func present(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return strings.TrimSpace(v) != ""
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	}
	return true
}
