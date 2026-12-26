package categorize

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Provider error classes (Provider::Openai::Error and subclasses).
const (
	ErrorClass          = "Provider::Openai::Error"
	RetryableErrorClass = "Provider::Openai::RetryableError"
	JSONErrorClass      = "Provider::Openai::JsonError"
)

// ProviderError is a Provider::Openai::Error: Class is its Ruby class.
type ProviderError struct {
	Class   string
	Message string
}

func (e *ProviderError) Error() string { return e.Message }

// Retryable is whether AutoCategorizeJob's retry_on takes it.
func (e *ProviderError) Retryable() bool { return e.Class == RetryableErrorClass }

// openaiClient is a Provider::Openai instance over ruby-openai's client.
type openaiClient struct {
	config *providerConfig
	modes  []string
	check  func(*http.Request) error
}

func newOpenAIClient(config *providerConfig, check func(*http.Request) error) *openaiClient {
	modes := jsonModes
	if config.jsonMode != "" {
		modes = []string{config.jsonMode}
	}
	return &openaiClient{config: config, modes: modes, check: check}
}

// completeJSON is Provider::Openai#complete_json: each JSON mode until one
// gives a JSON object.
func (c *openaiClient) completeJSON(ctx context.Context, instructions, input string, schema []member, schemaName string) (orderedObject, error) {
	var failure error
	for _, mode := range c.modes {
		content, err := c.chat(ctx, instructions, input, responseFormat(mode, schema, schemaName))
		if err == nil {
			var answer orderedObject
			answer, err = parseAnswer(content)
			if err == nil {
				return answer, nil
			}
		}
		var providerErr *ProviderError
		if errors.As(err, &providerErr) && providerErr.Class == JSONErrorClass {
			failure = err
			continue
		}
		return nil, err
	}
	return nil, failure
}

func responseFormat(mode string, schema []member, name string) any {
	switch mode {
	case "strict":
		return []member{{"type", "json_schema"}, {"json_schema", []member{{"name", name}, {"strict", true}, {"schema", schema}}}}
	case "json_object":
		return []member{{"type", "json_object"}}
	}
	return nil
}

var (
	thinking   = regexp.MustCompile(`(?s)\A.*</think>`)
	jsonObject = regexp.MustCompile(`(?s)\{.*\}`)
)

// parseAnswer is Provider::Openai#parse_json.
func parseAnswer(content string) (orderedObject, error) {
	text := thinking.ReplaceAllString(content, "")
	value, err := parseRubyJSON(jsonObject.FindString(text))
	if err != nil {
		return nil, &ProviderError{JSONErrorClass, "the model's answer isn't JSON"}
	}
	object, ok := value.(orderedObject)
	if !ok {
		return nil, &ProviderError{JSONErrorClass, "the model's answer isn't a JSON object"}
	}
	return object, nil
}

// chatURL is ruby-openai's uri(path: "/chat/completions").
func chatURL(uriBase string) string {
	if uriBase == "" {
		uriBase = defaultURIBase
	}
	if strings.Contains(uriBase, "v1") {
		return fileJoin(uriBase, "/chat/completions")
	}
	return fileJoin(uriBase, "v1", "/chat/completions")
}

// fileJoin is Ruby's File.join.
func fileJoin(parts ...string) string {
	result := parts[0]
	for _, part := range parts[1:] {
		trimmed := strings.TrimRight(result, "/")
		if strings.HasPrefix(part, "/") {
			result = trimmed
		} else if trimmed == result {
			result += "/"
		}
		result += part
	}
	return result
}

// chat is Provider::Openai#chat: the message's content, or the error the
// failure maps to.
func (c *openaiClient) chat(ctx context.Context, instructions, input string, format any) (string, error) {
	parameters := []member{
		{"model", c.config.model()},
		{"messages", []any{
			[]member{{"role", "system"}, {"content", instructions}},
			[]member{{"role", "user"}, {"content", input}},
		}},
	}
	if format != nil {
		parameters = append(parameters, member{"response_format", format})
	}
	res, err := c.post(ctx, chatURL(c.config.uriBase), asJSON(parameters))
	if err != nil {
		return "", err
	}
	return chatContent(res)
}

// response is a Faraday response: the status and the body after the json
// middleware (an orderedObject or other value when the content type is
// JSON, else the text).
type response struct {
	status      int
	contentType string
	text        string
	url         string
}

