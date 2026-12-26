// Package enablebanking calls the Enable Banking API as Rails'
// Provider::EnableBanking does: the same URLs, headers, JWT and bodies, and
// its errors with the same types and messages.
package enablebanking

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is Provider::EnableBanking::BASE_URL.
const DefaultBaseURL = "https://api.enablebanking.com"

const (
	userAgent = "Sure Finance Enable Banking Client"
	// HTTParty's timeout: 120, for opening the connection, writing and reading.
	requestTimeout = 120 * time.Second
)

// Client is the HTTP side shared by every connection's Provider.
type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient calls Enable Banking at baseURL (DefaultBaseURL when empty).
func NewClient(baseURL string, httpClient *http.Client) *Client {
	if baseURL == "" {
		baseURL = DefaultBaseURL
	}
	return &Client{baseURL: strings.TrimSuffix(baseURL, "/"), http: httpClient}
}

// HTTPClientFromEnv is an HTTP client with Rails' SSL settings
// (SslConfigurable): SSL_VERIFY=0/false/no/off turns verification off and
// SSL_CA_FILE adds a CA to the system's.
func HTTPClientFromEnv(getenv func(string) string) (*http.Client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: requestTimeout}).DialContext
	transport.ResponseHeaderTimeout = requestTimeout
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	switch strings.ToLower(strings.TrimSpace(getenv("SSL_VERIFY"))) {
	case "0", "false", "no", "off":
		tlsConfig.InsecureSkipVerify = true
	}
	if path := getenv("SSL_CA_FILE"); path != "" {
		pool, err := caPool(path)
		if err != nil {
			return nil, err
		}
		tlsConfig.RootCAs = pool
	}
	transport.TLSClientConfig = tlsConfig
	return &http.Client{Transport: transport}, nil
}

func caPool(path string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("SSL_CA_FILE: %w", err)
	}
	if !pool.AppendCertsFromPEM(data) {
		return nil, fmt.Errorf("SSL_CA_FILE %s holds no PEM certificate", path)
	}
	return pool, nil
}

// Error is Provider::EnableBanking::EnableBankingError: Rails shows the
// message to the user, and decides on retries by the type and the response.
type Error struct {
	Message      string
	Type         string
	ResponseData any
}

func (e *Error) Error() string { return e.Message }

// WrongConsentValidity is EnableBankingError#wrong_consent_validity?.
func (e *Error) WrongConsentValidity() bool {
	data, ok := e.ResponseData.(map[string]any)
	if e.Type != "validation_error" || !ok || data["error"] != "WRONG_REQUEST_PARAMETERS" {
		return false
	}
	return strings.Contains(strings.ToLower(rubyToS(data["message"])), "consent validity")
}

// ErrUnparsedBody is the JSON::ParserError Rails does not rescue: an
// unexpected status whose body its content type calls JSON but that does
// not parse. Rails answers it as an unhandled exception.
var ErrUnparsedBody = errors.New("response body does not parse as its content type says")

// errResponseNotJSON is a 200 or 422 whose body is not JSON.
var errResponseNotJSON = &Error{Message: "Failed to parse API response", Type: "parse_error"}

// do sends one request and reads the answer as handle_response does. body
// is nil for requests without one.
func (p *Provider) do(ctx context.Context, method, path string, query url.Values, body []byte) (any, error) {
	rawQuery := ""
	if len(query) > 0 {
		rawQuery = query.Encode()
	}
	response, data, err := p.send(ctx, method, path, rawQuery, body, nil)
	if err != nil {
		return nil, err
	}
	return handleResponse(response, data)
}

