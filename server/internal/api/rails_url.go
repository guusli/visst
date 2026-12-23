package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	errForwardedHeader = errors.New("the Forwarded header is not ported")
	trailingPort       = regexp.MustCompile(`:(\d+)$`)
	forwardedHostSplit = regexp.MustCompile(`,\s?`)
	headerValueSplit   = regexp.MustCompile(`[, \t]+`)
	allowedSchemes     = []string{"https", "http", "wss", "ws"}
)

// railsBaseURL is the protocol, host and port Rails puts in a *_url route
// helper for this request (ActionDispatch::Http::URL with Rack's scheme).
// Rails reads the scheme from a Forwarded header too; Go refuses those.
func railsBaseURL(r *http.Request) (string, error) {
	if r.Header.Get("Forwarded") != "" {
		return "", errForwardedHeader
	}
	protocol := "http://"
	standardPort := 80
	if requestIsSSL(r) {
		protocol, standardPort = "https://", 443
	}
	rawHost := rawHostWithPort(r)
	port := standardPort
	if match := trailingPort.FindStringSubmatch(rawHost); match != nil {
		parsed, err := strconv.Atoi(match[1])
		if err != nil {
			return "", fmt.Errorf("port %q: %w", match[1], err)
		}
		port = parsed
	}
	host := trailingPort.ReplaceAllString(rawHost, "")
	if port == standardPort {
		return protocol + host, nil
	}
	return protocol + host + ":" + strconv.Itoa(port), nil
}

func rawHostWithPort(r *http.Request) string {
	if forwarded := headerValue(r, "X-Forwarded-Host"); !rubyBlank(forwarded) {
		hosts := forwardedHostSplit.Split(forwarded, -1)
		for len(hosts) > 1 && hosts[len(hosts)-1] == "" {
			hosts = hosts[:len(hosts)-1]
		}
		return hosts[len(hosts)-1]
	}
	return r.Host
}

// requestIsSSL is Rack::Request#ssl?, with config.assume_ssl from
// RAILS_ASSUME_SSL (on unless set to a false value).
func requestIsSSL(r *http.Request) bool {
	scheme := requestScheme(r)
	return scheme == "https" || scheme == "wss"
}

func requestScheme(r *http.Request) string {
	if assumeSSL() || r.TLS != nil || headerValue(r, "X-Forwarded-Ssl") == "on" {
		return "https"
	}
	for _, header := range []string{"X-Forwarded-Proto", "X-Forwarded-Scheme"} {
		values := splitHeader(headerValue(r, header))
		for i := len(values) - 1; i >= 0; i-- {
			if slices.Contains(allowedSchemes, values[i]) {
				return values[i]
			}
		}
	}
	return "http"
}

// headerValue is the header as Rack sees it: repeated lines joined by ", ".
func headerValue(r *http.Request, name string) string {
	return strings.Join(r.Header.Values(name), ", ")
}

func splitHeader(value string) []string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return headerValueSplit.Split(value, -1)
}

// ActiveModel::Type::Boolean::FALSE_VALUES; a blank value casts to nil.
func assumeSSL() bool {
	value, ok := os.LookupEnv("RAILS_ASSUME_SSL")
	if !ok {
		return true
	}
	if value == "" {
		return false
	}
	return !slices.Contains([]string{"0", "f", "F", "false", "FALSE", "off", "OFF"}, value)
}

// escapePathSegment is Journey::Router::Utils.escape_segment.
func escapePathSegment(segment string) string {
	var out strings.Builder
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if isUnescapedInSegment(c) {
			out.WriteByte(c)
			continue
		}
		fmt.Fprintf(&out, "%%%02X", c)
	}
	return out.String()
}

func isUnescapedInSegment(c byte) bool {
	switch {
	case 'a' <= c && c <= 'z', 'A' <= c && c <= 'Z', '0' <= c && c <= '9':
		return true
	default:
		return strings.IndexByte("-._~!$&'()*+,;=:@", c) >= 0
	}
}
