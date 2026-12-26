package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
)

// ebAnswer is a canned Enable Banking answer for a scenario's item syncs:
// the first unanswered request with this method and path whose query has
// these params ("" for absent).
type ebAnswer struct {
	Method string            `yaml:"method"`
	Path   string            `yaml:"path"`
	Query  map[string]string `yaml:"query"`
	Status int               `yaml:"status"`
	Body   any               `yaml:"body"`
}

// ebFake stands in for Enable Banking: Rails calls it under /rails (the
// EB container's ENABLE_BANKING_BASE_URL), Go under /go; each side gets
// its own copy of the answers.
type ebFake struct {
	mu      sync.Mutex
	answers map[string][]ebAnswer
}

func startEBFake(addr string) (*ebFake, error) {
	f := &ebFake{answers: map[string][]ebAnswer{}}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("fake Enable Banking on %s: %w", addr, err)
	}
	go http.Serve(listener, f)
	return f, nil
}

func (f *ebFake) load(answers []ebAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, side := range []string{"rails", "go"} {
		f.answers[side] = append([]ebAnswer(nil), answers...)
	}
}

func (f *ebFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	side, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	f.mu.Lock()
	var found *ebAnswer
	queue := f.answers[side]
	for i, candidate := range queue {
		if strings.EqualFold(candidate.Method, r.Method) && candidate.Path == path && queryHas(candidate.Query, r) {
			found = &candidate
			f.answers[side] = append(queue[:i:i], queue[i+1:]...)
			break
		}
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if found == nil {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"error":"NOT_FOUND","message":"no canned response for %s %s"}`, r.Method, path)
		return
	}
	status := found.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if text, ok := found.Body.(string); ok {
		fmt.Fprint(w, text)
		return
	}
	if err := json.NewEncoder(w).Encode(found.Body); err != nil {
		fmt.Println("fake Enable Banking:", err)
	}
}

func queryHas(want map[string]string, r *http.Request) bool {
	query := r.URL.Query()
	for key, value := range want {
		if value == "" {
			if query.Has(key) {
				return false
			}
		} else if query.Get(key) != value {
			return false
		}
	}
	return true
}