func (c *openaiClient) post(ctx context.Context, target string, body []byte) (*response, error) {
	timeout := time.Duration(c.config.requestTimeout) * time.Second
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, &ProviderError{RetryableErrorClass, err.Error()}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.config.accessToken)
	for _, header := range c.config.extraHeaders {
		req.Header.Set(header.key, header.value.(string))
	}
	ownEncoding := req.Header.Get("Accept-Encoding") == ""
	if ownEncoding {
		req.Header.Set("Accept-Encoding", "gzip;q=1.0,deflate;q=0.6,identity;q=0.3")
	}
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", "*/*")
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Ruby")
	}
	if c.check != nil {
		if err := c.check(req); err != nil {
			return nil, err
		}
	}
	client := &http.Client{Transport: httpTransport(timeout), CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	defer client.CloseIdleConnections()
	res, err := client.Do(req)
	if err != nil {
		return nil, transportError(err, req.URL)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, transportError(err, req.URL)
	}
	if ownEncoding {
		if data, err = decodeBody(res.Header.Get("Content-Encoding"), data); err != nil {
			return nil, &ProviderError{RetryableErrorClass, err.Error()}
		}
	}
	return &response{status: res.StatusCode, contentType: res.Header.Get("Content-Type"), text: string(data), url: target}, nil
}

// httpTransport is Net::HTTP with Faraday's timeout: opening the
// connection, each read and each write may take that long.
func httpTransport(timeout time.Duration) http.RoundTripper {
	dialer := &net.Dialer{Timeout: timeout}
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return &deadlineConn{Conn: conn, timeout: timeout}, nil
		},
		TLSHandshakeTimeout: timeout,
		DisableCompression:  true,
	}
}

type deadlineConn struct {
	net.Conn
	timeout time.Duration
}

func (c *deadlineConn) Read(p []byte) (int, error) {
	if err := c.Conn.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *deadlineConn) Write(p []byte) (int, error) {
	if err := c.Conn.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

// decodeBody is Net::HTTP's decoding of the encodings it asked for.
func decodeBody(encoding string, data []byte) ([]byte, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "gzip", "x-gzip":
		reader, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, err
		}
		return io.ReadAll(reader)
	case "deflate":
		if reader, err := zlib.NewReader(bytes.NewReader(data)); err == nil {
			if out, err := io.ReadAll(reader); err == nil {
				return out, nil
			}
		}
		return io.ReadAll(flate.NewReader(bytes.NewReader(data)))
	}
	return data, nil
}

// transportError is a Faraday error without a response (a timeout, a
// refused connection): RetryableError, with Net::HTTP's message.
func transportError(err error, target *url.URL) error {
	var netErr net.Error
	message := err.Error()
	switch {
	case errors.As(err, &netErr) && netErr.Timeout():
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			message = fmt.Sprintf("Failed to open TCP connection to %s (execution expired)", hostPort(target))
		} else {
			message = "Net::ReadTimeout with #<TCPSocket:(closed)>"
		}
	default:
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Op == "dial" {
			message = fmt.Sprintf("Failed to open TCP connection to %s (%s)", hostPort(target), opErr.Err)
		}
	}
	return &ProviderError{RetryableErrorClass, message}
}

func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return u.Hostname() + ":" + port
}

// chatContent is the Faraday middlewares (json, then raise_error), ruby-openai's
// parse_json and response.dig("choices", 0, "message", "content").to_s.
func chatContent(res *response) (string, error) {
	body, isJSON, parseErr := jsonBody(res)
	if res.status >= 400 && res.status < 600 {
		if parseErr != nil {
			return "", statusError(res.status, nil, parseErr.Error(), res)
		}
		return "", statusError(res.status, body, "", res)
	}
	if parseErr != nil {
		return "", statusError(res.status, nil, parseErr.Error(), res)
	}
	if !isJSON {
		body = parseLoose(res.text)
	}
	content, ok := dig(body, "choices", 0, "message", "content")
	if !ok {
		return "", &ProviderError{ErrorClass, "the server's answer isn't a chat completion"}
	}
	return rubyToS(content), nil
}

// jsonBody is Faraday's json response middleware: a body whose content
// type ends in json is parsed (an empty one is nil).
func jsonBody(res *response) (any, bool, error) {
	mediaType, _, _ := strings.Cut(res.contentType, ";")
	if !jsonContentType.MatchString(mediaType) {
		return res.text, false, nil
	}
	if strings.Trim(res.text, " \t\n\v\f\r\x00") == "" {
		return nil, true, nil
	}
	value, err := parseRubyJSON(res.text)
	if err != nil {
		return nil, true, err
	}
	return value, true, nil
}

// parseLoose is ruby-openai's parse_json of a text body: JSON (several
// objects on lines become an array), else the text.
func parseLoose(text string) any {
	candidate := text
	if strings.Contains(candidate, "}\n{") {
		candidate = "[" + strings.ReplaceAll(candidate, "}\n{", "},{") + "]"
	}
	value, err := parseRubyJSON(candidate)
	if err != nil {
		return text
	}
	return value
}

// dig is Hash#dig and Array#dig: false where Ruby raises (NoMethodError,
// TypeError).
func dig(value any, keys ...any) (any, bool) {
	if value == nil {
		return nil, false
	}
	current := value
	for _, key := range keys {
		switch v := current.(type) {
		case orderedObject:
			name, isString := key.(string)
			if !isString {
				current = nil
				break
			}
			current, _ = v.get(name)
		case []any:
			index, isIndex := key.(int)
			if !isIndex {
				return nil, false
			}
			if index < len(v) {
				current = v[index]
			} else {
				current = nil
			}
		default:
			return nil, false
		}
		if current == nil {
			return nil, true
		}
	}
	return current, true
}

var jsonContentType = regexp.MustCompile(`\bjson$`)

var outOfCredit = regexp.MustCompile(`(?i)insufficient_quota|exceeded your current quota|no credits`)

// statusError is Provider::Openai#error_for of a Faraday error with a
// response: the class by status, the message "<status>: <provider message>".
func statusError(status int, body any, parsingMessage string, res *response) error {
	message := providerMessage(status, body, parsingMessage, res)
	class := ErrorClass
	switch {
	case status == 400 || status == 422:
		class = JSONErrorClass
	case status == 408 || (status == 429 && !outOfCredit.MatchString(message)) || status >= 500:
		class = RetryableErrorClass
	}
	return &ProviderError{class, fmt.Sprintf("%d: %s", status, message)}
}

func providerMessage(status int, body any, parsingMessage string, res *response) string {
	if object, ok := body.(orderedObject); ok {
		if errorValue, ok := object.get("error"); ok {
			if errorObject, ok := errorValue.(orderedObject); ok {
				if message, ok := errorObject.get("message"); ok && rubyPresent(message) {
					return rubyTruncate(rubyToS(message), 300)
				}
			}
		}
	}
	if parsingMessage != "" {
		return rubyTruncate(parsingMessage, 300)
	}
	return rubyTruncate(fmt.Sprintf("the server responded with status %d for POST %s", status, res.url), 300)
}
