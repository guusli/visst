package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

//go:embed runner.rb
var runnerScript []byte

const (
	runnerPath   = "/tmp/importcompare_runner.rb"
	resultMarker = "IMPORTCOMPARE_RESULT "
)

// runResult is what one side's run raised: perform_sync's error message
// and perform_post_sync's ("" for none), and when it ran.
type runResult struct {
	err     string
	postErr string
	started time.Time
	ended   time.Time
}

func (r runResult) took() time.Duration { return r.ended.Sub(r.started) }

// railsRunner is one `rails runner` process in the Rails container that
// runs the syncs it is sent, so Rails boots once for all scenarios.
type railsRunner struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	results chan string
	done    chan error
}

func startRailsRunner(ctx context.Context, container string, log io.Writer) (*railsRunner, error) {
	if err := checkContainer(ctx, container); err != nil {
		return nil, err
	}
	install := exec.CommandContext(ctx, "docker", "exec", "-i", container, "sh", "-c", "cat > "+runnerPath)
	install.Stdin = bytes.NewReader(runnerScript)
	if output, err := install.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("copy the runner into %s: %w: %s", container, err, output)
	}
	cmd := exec.Command("docker", "exec", "-i", container, "bin/rails", "runner", runnerPath)
	cmd.Stderr = log
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start rails runner: %w", err)
	}
	r := &railsRunner{cmd: cmd, stdin: stdin, results: make(chan string), done: make(chan error, 1)}
	go r.readResults(stdout, log)
	ready, err := r.next(ctx, 3*time.Minute)
	if err == nil {
		err = checkReady(ready)
	}
	if err != nil {
		r.close()
		return nil, fmt.Errorf("rails runner did not start: %w", err)
	}
	return r, nil
}

// checkReady reads the runner's first answer: ready, with the Enable
// Banking base URL it uses, which must be the fake's.
func checkReady(line string) error {
	var ready struct {
		Ready   bool   `json:"ready"`
		BaseURL string `json:"base_url"`
		Fatal   string `json:"fatal"`
	}
	if err := json.Unmarshal([]byte(line), &ready); err != nil {
		return fmt.Errorf("first answer %q: %w", line, err)
	}
	if ready.Fatal != "" {
		return errors.New(ready.Fatal)
	}
	if !ready.Ready || !strings.HasSuffix(ready.BaseURL, "/"+railsSide) {
		return fmt.Errorf("the runner's Enable Banking base URL is %q, not the fake's /%s", ready.BaseURL, railsSide)
	}
	return nil
}

func checkContainer(ctx context.Context, container string) error {
	output, err := exec.CommandContext(ctx, "docker", "ps", "--filter", "name=^"+container+"$", "--format", "{{.Names}}").Output()
	if err != nil {
		return fmt.Errorf("docker ps: %w", err)
	}
	if strings.TrimSpace(string(output)) != container {
		return fmt.Errorf("container %s is not running: start it with RAILS_DB=wc_rails_split RAILS_REDIS_DB=4 writecompare/wc.sh up-eb", container)
	}
	return nil
}

func (r *railsRunner) readResults(stdout io.Reader, log io.Writer) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<16), 1<<24)
	for scanner.Scan() {
		line := scanner.Text()
		if result, ok := strings.CutPrefix(line, resultMarker); ok {
			r.results <- result
			continue
		}
		fmt.Fprintln(log, line)
	}
	r.done <- errors.Join(scanner.Err(), r.cmd.Wait(), errors.New("rails runner exited"))
}

func (r *railsRunner) next(ctx context.Context, timeout time.Duration) (string, error) {
	select {
	case result := <-r.results:
		return result, nil
	case err := <-r.done:
		return "", err
	case <-time.After(timeout):
		return "", fmt.Errorf("no answer from rails runner in %s", timeout)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (r *railsRunner) run(ctx context.Context, syncID string) (runResult, error) {
	request, err := json.Marshal(map[string]string{"sync_id": syncID})
	if err != nil {
		return runResult{}, err
	}
	result := runResult{started: time.Now()}
	if _, err := r.stdin.Write(append(request, '\n')); err != nil {
		return result, fmt.Errorf("send to rails runner: %w", err)
	}
	line, err := r.next(ctx, 10*time.Minute)
	result.ended = time.Now()
	if err != nil {
		return result, err
	}
	var answer struct {
		Error        *string `json:"error"`
		PostError    *string `json:"post_error"`
		HarnessError *string `json:"harness_error"`
	}
	if err := json.Unmarshal([]byte(line), &answer); err != nil {
		return result, fmt.Errorf("rails runner answer %q: %w", line, err)
	}
	if answer.HarnessError != nil {
		return result, fmt.Errorf("rails runner: %s", *answer.HarnessError)
	}
	result.err, result.postErr = deref(answer.Error), deref(answer.PostError)
	return result, nil
}

func (r *railsRunner) close() {
	if r == nil {
		return
	}
	if err := r.stdin.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "importcompare: close rails runner:", err)
	}
	select {
	case <-r.done:
	case <-time.After(10 * time.Second):
		if err := r.cmd.Process.Kill(); err != nil {
			fmt.Fprintln(os.Stderr, "importcompare: kill rails runner:", err)
		}
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
