package api

import (
	"net/http"
	"strings"
	"testing"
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

func TestClientIP(t *testing.T) {
	for _, tt := range []struct{ remote, forwarded, want string }{
		{"127.0.0.1:5000", "", "127.0.0.1"},
		{"[::1]:5000", "", "::1"},
		{"127.0.0.1:5000", "198.51.100.7", "198.51.100.7"},
		{"10.0.0.1:5000", "198.51.100.1, 203.0.113.9,10.1.2.3 192.168.1.1", "203.0.113.9"},
		{"10.0.0.1:5000", "unknown", "10.0.0.1"},
		{"10.0.0.1:5000", "2001:db8::1", "2001:db8::1"},
	} {
		r, _ := http.NewRequest(http.MethodPut, "/api/v1/me/password", nil)
		r.RemoteAddr = tt.remote
		if tt.forwarded != "" {
			r.Header.Set("X-Forwarded-For", tt.forwarded)
		}
		if got := clientIP(r); got != tt.want {
			t.Errorf("clientIP(%s, %q) = %q, want %q", tt.remote, tt.forwarded, got, tt.want)
		}
	}
}
