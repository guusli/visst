package railscompat

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

// Values below were produced by the Rails app with SECRET_KEY_BASE set to
// testSecret, so these tests fail if Go stops reading what Rails writes.
const testSecret = "spike-only-not-secret"

func TestVerifySignedReadsRailsSessionToken(t *testing.T) {
	cookies := mustCookies(t)
	raw := "eyJfcmFpbHMiOnsibWVzc2FnZSI6IkltRmhOamRqT1RoakxXUTRNV1l0TldFNVl5MWlNR0pqTFRJMlkyRmhNREExTVdGbFlTST0iLCJleHAiOiIyMDQ2LTEyLTIzVDEyOjEyOjI5LjQ3NloiLCJwdXIiOiJjb29raWUuc2Vzc2lvbl90b2tlbiJ9fQ%3D%3D--5d1470fb65e28dc1a6f71aa811958795b5b9d223"

	value, err := cookies.VerifySigned("session_token", raw)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	if err := json.Unmarshal(value, &id); err != nil {
		t.Fatal(err)
	}
	if id != "aa67c98c-d81f-5a9c-b0bc-26caa0051aea" {
		t.Fatalf("got %q", id)
	}
}

func TestVerifySignedRefusesTamperedCookie(t *testing.T) {
	cookies := mustCookies(t)
	raw := "eyJfcmFpbHMiOnsibWVzc2FnZSI6IkltRmhOamRqT1RoakxXUTRNV1l0TldFNVl5MWlNR0pqTFRJMlkyRmhNREExTVdGbFlTST0iLCJleHAiOiIyMDQ2LTEyLTIzVDEyOjEyOjI5LjQ3NloiLCJwdXIiOiJjb29raWUuc2Vzc2lvbl90b2tlbiJ9fQ%3D%3D--5d1470fb65e28dc1a6f71aa811958795b5b9d224"

	if _, err := cookies.VerifySigned("session_token", raw); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDecryptCookieReadsRailsSession(t *testing.T) {
	cookies := mustCookies(t)
	raw := "p%2FSEyqAO23Ac%2FPGvuuS1nA%2FjfrTsSOXMSW6OOHtxJRgh8BtXHsxYEFVafawbbVUwcAQ4DMQS9Gt9rfiavps3NjMQVmsOcPWkhS0kznTofZN90kH%2FNAhkVGmrNkLUy4uk7vLzN31fNTzfUz4SXqEDv553%2Bdql8dVH0e1vl8ozUihdDOeRWMPBilWMoSG1IV63jx5ZP9zp534hNEb3z7kIKHySVFaTK7FWrHLBOnP7qWQGoa1qyBzooBKXncXm2A59WHZpPYTSZ7BkzDqHbvw%2FhohxXaPn--z3vPLLlX94tGtVMu--VGerEsNU6ZFCx7%2BKpbMo4Q%3D%3D"

	value, err := cookies.DecryptCookie("_sure_session", raw)
	if err != nil {
		t.Fatal(err)
	}
	var session map[string]string
	if err := json.Unmarshal(value, &session); err != nil {
		t.Fatal(err)
	}
	if session["_csrf_token"] != "AHDtg2QstBB6lcIb2Ixgq784hRACR1Z-fu5HPJT5QfI" {
		t.Fatalf("got %v", session)
	}
}

func TestEncryptCookieRoundTrips(t *testing.T) {
	cookies := mustCookies(t)
	raw, err := cookies.EncryptCookie("_sure_session", map[string]string{"_csrf_token": "abc"})
	if err != nil {
		t.Fatal(err)
	}
	value, err := cookies.DecryptCookie("_sure_session", raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != `{"_csrf_token":"abc"}` {
		t.Fatalf("got %s", value)
	}
}

func TestDecryptReadsActiveRecordColumns(t *testing.T) {
	decryptor := mustDecryptor(t)
	cases := map[string]string{
		`{"p":"Pcs5","h":{"iv":"ARNAkcByMd3dlpJI","at":"WmMfWJf7mMIWWtuQCfwNig=="}}`:                          "Bob",
		`{"p":"sFuXQgsjRNZJAc5uZbEZ","h":{"iv":"x4TGHSoJjEcp0Qm0","at":"6pDw+KxrybnnCYOE+ZAqtw=="}}`:          "bob@example.com",
		`{"p":"+ubhR3WWRU3/Rd1zT+U=","h":{"iv":"IAJVhqUNE+zqVh4l","at":"uadRtr5Vn0PhkpyO/rsL3w==","c":true}}`: strings.Repeat("x", 400),
		"plain text from before encryption": "plain text from before encryption",
	}
	for stored, want := range cases {
		got, err := decryptor.Decrypt(stored)
		if err != nil {
			t.Fatalf("%s: %v", stored, err)
		}
		if got != want {
			t.Fatalf("%s: got %q", stored, got)
		}
	}
}

func TestMaskedCSRFTokenUnmasksToGlobalToken(t *testing.T) {
	masked, err := MaskedCSRFToken("Fx1Jq2wq0yH6P1d4n6m3qQ2fX8l9kR2sT4uV6wY8zA0")
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := base64.RawURLEncoding.DecodeString(masked)
	if err != nil {
		t.Fatal(err)
	}
	if len(decoded) != 64 {
		t.Fatalf("length %d", len(decoded))
	}
}

func mustCookies(t *testing.T) *Cookies {
	t.Helper()
	cookies, err := NewCookies(testSecret)
	if err != nil {
		t.Fatal(err)
	}
	return cookies
}

func mustDecryptor(t *testing.T) *Decryptor {
	t.Helper()
	decryptor, err := NewDecryptor(DerivedEncryptionKeys(testSecret))
	if err != nil {
		t.Fatal(err)
	}
	return decryptor
}

func TestDecryptModeTellsDeterministicColumns(t *testing.T) {
	decryptor := mustDecryptor(t)
	cases := map[string]bool{
		`{"p":"Pcs5","h":{"iv":"ARNAkcByMd3dlpJI","at":"WmMfWJf7mMIWWtuQCfwNig=="}}`:                 false,
		`{"p":"sFuXQgsjRNZJAc5uZbEZ","h":{"iv":"x4TGHSoJjEcp0Qm0","at":"6pDw+KxrybnnCYOE+ZAqtw=="}}`: true,
	}
	for stored, want := range cases {
		_, deterministic, err := decryptor.DecryptMode(stored)
		if err != nil {
			t.Fatalf("%s: %v", stored, err)
		}
		if deterministic != want {
			t.Errorf("%s: deterministic %v, want %v", stored, deterministic, want)
		}
	}
}
