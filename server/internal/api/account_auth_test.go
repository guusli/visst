package api

import (
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestPasswordErrorsInRailsOrder(t *testing.T) {
	digest := rubyDigests["Ruby#Pass1"]
	tests := []struct {
		password, challenge string
		want                []string
	}{
		{"NewPassw0rd!", "Ruby#Pass1", []string{}},
		{"Åb1!Åb1!X", "Ruby#Pass1", []string{}},
		{"Åb1!Åb1!", "Ruby#Pass1", []string{msgPasswordMissingCase}},
		{"abc", "nope", []string{msgPasswordTooShort, msgCurrentPasswordWrong, msgPasswordMissingCase, msgPasswordMissingNumber, msgPasswordMissingChar}},
		{"Åäö1!aB", "Ruby#Pass1", []string{msgPasswordTooShort}},
		{strings.Repeat("Aa1!", 18) + "x", "Ruby#Pass1", []string{msgPasswordTooLong}},
		{"ÅÄÖåäö١٢٣-_", "Ruby#Pass1", []string{msgPasswordMissingCase, msgPasswordMissingNumber, msgPasswordMissingChar}},
		{"NewPassw0rd!", "", []string{msgCurrentPasswordWrong}},
	}
	for _, tt := range tests {
		got := passwordErrors(tt.password, tt.challenge, &digest)
		if strings.Join(got, "|") != strings.Join(tt.want, "|") {
			t.Errorf("passwordErrors(%q, %q) = %q, want %q", tt.password, tt.challenge, got, tt.want)
		}
	}
}

func TestNoDigestNeverMatches(t *testing.T) {
	empty := ""
	for _, digest := range []*string{nil, &empty} {
		if challengeMatches("", digest) {
			t.Errorf("challenge matched digest %v", digest)
		}
	}
}

// rubyDigests were written by bcrypt-ruby 3.1.22 in the Rails image
// (BCrypt::Password.create(password, cost: 4)).
var rubyDigests = map[string]string{
	"Ruby#Pass1":               "$2a$04$vOnAcwhXZ6cxorPB.ILhWOgiE/Nifvad4gDGOQGNZh0TrF9iYJnWe",
	strings.Repeat("Åb1!", 14): "$2a$04$BU3B.8WzMeqx0eG5XQGnNO4eGY0.aaF.Zc1cAz13Nb/hDyYViwSaa",
	strings.Repeat("Aa1!", 18): "$2a$04$5LvgXfVd8D/tvvxu6bTyAejGwsfHxpngmPmzl7WlhXKdI2vf03GJW",
}

func TestRubyDigestsCheckInGo(t *testing.T) {
	for password, digest := range rubyDigests {
		if !challengeMatches(password, &digest) {
			t.Errorf("Ruby's digest of %q does not match in Go", password)
		}
		if len(password) == passwordMaxBytes && !challengeMatches(password+"past 72 bytes", &digest) {
			t.Errorf("bytes past 72 of %q are not ignored as bcrypt-ruby ignores them", password)
		}
		if challengeMatches(password[1:], &digest) {
			t.Errorf("Ruby's digest of %q matches another password", password)
		}
	}
}

// TestGoDigestsCheckInRuby has bcrypt-ruby in the Rails image check digests
// Go writes. Set VISST_RAILS_CONTAINER to a running Rails container to run it.
func TestGoDigestsCheckInRuby(t *testing.T) {
	container := os.Getenv("VISST_RAILS_CONTAINER")
	if container == "" {
		t.Skip("VISST_RAILS_CONTAINER is not set")
	}
	for _, password := range []string{"NewPassw0rd!", strings.Repeat("Åb1!", 14), "Aa1!😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀😀"} {
		digest, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
		if err != nil {
			t.Fatal(err)
		}
		script := `p = BCrypt::Password.new(ARGV[0]); puts(p.cost == 12 && p.version == "2a" && p.is_password?(ARGV[1]) && !p.is_password?("x" + ARGV[1]) ? "ok" : "mismatch")`
		out, err := exec.Command("docker", "exec", "-w", "/rails", container, "bundle", "exec", "ruby", "-rbcrypt", "-e", script, string(digest), password).CombinedOutput()
		if err != nil {
			t.Fatalf("ruby: %v: %s", err, out)
		}
		if strings.TrimSpace(string(out)) != "ok" {
			t.Errorf("bcrypt-ruby does not accept Go's digest of %q: %s", password, out)
		}
	}
}

func TestRailsRemoteIP(t *testing.T) {
	tests := []struct {
		remote, forwarded, want string
		ok                      bool
	}{
		{"127.0.0.1:5000", "", "127.0.0.1", true},
		{"[::1]:5000", "", "::1", true},
		{"203.0.113.1:5000", "198.51.100.7", "198.51.100.7", true},
		{"127.0.0.1:5000", "198.51.100.7", "198.51.100.7", true},
		{"10.0.0.1:5000", "198.51.100.1, 203.0.113.9,10.1.2.3 192.168.1.1", "203.0.113.9", true},
		{"10.0.0.1:5000", "10.9.8.7, 192.168.0.2", "10.9.8.7", true},
		{"10.0.0.1:5000", "unknown", "", false},
		{"10.0.0.1:5000", "2001:db8::1", "", false},
	}
	for _, tt := range tests {
		r, _ := http.NewRequest(http.MethodPut, "/api/v1/me/password", nil)
		r.RemoteAddr = tt.remote
		if tt.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tt.forwarded)
		}
		got, ok := railsRemoteIP(r)
		if got != tt.want || ok != tt.ok {
			t.Errorf("railsRemoteIP(%s, %q) = %q, %v; want %q, %v", tt.remote, tt.forwarded, got, ok, tt.want, tt.ok)
		}
	}
	r, _ := http.NewRequest(http.MethodPut, "/api/v1/me/password", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Set("Client-Ip", "1.2.3.4")
	if _, ok := railsRemoteIP(r); ok {
		t.Error("a Client-IP header should go to Rails")
	}
}

func TestRailsUserAgentCutsBytes(t *testing.T) {
	r, _ := http.NewRequest(http.MethodPut, "/", nil)
	if railsUserAgent(r) != nil {
		t.Error("no header should be nil")
	}
	r.Header.Set("User-Agent", strings.Repeat("å", 300))
	got := railsUserAgent(r)
	if got == nil || len(*got) != 500 || !strings.HasSuffix(*got, "...") {
		t.Errorf("user agent cut to %d bytes", len(deref(got)))
	}
}