// send makes one request and returns the answer unread by handle_response.
// rawQuery is the query string as it is sent; headers are added after
// Rails' auth headers.
func (p *Provider) send(ctx context.Context, method, path, rawQuery string, body []byte, headers [][2]string) (*http.Response, string, error) {
	target := p.client.baseURL + path
	if rawQuery != "" {
		target += "?" + rawQuery
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, "", fmt.Errorf("enable banking request: %w", err)
	}
	token, err := p.jwt(time.Now())
	if err != nil {
		return nil, "", err
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	for _, header := range headers {
		request.Header.Set(header[0], header[1])
	}
	response, err := p.client.http.Do(request)
	if err != nil {
		return nil, "", requestFailed(method, request.URL, err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, "", requestFailed(method, request.URL, err)
	}
	return response, string(data), nil
}

// requestFailed is the rescue of SocketError, Net::OpenTimeout and
// Net::ReadTimeout around each call, with Ruby's messages. Other failures
// (a refused connection) are not EnableBankingErrors in Rails either, and
// fail the request.
func requestFailed(method string, target *url.URL, err error) error {
	port := target.Port()
	if port == "" {
		port = map[string]string{"https": "443", "http": "80"}[target.Scheme]
	}
	opening := fmt.Sprintf("Failed to open TCP connection to %s:%s", target.Hostname(), port)
	var dnsErr *net.DNSError
	var opErr *net.OpError
	var message string
	switch {
	case errors.As(err, &dnsErr):
		message = opening + " (getaddrinfo: Name or service not known)"
	case errors.As(err, &opErr) && opErr.Op == "dial" && opErr.Timeout():
		message = opening + " (execution expired)"
	case isTimeout(err):
		message = "Net::ReadTimeout with #<TCPSocket:(closed)>"
	default:
		return fmt.Errorf("enable banking %s %s: %w", method, target.Path, err)
	}
	return &Error{Message: fmt.Sprintf("Exception during %s request: %s", method, message), Type: "request_failed"}
}

func isTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

// handleResponse is Provider::EnableBanking#handle_response.
func handleResponse(response *http.Response, body string) (any, error) {
	code := response.StatusCode
	switch code {
	case 200, 201:
		return parseBody(body)
	case 204:
		return map[string]any{}, nil
	case 400:
		return nil, &Error{Message: "Bad request to Enable Banking API: " + body, Type: "bad_request", ResponseData: parseErrorBody(body)}
	case 401:
		return nil, &Error{Message: "Invalid credentials or expired JWT", Type: "unauthorized"}
	case 403:
		return nil, &Error{Message: "Access forbidden - check your application permissions", Type: "access_forbidden"}
	case 404:
		return nil, &Error{Message: "Resource not found", Type: "not_found"}
	case 408:
		return nil, &Error{Message: "Request timeout from Enable Banking API", Type: "timeout"}
	case 422:
		data, err := parseBody(body)
		if err != nil {
			return nil, err
		}
		return nil, &Error{Message: "Validation error from Enable Banking API: " + body, Type: "validation_error", ResponseData: data}
	case 429:
		return nil, &Error{Message: "Rate limit exceeded. Please try again later.", Type: "rate_limited"}
	}
	if err := checkParsedJSON(response.Header.Get("Content-Type"), body); err != nil {
		return nil, fmt.Errorf("enable banking %d response: %w: %w", code, ErrUnparsedBody, err)
	}
	reason := strings.TrimSpace(strings.TrimPrefix(response.Status, strconv.Itoa(code)))
	return nil, &Error{
		Message:      fmt.Sprintf("Failed to fetch data: %d %s - %s", code, reason, body),
		Type:         "fetch_failed",
		ResponseData: parseErrorBody(body),
	}
}

// checkParsedJSON fails where Rails fails building the message of an
// unexpected status: response.message goes through HTTParty's
// parsed_response, which raises JSON::ParserError for a body its content type
// calls JSON but that does not parse.
func checkParsedJSON(contentType, body string) error {
	if !httpartyParsesJSON(contentType) {
		return nil
	}
	body = strings.TrimPrefix(body, "\uFEFF")
	if body == "null" || strings.TrimSpace(body) == "" {
		return nil
	}
	if _, err := decodeJSON(body); err != nil {
		return fmt.Errorf("body is not the JSON its content type says: %w", err)
	}
	return nil
}

func httpartyParsesJSON(contentType string) bool {
	for _, mimetype := range []string{"application/json", "application/vnd.api+json", "application/hal+json", "text/json"} {
		if strings.Contains(contentType, mimetype) {
			return true
		}
	}
	return false
}

// parseBody is parse_response_body: {} for a blank body.
func parseBody(body string) (any, error) {
	if strings.TrimSpace(body) == "" {
		return map[string]any{}, nil
	}
	value, err := decodeJSON(body)
	if err != nil {
		return nil, errResponseNotJSON
	}
	return value, nil
}

// parseErrorBody is parse_error_response_body.
func parseErrorBody(body string) any {
	if strings.TrimSpace(body) == "" {
		return map[string]any{}
	}
	value, err := decodeJSON(body)
	if err != nil {
		return map[string]any{"raw_body": body}
	}
	return value
}

func decodeJSON(body string) (any, error) {
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if decoder.More() {
		return nil, errors.New("trailing data after JSON")
	}
	return value, nil
}

// rubyToS is #to_s for the JSON values a message check reads.
func rubyToS(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return ""
	}
	return string(encoded)
}
