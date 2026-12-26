package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EnableBankingResponse is a canned answer of the fake Enable Banking
// server, for the first request with this method and path (without the
// query) that has not had one yet and whose query has the Query params. A
// request without one gets a 404.
type EnableBankingResponse struct {
	Method string `yaml:"method"`
	Path   string `yaml:"path"`
	// Query are params the request's query must have with these values; an
	// empty or null value means the param must be absent.
	Query  map[string]*string `yaml:"query"`
	Status int                `yaml:"status"`
	// Body is sent as JSON; a string is sent as it is.
	Body    any               `yaml:"body"`
	Headers map[string]string `yaml:"headers"`
}

// fakeEnableBanking stands in for api.enablebanking.com. The Rails under
// comparison calls it at /rails/..., Go at /go/... (each side's base URL),
// so it records each side's requests apart. Both sides get the case's
// canned responses, in the same order.
type fakeEnableBanking struct {
	mu       sync.Mutex
	canned   map[string][]EnableBankingResponse
	requests map[string][]enableBankingRequest
	key      *rsa.PublicKey
	server   *http.Server
}

type enableBankingRequest struct {
	method   string
	path     string
	query    string
	header   http.Header
	body     []byte
	received time.Time
}

// Headers that depend on the HTTP client rather than on what the app sends.
var transportHeaders = map[string]bool{
	"Accept-Encoding": true, "Connection": true, "Content-Length": true, "Host": true,
	"Transfer-Encoding": true, "Authorization": true,
}

func startFakeEnableBanking(addr, keyPath string) (*fakeEnableBanking, error) {
	f := &fakeEnableBanking{canned: map[string][]EnableBankingResponse{}, requests: map[string][]enableBankingRequest{}}
	key, err := loadTestPublicKey(keyPath)
	if err != nil {
		return nil, err
	}
	f.key = key
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("fake Enable Banking: %w", err)
	}
	f.server = &http.Server{Handler: f, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := f.server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("fake Enable Banking stopped: %v", err)
		}
	}()
	return f, nil
}

// loadTestPublicKey reads the test key whose private half the cases store as
// a connection's client certificate, to check the JWTs' signatures. Without
// the file signatures are not checked.
func loadTestPublicKey(path string) (*rsa.PublicKey, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("Enable Banking test key: %w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("Enable Banking test key %s: no PEM block", path)
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("Enable Banking test key %s: %w", path, err)
	}
	return &key.PublicKey, nil
}

func (f *fakeEnableBanking) close() {
	if f != nil {
		if err := f.server.Shutdown(context.Background()); err != nil {
			log.Printf("fake Enable Banking: %v", err)
		}
	}
}

// reset forgets the last case's requests and loads this case's responses.
func (f *fakeEnableBanking) reset(responses []EnableBankingResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = map[string][]enableBankingRequest{}
	f.canned = map[string][]EnableBankingResponse{}
	for _, name := range []string{railsSide, goSide} {
		f.canned[name] = append([]EnableBankingResponse(nil), responses...)
	}
}

// load replaces the canned responses and keeps the requests so far.
func (f *fakeEnableBanking) load(responses []EnableBankingResponse) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.canned = map[string][]EnableBankingResponse{}
	for _, name := range []string{railsSide, goSide} {
		f.canned[name] = append([]EnableBankingResponse(nil), responses...)
	}
}

