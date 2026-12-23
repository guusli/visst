package railscompat

import (
	"encoding/base64"
	"testing"
)

func TestDecodeCSRFToken(t *testing.T) {
	if decoded, ok := DecodeCSRFToken("8CdpETTl-R7OPwSCictxOX8017VuJcrQFccYCAFpu7eyQdgGJS-SAxbjSwxNHn0-NqWsAfVy570J2C20A9uOJw"); !ok || len(decoded) != 64 {
		t.Errorf("unpadded URL-safe token: %d bytes, ok %v", len(decoded), ok)
	}
	if decoded, ok := DecodeCSRFToken("8CdpETTl+R7OPwSCictxOX8017VuJcrQFccYCAFpu7eyQdgGJS/SAxbjSwxNHn0+NqWsAfVy570J2C20A9uOJw"); !ok || len(decoded) != 64 {
		t.Errorf("Ruby's urlsafe_decode64 takes + and / too: %d bytes, ok %v", len(decoded), ok)
	}
	if _, ok := DecodeCSRFToken("not base64 !!"); ok {
		t.Error("a token with spaces decoded")
	}
}

func TestValidCSRFToken(t *testing.T) {
	session, err := NewSessionCSRFToken()
	if err != nil {
		t.Fatal(err)
	}
	real, ok := DecodeCSRFToken(session)
	if !ok {
		t.Fatal("session token does not decode")
	}
	masked, err := MaskedCSRFToken(session)
	if err != nil {
		t.Fatal(err)
	}
	perForm := maskForTest(csrfHMAC(real, "/api/v1/tags#post"))
	for _, c := range []struct {
		name, token, path string
		valid             bool
	}{
		{"masked global token", masked, "/api/v1/tags", true},
		{"unmasked session token", session, "/api/v1/tags", true},
		{"per-form token", perForm, "/api/v1/tags/", true},
		{"per-form token of another path", perForm, "/api/v1/categories", false},
		{"right length, other token", base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "/api/v1/tags", false},
		{"wrong length", "abc", "/api/v1/tags", false},
	} {
		token, _ := DecodeCSRFToken(c.token)
		if got := ValidCSRFToken(token, real, c.path, "POST"); got != c.valid {
			t.Errorf("%s: valid %v, want %v", c.name, got, c.valid)
		}
	}
}

func maskForTest(token []byte) string {
	masked := make([]byte, 2*csrfTokenLength)
	for i := range csrfTokenLength {
		masked[i] = byte(i + 1)
		masked[csrfTokenLength+i] = byte(i+1) ^ token[i]
	}
	return base64.RawURLEncoding.EncodeToString(masked)
}
