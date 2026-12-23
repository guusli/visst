// Command compare sends the same GET requests to the Rails API and the Go
// API, reports where their JSON answers differ, and times both.
//
//	compare -rails http://localhost:33000 -go http://localhost:3001 \
//	  -cookie-file cookie.txt -paths paths.txt -repeat 50
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// Values that differ on every request by design.
var ignoredKeys = map[string]bool{"csrf_token": true}

type target struct {
	name    string
	baseURL string
	// host overrides the Host header.
	host string
}

type result struct {
	status int
	body   any
	took   time.Duration
}

// hostHeader, when set, is the Host both backends see, so that URLs Rails
// builds from it (invitation links) come out the same.
var hostHeader = flag.String("host", "", "Host header to send to both backends")

func main() {
	railsURL := flag.String("rails", "http://localhost:33000", "Rails base URL")
	goURL := flag.String("go", "http://localhost:3001", "Go base URL")
	cookieFile := flag.String("cookie-file", "", "file holding the Cookie header value")
	pathsFile := flag.String("paths", "", "file with one API path per line, such as /api/v1/me")
	repeat := flag.Int("repeat", 20, "timed requests per path and backend")
	flag.Parse()

	if err := run(*railsURL, *goURL, *cookieFile, *pathsFile, *repeat); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(railsURL, goURL, cookieFile, pathsFile string, repeat int) error {
	cookie, err := readTrimmed(cookieFile)
	if err != nil {
		return err
	}
	paths, err := readLines(pathsFile)
	if err != nil {
		return err
	}
	// Go gets the Host of the Rails address, as Rails gets Go's Host when Go
	// passes a request on, so URLs built from it agree.
	railsHost, err := url.Parse(railsURL)
	if err != nil {
		return fmt.Errorf("rails URL: %w", err)
	}
	rails, golang := target{name: "rails", baseURL: railsURL}, target{name: "go", baseURL: goURL, host: railsHost.Host}
	client := &http.Client{Timeout: 60 * time.Second}

	mismatches := 0
	timings := map[string][]time.Duration{}
	for _, path := range paths {
		railsResult, err := fetch(client, rails, path, cookie)
		if err != nil {
			return err
		}
		goResult, err := fetch(client, golang, path, cookie)
		if err != nil {
			return err
		}
		diffs := compareResults(railsResult, goResult)
		if len(diffs) == 0 {
			fmt.Printf("SAME  %s\n", path)
		} else {
			mismatches++
			fmt.Printf("DIFF  %s\n", path)
			for _, d := range diffs[:min(len(diffs), 15)] {
				fmt.Printf("      %s\n", d)
			}
			if len(diffs) > 15 {
				fmt.Printf("      ... %d more\n", len(diffs)-15)
			}
		}
		for _, t := range []target{rails, golang} {
			for range repeat {
				r, err := fetch(client, t, path, cookie)
				if err != nil {
					return err
				}
				timings[t.name+" "+path] = append(timings[t.name+" "+path], r.took)
			}
		}
	}
	printTimings(paths, timings)
	if mismatches > 0 {
		return fmt.Errorf("%d of %d paths differ", mismatches, len(paths))
	}
	fmt.Printf("\nall %d paths match\n", len(paths))
	return nil
}

func fetch(client *http.Client, t target, path, cookie string) (result, error) {
	req, err := http.NewRequest(http.MethodGet, t.baseURL+path, nil)
	if err != nil {
		return result{}, fmt.Errorf("%s %s: %w", t.name, path, err)
	}
	if t.host != "" {
		req.Host = t.host
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Accept", "application/json")
	if *hostHeader != "" {
		req.Host = *hostHeader
	}
	start := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return result{}, fmt.Errorf("%s %s: %w", t.name, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	took := time.Since(start)
	if err != nil {
		return result{}, fmt.Errorf("%s %s: read body: %w", t.name, path, err)
	}
	var body any
	if err := json.Unmarshal(raw, &body); err != nil {
		body = string(raw)
	}
	return result{status: resp.StatusCode, body: body, took: took}, nil
}

func compareResults(rails, golang result) []string {
	diffs := []string{}
	if rails.status != golang.status {
		diffs = append(diffs, fmt.Sprintf("status: rails %d, go %d", rails.status, golang.status))
	}
	return compareValues("$", rails.body, golang.body, diffs)
}

// compareValues walks both documents. Numbers compare by value, so Ruby's
// 10.0 and Go's 10 are the same.
func compareValues(path string, rails, golang any, diffs []string) []string {
	switch r := rails.(type) {
	case map[string]any:
		g, ok := golang.(map[string]any)
		if !ok {
			return append(diffs, fmt.Sprintf("%s: rails object, go %s", path, short(golang)))
		}
		for _, key := range unionKeys(r, g) {
			if ignoredKeys[key] {
				continue
			}
			rv, inRails := r[key]
			gv, inGo := g[key]
			switch {
			case !inGo:
				diffs = append(diffs, fmt.Sprintf("%s.%s: missing in go", path, key))
			case !inRails:
				diffs = append(diffs, fmt.Sprintf("%s.%s: only in go", path, key))
			default:
				diffs = compareValues(path+"."+key, rv, gv, diffs)
			}
		}
		return diffs
	case []any:
		g, ok := golang.([]any)
		if !ok {
			return append(diffs, fmt.Sprintf("%s: rails array, go %s", path, short(golang)))
		}
		if len(r) != len(g) {
			diffs = append(diffs, fmt.Sprintf("%s: rails %d items, go %d", path, len(r), len(g)))
		}
		for i := range min(len(r), len(g)) {
			diffs = compareValues(fmt.Sprintf("%s[%d]", path, i), r[i], g[i], diffs)
		}
		return diffs
	default:
		if !reflect.DeepEqual(rails, golang) {
			diffs = append(diffs, fmt.Sprintf("%s: rails %s, go %s", path, short(rails), short(golang)))
		}
		return diffs
	}
}

func unionKeys(a, b map[string]any) []string {
	keys := []string{}
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func short(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	if len(raw) > 80 {
		return string(raw[:77]) + "..."
	}
	return string(raw)
}

func printTimings(paths []string, timings map[string][]time.Duration) {
	fmt.Printf("\n%-45s %10s %10s %10s %10s\n", "path", "rails p50", "go p50", "rails p95", "go p95")
	for _, path := range paths {
		r, g := timings["rails "+path], timings["go "+path]
		fmt.Printf("%-45s %10s %10s %10s %10s\n", truncate(path, 45),
			percentile(r, 50), percentile(g, 50), percentile(r, 95), percentile(g, 95))
	}
}

func percentile(values []time.Duration, p int) string {
	if len(values) == 0 {
		return "-"
	}
	sorted := slices.Clone(values)
	slices.Sort(sorted)
	index := min(len(sorted)-1, len(sorted)*p/100)
	return sorted[index].Round(100 * time.Microsecond).String()
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

func readTrimmed(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func readLines(path string) ([]string, error) {
	raw, err := readTrimmed(path)
	if err != nil {
		return nil, err
	}
	lines := []string{}
	for _, line := range strings.Split(raw, "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			lines = append(lines, line)
		}
	}
	return lines, nil
}