func (f *fakeEnableBanking) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	side, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if side != railsSide && side != goSide {
		http.Error(w, "unknown side "+side, http.StatusNotFound)
		return
	}
	f.mu.Lock()
	f.requests[side] = append(f.requests[side], enableBankingRequest{
		method: r.Method, path: path, query: r.URL.RawQuery, header: r.Header.Clone(), body: body, received: time.Now(),
	})
	answer, ok := f.take(side, r.Method, path, r.URL.Query())
	f.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"error":"NOT_FOUND","message":"no canned response for %s %s"}`, r.Method, path)
		return
	}
	f.answer(w, answer)
}

func (f *fakeEnableBanking) take(side, method, path string, query url.Values) (EnableBankingResponse, bool) {
	queue := f.canned[side]
	for i, candidate := range queue {
		if strings.EqualFold(candidate.Method, method) && candidate.Path == path && queryMatches(candidate.Query, query) {
			f.canned[side] = append(queue[:i:i], queue[i+1:]...)
			return candidate, true
		}
	}
	return EnableBankingResponse{}, false
}

func queryMatches(want map[string]*string, query url.Values) bool {
	for name, value := range want {
		if value == nil || *value == "" {
			if query.Has(name) {
				return false
			}
			continue
		}
		if query.Get(name) != *value {
			return false
		}
	}
	return true
}

func (f *fakeEnableBanking) answer(w http.ResponseWriter, answer EnableBankingResponse) {
	body, err := requestBody(answer.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	for name, value := range answer.Headers {
		w.Header().Set(name, value)
	}
	status := answer.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if _, err := io.WriteString(w, body); err != nil {
		log.Printf("fake Enable Banking: %v", err)
	}
}

// addTo puts what one side sent to Enable Banking into its effects.
func (f *fakeEnableBanking) addTo(e effects, side string, n *normalizer) {
	if f == nil {
		return
	}
	f.mu.Lock()
	requests := append([]enableBankingRequest(nil), f.requests[side]...)
	f.mu.Unlock()
	e.lines["enable_banking requests"] = strconv.Itoa(len(requests))
	for i, request := range requests {
		prefix := fmt.Sprintf("enable_banking[%d] ", i)
		target := request.method + " " + request.path
		if request.query != "" {
			target += "?" + request.query
		}
		e.lines[prefix+"request"] = target
		for name, values := range request.header {
			if !transportHeaders[name] {
				e.lines[prefix+"header "+name] = strings.Join(values, ", ")
			}
		}
		f.addJWT(e, prefix, request, n)
		addEnableBankingBody(e, prefix, request, n)
	}
}

// addJWT describes the bearer token: its header, its claims (iat as <now>
// when it is the time of the request, exp as its distance from iat) and
// whether the test key signed it.
func (f *fakeEnableBanking) addJWT(e effects, prefix string, request enableBankingRequest, n *normalizer) {
	authorization := request.header.Get("Authorization")
	token, ok := strings.CutPrefix(authorization, "Bearer ")
	if !ok {
		e.lines[prefix+"authorization"] = n.text(authorization, false)
		return
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		e.lines[prefix+"authorization"] = "Bearer (not a JWT)"
		return
	}
	header, headerErr := decodeJWTPart(parts[0])
	claims, claimsErr := decodeJWTPart(parts[1])
	if headerErr != nil || claimsErr != nil {
		e.lines[prefix+"authorization"] = "Bearer (undecodable JWT)"
		return
	}
	flatten(prefix+"jwt.header", n.value(header, false), e.lines)
	iat, _ := claims["iat"].(json.Number)
	exp, _ := claims["exp"].(json.Number)
	delete(claims, "iat")
	delete(claims, "exp")
	flatten(prefix+"jwt.claims", n.value(claims, false), e.lines)
	e.lines[prefix+"jwt.iat"] = unixLabel(iat, n)
	e.lines[prefix+"jwt.exp-iat"] = numberDifference(exp, iat)
	e.lines[prefix+"jwt.signature"] = f.signature(parts)
}

func decodeJWTPart(part string) (map[string]any, error) {
	data, err := base64.RawURLEncoding.DecodeString(part)
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value map[string]any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

func unixLabel(value json.Number, n *normalizer) string {
	seconds, err := value.Int64()
	if err != nil {
		return "(missing)"
	}
	if label, ok := n.instant(time.Unix(seconds, 0), false); ok {
		return label
	}
	return value.String()
}

func numberDifference(a, b json.Number) string {
	x, errA := a.Int64()
	y, errB := b.Int64()
	if errA != nil || errB != nil {
		return "(not two integers)"
	}
	return strconv.FormatInt(x-y, 10)
}

func (f *fakeEnableBanking) signature(parts []string) string {
	if f.key == nil {
		return "unchecked"
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "undecodable"
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(f.key, crypto.SHA256, digest[:], signature) != nil {
		return "not by the test key"
	}
	return "RS256 by the test key"
}

var (
	authorizationState = regexp.MustCompile(`^(next-)?[A-Za-z0-9_-]{43}$`)
	isoSeconds         = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(Z|[+-]\d{2}:\d{2})$`)
)

// addEnableBankingBody flattens a JSON body. The state of an authorization
// is random, so only its form counts; access.valid_until is computed from
// the time of the request, so it becomes its distance from when the fake
// received it, in whole minutes, with the zone it was written in.
func addEnableBankingBody(e effects, prefix string, request enableBankingRequest, n *normalizer) {
	if len(bytes.TrimSpace(request.body)) == 0 {
		return
	}
	parsed, err := decodeJSON(request.body)
	if err != nil {
		e.lines[prefix+"body"] = n.text(string(request.body), false)
		return
	}
	if object, ok := parsed.(map[string]any); ok {
		if state, ok := object["state"].(string); ok && authorizationState.MatchString(state) {
			object["state"] = strings.TrimSuffix(state, state[len(state)-43:]) + "<random 43>"
		}
		if access, ok := object["access"].(map[string]any); ok {
			if validUntil, ok := access["valid_until"].(string); ok {
				access["valid_until"] = relativeISOTime(validUntil, request.received)
			}
		}
	}
	flatten(prefix+"body", n.value(parsed, false), e.lines)
}

func relativeISOTime(value string, received time.Time) string {
	if !isoSeconds.MatchString(value) {
		return value
	}
	t, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return value
	}
	zone := value[19:]
	minutes := math.Round(t.Sub(received).Minutes())
	return fmt.Sprintf("<received%+.0fm> zone %s", minutes, zone)
}
