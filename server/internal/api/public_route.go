package api

import (
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

const (
	msgBadRequest = "That request could not be read."

	publicRateWindow = time.Minute
	maxTrackedKeys   = 10_000
)

// publicRequest is what a handler for someone not signed in gets.
type publicRequest struct {
	params writeParams
	// session is the browser's session cookie; a handler that changes it
	// writes it again with rewriteRailsSession.
	session map[string]any
	ip      string
}

type publicHandler func(w http.ResponseWriter, r *http.Request, req *publicRequest)

// publicRoute is for writes made before signing in, which have no CSRF token
// yet. Only the app's own pages may send them: the Origin must be this
// address, and a body must be JSON, which other sites cannot send here
// without a CORS preflight that is never granted.
func (s *Server) publicRoute(next publicHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxWriteBody))
		if err != nil {
			writeError(w, http.StatusBadRequest, msgBadRequest)
			return
		}
		params, ok := parseWriteParams(r, body)
		if !ok {
			writeError(w, http.StatusBadRequest, msgBadRequest)
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
			writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
			return
		}
		if valid, err := validRequestOrigin(r); err != nil || !valid {
			writeError(w, http.StatusForbidden, msgInvalidCSRFToken)
			return
		}
		next(w, r, &publicRequest{params: params, session: s.loadRailsSession(r), ip: clientIP(r)})
	})
}

// clientIP is the last address in X-Forwarded-For that is not a trusted
// proxy, or the peer's when there is none.
func clientIP(r *http.Request) string {
	forwarded := forwardedForSeparator.Split(strings.TrimSpace(strings.Join(r.Header["X-Forwarded-For"], ",")), -1)
	for i := len(forwarded) - 1; i >= 0; i-- {
		address, err := netip.ParseAddr(strings.Trim(forwarded[i], "[]"))
		if err != nil {
			break
		}
		if address = address.Unmap(); !trustedProxy(address.String()) {
			return address.String()
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// rateLimiter counts attempts per key in fixed windows, in memory: one Go
// process serves the app.
type rateLimiter struct {
	mu      sync.Mutex
	windows map[string]rateWindow
	now     func() time.Time
}

type rateWindow struct {
	count int
	ends  time.Time
}

func newRateLimiter() *rateLimiter {
	return &rateLimiter{windows: map[string]rateWindow{}, now: time.Now}
}

// allow counts an attempt and says whether it is within the limit.
func (l *rateLimiter) allow(key string, limit int, within time.Duration) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if len(l.windows) >= maxTrackedKeys {
		for tracked, window := range l.windows {
			if !now.Before(window.ends) {
				delete(l.windows, tracked)
			}
		}
	}
	window := l.windows[key]
	if !now.Before(window.ends) {
		window = rateWindow{ends: now.Add(within)}
	}
	window.count++
	l.windows[key] = window
	return window.count <= limit
}

// userAttemptAllowed is whether the user may make another attempt at what is
// guarded by a password.
func (s *Server) userAttemptAllowed(name, userID string, limit int, within time.Duration) bool {
	return s.attempts.allow(name+":"+userID, limit, within)
}

// publicAttemptAllowed counts an attempt against every key, and answers 429
// when one of them is used up.
func (s *Server) publicAttemptAllowed(w http.ResponseWriter, limit int, keys ...string) bool {
	allowed := true
	for _, key := range keys {
		allowed = s.attempts.allow(key, limit, publicRateWindow) && allowed
	}
	if !allowed {
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, msgRateLimited)
	}
	return allowed
}
