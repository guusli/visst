package enablebanking

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestConsentSecondsLadder(t *testing.T) {
	ninetyDays := int64(90 * day)
	tests := []struct {
		name    string
		maximum *int64
		days    int64
		want    []int64
	}{
		{"no ASPSP maximum", nil, 180, []int64{180*day - 60, 90*day - 60, 45*day - 60, 30*day - 60}},
		{"ASPSP maximum below the cap", &ninetyDays, 180, []int64{90*day - 60, 45*day - 60, 30*day - 60}},
		{"tiny cap", nil, 1, []int64{day - 60}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := consentSecondsLadder(test.maximum, test.days); !slices.Equal(got, test.want) {
				t.Errorf("consentSecondsLadder = %v, want %v", got, test.want)
			}
		})
	}
}

func TestRubyISO8601(t *testing.T) {
	utc := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if got := rubyISO8601(utc); got != "2026-06-01T12:00:00Z" {
		t.Errorf("UTC: %q", got)
	}
	stockholm := utc.In(time.FixedZone("CEST", 2*3600))
	if got := rubyISO8601(stockholm); got != "2026-06-01T14:00:00+02:00" {
		t.Errorf("offset: %q", got)
	}
}

func TestCheckParsedJSON(t *testing.T) {
	tests := []struct {
		contentType, body string
		fails             bool
	}{
		{"application/json", "down", true},
		{"application/json; charset=utf-8", "{\"a\":1}", false},
		{"application/json", "  ", false},
		{"application/json", "null", false},
		{"text/plain", "down", false},
		{"", "down", false},
	}
	for _, test := range tests {
		err := checkParsedJSON(test.contentType, test.body)
		if (err != nil) != test.fails {
			t.Errorf("checkParsedJSON(%q, %q) = %v, want failure %v", test.contentType, test.body, err, test.fails)
		}
	}
}

func TestParsePrivateKeyRefusesWhatIsNotOneRSAKey(t *testing.T) {
	for _, text := range []string{"", "not a key", "-----BEGIN PUBLIC KEY-----\nAAAA\n-----END PUBLIC KEY-----\n"} {
		if _, err := ParsePrivateKey(text); !errors.Is(err, ErrUnreadableKey) {
			t.Errorf("ParsePrivateKey(%q) = %v, want ErrUnreadableKey", text, err)
		}
	}
}
