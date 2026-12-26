package webauthn_test

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/guusli/visst/server/internal/webauthn"
	"github.com/guusli/visst/server/internal/webauthn/webauthntest"
)

const challenge = "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY"

var rp = webauthn.RelyingParty{ID: "localhost", AllowedOrigins: []string{"http://localhost:3000"}}

func asParams(t *testing.T, value any) any {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		t.Fatal(err)
	}
	return parsed
}

func ptr[T any](v T) *T { return &v }

func TestVerifyRegistration(t *testing.T) {
	cases := []struct {
		name string
		spec webauthntest.Spec
		want webauthn.Outcome
	}{
		{"es256", webauthntest.Spec{}, webauthn.Verified},
		{"rs256", webauthntest.Spec{Key: "rs256"}, webauthn.Verified},
		{"ps256", webauthntest.Spec{Key: "ps256"}, webauthn.Verified},
		{"eddsa is not a default algorithm", webauthntest.Spec{Key: "eddsa"}, webauthn.Failed},
		{"packed statement is not checked", webauthntest.Spec{Format: "packed", AttStmt: map[string]any{"sig": "x"}}, webauthn.Verified},
		{"unknown format", webauthntest.Spec{Format: "x"}, webauthn.Failed},
		{"wrong origin", webauthntest.Spec{Origin: "http://evil.example"}, webauthn.Failed},
		{"wrong rp id", webauthntest.Spec{RPID: "evil.example"}, webauthn.Failed},
		{"wrong challenge", webauthntest.Spec{Challenge: "AAAA"}, webauthn.Failed},
		{"challenge not base64", webauthntest.Spec{Challenge: "A"}, webauthn.Unsure},
		{"no user verification", webauthntest.Spec{NoUserVerified: true}, webauthn.Failed},
		{"verified without presence", webauthntest.Spec{NoUserPresent: true}, webauthn.Verified},
		{"backup state without eligibility", webauthntest.Spec{BackupState: true}, webauthn.Failed},
		{"no attested data", webauthntest.Spec{NoAttestedData: true}, webauthn.Failed},
		{"no algorithm", webauthntest.Spec{NoAlg: true}, webauthn.Failed},
		{"trailing bytes", webauthntest.Spec{TrailingBytes: "00"}, webauthn.Failed},
		{"id does not match raw id", webauthntest.Spec{ID: ptr("AAAA")}, webauthn.Unsure},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			credential, err := webauthntest.Build(c.spec, challenge)
			if err != nil {
				t.Fatal(err)
			}
			registration, outcome := rp.VerifyRegistration(asParams(t, credential), challenge)
			if outcome != c.want {
				t.Fatalf("outcome %d, want %d", outcome, c.want)
			}
			if outcome == webauthn.Verified && (registration.CredentialID != credential["id"] || registration.PublicKey == "") {
				t.Fatalf("registration %+v", registration)
			}
		})
	}
}

func TestVerifyRegistrationWithoutChallengeFails(t *testing.T) {
	for _, stored := range []any{nil, "", "  ", false} {
		if _, outcome := rp.VerifyRegistration(nil, stored); outcome != webauthn.Failed {
			t.Errorf("challenge %#v: outcome %d", stored, outcome)
		}
	}
}

func TestVerifyRegistrationLeavesOddPayloadsToRails(t *testing.T) {
	for _, credential := range []any{nil, map[string]any{}, "{}", []any{1}} {
		if _, outcome := rp.VerifyRegistration(credential, challenge); outcome != webauthn.Unsure {
			t.Errorf("credential %#v: outcome %d", credential, outcome)
		}
	}
}

func TestRelyingPartyFromEnv(t *testing.T) {
	cases := []struct {
		env  map[string]string
		want webauthn.RelyingParty
	}{
		{map[string]string{}, webauthn.RelyingParty{ID: "localhost", AllowedOrigins: []string{"http://localhost:3000"}}},
		{map[string]string{"APP_DOMAIN": " https://money.example.com:8443/x "}, webauthn.RelyingParty{ID: "money.example.com", AllowedOrigins: []string{"https://money.example.com"}}},
		{map[string]string{"WEBAUTHN_RP_ID": "a.example", "APP_DOMAIN": "b.example", "WEBAUTHN_ALLOWED_ORIGINS": "https://a.example/, ,http://localhost:3001"},
			webauthn.RelyingParty{ID: "a.example", AllowedOrigins: []string{"https://a.example", "http://localhost:3001"}}},
	}
	for _, c := range cases {
		got := webauthn.RelyingPartyFromEnv(func(name string) string { return c.env[name] })
		if got.ID != c.want.ID || len(got.AllowedOrigins) != len(c.want.AllowedOrigins) {
			t.Fatalf("%v: got %+v", c.env, got)
		}
		for i := range got.AllowedOrigins {
			if got.AllowedOrigins[i] != c.want.AllowedOrigins[i] {
				t.Fatalf("%v: got %+v", c.env, got)
			}
		}
	}
}

func TestDecodeBase64URLAsTheGem(t *testing.T) {
	for input, ok := range map[string]bool{"QQ": true, "QQ==": true, "QR==": false, "A": false, "-_-_": true, "+/+/": true, "QQ\n==": false} {
		if _, err := webauthn.DecodeBase64URL(input); (err == nil) != ok {
			t.Errorf("%q: err %v", input, err)
		}
	}
}
