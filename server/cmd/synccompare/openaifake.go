package main

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// openaiAnswer is a canned chat completions answer: the message content
// (wrapped in a chat completion), or a raw body; status 200 and
// application/json unless given. Delay holds the answer back, for
// timeouts.
type openaiAnswer struct {
	Status      int           `yaml:"status"`
	Content     *string       `yaml:"content"`
	Body        *string       `yaml:"body"`
	ContentType string        `yaml:"content_type"`
	Delay       time.Duration `yaml:"delay"`
}

type openaiRequest struct {
	method  string
	path    string
	headers []string
	body    string
}

// openaiFake stands in for an OpenAI-compatible server. Rails calls it at
// /rails (from its container, through host.docker.internal), Go at /go;
// each side gets the scenario's answers in order, and every request is
// recorded to compare.
type openaiFake struct {
	addr     string
	mu       sync.Mutex
	answers  map[string][]openaiAnswer
	requests map[string][]openaiRequest
}

func startOpenAIFake(addr string) (*openaiFake, error) {
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("fake OpenAI on %s: %w", addr, err)
	}
	f := &openaiFake{addr: listener.Addr().String(), answers: map[string][]openaiAnswer{}, requests: map[string][]openaiRequest{}}
	go http.Serve(listener, f)
	return f, nil
}

func (f *openaiFake) port() string {
	_, port, _ := net.SplitHostPort(f.addr)
	return port
}

// base is the side's OPENAI_URI_BASE.
func (f *openaiFake) base(side string) string {
	if side == "rails" {
		return "http://host.docker.internal:" + f.port() + "/rails"
	}
	return "http://127.0.0.1:" + f.port() + "/go"
}

func (f *openaiFake) load(answers []openaiAnswer, expand func(string) string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, side := range []string{"rails", "go"} {
		copied := make([]openaiAnswer, len(answers))
		for i, answer := range answers {
			copied[i] = answer
			if answer.Content != nil {
				content := expand(*answer.Content)
				copied[i].Content = &content
			}
		}
		f.answers[side] = copied
		f.requests[side] = nil
	}
}

func (f *openaiFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	side, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	if _, known := f.answers[side]; !known {
		f.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	f.requests[side] = append(f.requests[side], openaiRequest{method: r.Method, path: "/" + path, headers: recordedHeaders(r), body: string(body)})
	var answer *openaiAnswer
	if queue := f.answers[side]; len(queue) > 0 {
		answer = &queue[0]
		f.answers[side] = queue[1:]
	}
	f.mu.Unlock()
	if answer == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		fmt.Fprint(w, `{"error":{"message":"synccompare fake: no answer left"}}`)
		return
	}
	if answer.Delay > 0 {
		time.Sleep(answer.Delay)
	}
	contentType := answer.ContentType
	if contentType == "" {
		contentType = "application/json"
	}
	w.Header().Set("Content-Type", contentType)
	status := answer.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	switch {
	case answer.Body != nil:
		fmt.Fprint(w, *answer.Body)
	case answer.Content != nil:
		completion := map[string]any{
			"id": "chatcmpl-synccompare", "object": "chat.completion", "model": "fake",
			"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
				"message": map[string]any{"role": "assistant", "content": *answer.Content}}},
		}
		json.NewEncoder(w).Encode(completion)
	}
}

// recordedHeaders are the request's headers but Host, with the token
// shown by a digest.
func recordedHeaders(r *http.Request) []string {
	var lines []string
	for name, values := range r.Header {
		for _, value := range values {
			if name == "Authorization" {
				token, _ := strings.CutPrefix(value, "Bearer ")
				sum := sha256.Sum256([]byte(token))
				value = "Bearer <sha256 " + hex.EncodeToString(sum[:4]) + ">"
			}
			lines = append(lines, name+": "+value)
		}
	}
	sort.Strings(lines)
	return lines
}

// addEffects adds the side's requests to its effects.
func (f *openaiFake) addEffects(e effects, side string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, request := range f.requests[side] {
		prefix := fmt.Sprintf("openai[%d] ", i)
		e[prefix+"request"] = request.method + " " + request.path
		e[prefix+"headers"] = strings.Join(request.headers, " | ")
		e[prefix+"body"] = request.body
	}
}

var labelPattern = regexp.MustCompile(`\{\{id:([^}]+)\}\}`)

// labelID is the prelude's ct_id(label): md5(label)::uuid.
func labelID(label string) string {
	sum := md5.Sum([]byte(label))
	h := hex.EncodeToString(sum[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// expandLabels replaces {{id:label}} by the prelude's id for the label.
func expandLabels(s string) string {
	return labelPattern.ReplaceAllStringFunc(s, func(match string) string {
		return labelID(labelPattern.FindStringSubmatch(match)[1])
	})
}
