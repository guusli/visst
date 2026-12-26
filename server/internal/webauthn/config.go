package webauthn

import (
	"strings"
	"unicode"
)

// RelyingPartyFromEnv is config/initializers/webauthn.rb in production,
// from WEBAUTHN_RP_ID, WEBAUTHN_ALLOWED_ORIGINS and APP_DOMAIN. Rails also
// reads webauthn.rp_id and webauthn.allowed_origins from its encrypted
// credentials, which Go cannot: an install that keeps them there must set
// the environment variables for Go too.
func RelyingPartyFromEnv(getenv func(string) string) RelyingParty {
	rpID := presence(getenv("WEBAUTHN_RP_ID"))
	if rpID == "" {
		rpID = presence(getenv("APP_DOMAIN"))
	}
	if rpID == "" {
		rpID = "localhost"
	}
	rpID = normalizeRPID(rpID)

	var origins []string
	if configured := presence(getenv("WEBAUTHN_ALLOWED_ORIGINS")); configured != "" {
		for _, origin := range strings.Split(configured, ",") {
			origin = strings.TrimSuffix(rubyStrip(origin), "/")
			if presence(origin) != "" {
				origins = append(origins, origin)
			}
		}
	}
	if len(origins) == 0 {
		if rpID == "localhost" {
			origins = []string{"http://localhost:3000"}
		} else {
			origins = []string{"https://" + rpID}
		}
	}
	return RelyingParty{ID: rpID, AllowedOrigins: origins}
}

// normalizeRPID is
// rp_id.to_s.strip.sub(%r{\Ahttps?://}, "").split("/").first.to_s.split(":").first
// with .to_s.
func normalizeRPID(value string) string {
	value = rubyStrip(value)
	if strings.HasPrefix(value, "https://") {
		value = strings.TrimPrefix(value, "https://")
	} else {
		value = strings.TrimPrefix(value, "http://")
	}
	value, _, _ = strings.Cut(value, "/")
	value, _, _ = strings.Cut(value, ":")
	return value
}

// presence is String#presence for an environment value: "" when blank.
func presence(value string) string {
	if strings.TrimFunc(value, unicode.IsSpace) == "" {
		return ""
	}
	return value
}

// rubyStrip is String#strip: ASCII whitespace and NUL at both ends.
func rubyStrip(value string) string {
	return strings.Trim(value, "\x00\t\n\v\f\r ")
}
