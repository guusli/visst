package webauthn_test

import (
	"errors"
	"testing"

	"github.com/guusli/visst/server/internal/webauthn"
	"github.com/guusli/visst/server/internal/webauthn/webauthntest"
)

const (
	testChallenge  = "Y2hhbGxlbmdlLWNoYWxsZW5nZS1jaGFsbGVuZ2UhISE"
	testUserHandle = "dXNlci1oYW5kbGU"
)

func TestVerifyAssertion(t *testing.T) {
	rp := webauthn.RelyingParty{ID: "localhost", AllowedOrigins: []string{"http://localhost:3000"}}
	tests := map[string]struct {
		spec      webauthntest.Spec
		challenge string
		stored    uint32
		valid     bool
	}{
		"valid, no counter": {valid: true},
		"valid, counter up": {spec: webauthntest.Spec{SignCount: 6}, stored: 5, valid: true},
		"counter not moved": {spec: webauthntest.Spec{SignCount: 5}, stored: 5},
		"counter reset":     {stored: 5},
		"other key":         {spec: webauthntest.Spec{Seed: "someone else"}},
		"other origin":      {spec: webauthntest.Spec{Origin: "https://evil.example"}},
		"other rp":          {spec: webauthntest.Spec{RPID: "evil.example"}},
		"registration type": {spec: webauthntest.Spec{Type: "webauthn.create"}},
		"user not present":  {spec: webauthntest.Spec{NoUserPresent: true}},
		"user not verified": {spec: webauthntest.Spec{NoUserVerified: true}},
		"other challenge":   {challenge: "b3RoZXItY2hhbGxlbmdl"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			publicKey := registeredKey(t, rp)
			signed := testChallenge
			if test.challenge != "" {
				signed = test.challenge
			}
			credential, err := webauthntest.BuildAssertion(test.spec, signed, testUserHandle)
			if err != nil {
				t.Fatal(err)
			}
			assertion, err := webauthn.ParseAssertion(credential)
			if err != nil {
				t.Fatal(err)
			}
			if assertion.UserHandle != testUserHandle {
				t.Errorf("user handle %q", assertion.UserHandle)
			}
			count, err := rp.VerifyAssertion(assertion, testChallenge, publicKey, test.stored)
			if test.valid && (err != nil || count != test.spec.SignCount) {
				t.Errorf("got %d, %v", count, err)
			}
			if !test.valid && !errors.Is(err, webauthn.ErrInvalidAssertion) {
				t.Errorf("want ErrInvalidAssertion, got %v", err)
			}
		})
	}
}

func TestParseAssertionRefusesOtherShapes(t *testing.T) {
	for _, credential := range []any{nil, "x", map[string]any{}, map[string]any{"type": "public-key", "response": map[string]any{}}} {
		if _, err := webauthn.ParseAssertion(credential); !errors.Is(err, webauthn.ErrInvalidAssertion) {
			t.Errorf("%v: %v", credential, err)
		}
	}
}

func registeredKey(t *testing.T, rp webauthn.RelyingParty) string {
	t.Helper()
	credential, err := webauthntest.Build(webauthntest.Spec{}, testChallenge)
	if err != nil {
		t.Fatal(err)
	}
	registration, outcome := rp.VerifyRegistration(credential, testChallenge)
	if outcome != webauthn.Verified {
		t.Fatalf("registration outcome %v", outcome)
	}
	return registration.PublicKey
}
