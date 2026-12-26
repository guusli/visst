package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// fxAnswer is a canned Frankfurter answer: the first unanswered request
// with this path whose query has these params. Body strings may name days
// relative to the date the fake answers on (@today, @today-3), so a
// scenario does not age.
type fxAnswer struct {
	Path   string            `yaml:"path"`
	Query  map[string]string `yaml:"query"`
	Status int               `yaml:"status"`
	Body   any               `yaml:"body"`
	// Delay holds the answer back, past the client's timeout for a
	// timeout scenario.
	Delay string `yaml:"delay"`
}

// fxFake stands in for Frankfurter: Rails calls it under /rails (the
// runner sets FRANKFURTER_URL), Go under /go. Each side gets its own copy
// of the answers, and every request is recorded.
type fxFake struct {
	mu       sync.Mutex
	answers  map[string][]fxAnswer
	requests map[string][]string
}

func startFXFake(addr string) (*fxFake, error) {
	f := &fxFake{answers: map[string][]fxAnswer{}, requests: map[string][]string{}}
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("fake Frankfurter on %s: %w", addr, err)
	}
	go http.Serve(listener, f)
	return f, nil
}

func (f *fxFake) load(answers []fxAnswer) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, side := range []string{"rails", "go"} {
		f.answers[side] = append([]fxAnswer(nil), answers...)
		f.requests[side] = nil
	}
}

// received is what a side asked, in order: method, path and query (keys
// sorted), and the Accept header.
func (f *fxFake) received(side string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.requests[side]...)
}

func (f *fxFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	side, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	path = "/" + path
	query := r.URL.Query().Encode()
	f.mu.Lock()
	f.requests[side] = append(f.requests[side], fmt.Sprintf("%s %s?%s accept=%s", r.Method, path, query, r.Header.Get("Accept")))
	var found *fxAnswer
	queue := f.answers[side]
	for i, candidate := range queue {
		if candidate.Path == path && queryHas(candidate.Query, r) {
			found = &candidate
			f.answers[side] = append(queue[:i:i], queue[i+1:]...)
			break
		}
	}
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	if found == nil {
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `{"message":"not found"}`)
		return
	}
	if found.Delay != "" {
		delay, err := time.ParseDuration(found.Delay)
		if err == nil {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
	}
	status := found.Status
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	today := time.Now().UTC()
	if text, ok := found.Body.(string); ok {
		fmt.Fprint(w, relativeDates(text, today))
		return
	}
	data, err := json.Marshal(found.Body)
	if err != nil {
		fmt.Println("fake Frankfurter:", err)
		return
	}
	fmt.Fprint(w, relativeDates(string(data), today))
}

var relativeDate = regexp.MustCompile(`@today([+-]\d+)?`)

func relativeDates(text string, today time.Time) string {
	return relativeDate.ReplaceAllStringFunc(text, func(match string) string {
		offset := 0
		if rest := strings.TrimPrefix(match, "@today"); rest != "" {
			offset, _ = strconv.Atoi(rest)
		}
		return today.AddDate(0, 0, offset).Format(time.DateOnly)
	})
}
