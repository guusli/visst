package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type railsRun struct {
	AccountID       string  `json:"account_id"`
	WindowStartDate *string `json:"window_start_date"`
}

type railsResult struct {
	AccountID       string  `json:"account_id"`
	WindowStartDate *string `json:"window_start_date"`
	Today           string  `json:"today"`
	Seconds         float64 `json:"seconds"`
	Error           *string `json:"error"`
}

// railsRunner runs runner.rb in the Rails container under comparison, or in
// a one-off container made from a template container's image and
// environment (as writecompare/wc.sh starts its Rails). The environment is
// passed by name, so secrets stay out of argv and output.
type railsRunner struct {
	opts    options
	tempDir string
}

func newRailsRunner(opts options) (*railsRunner, error) {
	dir, err := os.MkdirTemp("", "balancecompare")
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "runner.rb"), runnerScript, 0o644); err != nil {
		return nil, err
	}
	return &railsRunner{opts: opts, tempDir: dir}, nil
}

func (r *railsRunner) close() { os.RemoveAll(r.tempDir) }

func (r *railsRunner) materialize(runs []railsRun) ([]railsResult, error) {
	payload, err := json.Marshal(runs)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(r.tempDir, "runs.json"), payload, 0o644); err != nil {
		return nil, err
	}
	var output []byte
	if r.opts.railsContainer != "" {
		output, err = r.execInContainer()
	} else {
		output, err = r.runOneOff()
	}
	if err != nil {
		return nil, err
	}
	return parseResults(output, len(runs))
}

const containerDir = "/tmp/balancecompare"

func (r *railsRunner) execInContainer() ([]byte, error) {
	name := r.opts.railsContainer
	if err := r.copyInto(name); err != nil {
		return nil, err
	}
	return docker(nil, "exec", name, "bin/rails", "runner", containerDir+"/runner.rb", containerDir+"/runs.json")
}

func (r *railsRunner) copyInto(container string) error {
	_, err := docker(nil, "cp", r.tempDir+"/.", container+":"+containerDir)
	return err
}

func (r *railsRunner) runOneOff() ([]byte, error) {
	template := r.opts.railsTemplate
	image, err := dockerOutput("inspect", "-f", "{{.Config.Image}}", template)
	if err != nil {
		return nil, err
	}
	network, err := dockerOutput("inspect", "-f", `{{range $name, $_ := .NetworkSettings.Networks}}{{$name}}{{"\n"}}{{end}}`, template)
	if err != nil {
		return nil, err
	}
	env, err := templateEnv(template, image)
	if err != nil {
		return nil, err
	}
	env = append(env, "DATABASE_URL="+r.opts.railsRunDBURL, "REDIS_URL="+r.opts.railsRunRedis)
	args := []string{"create", "--network", strings.Split(network, "\n")[0]}
	for _, kv := range env {
		args = append(args, "-e", strings.SplitN(kv, "=", 2)[0])
	}
	args = append(args, image, "bin/rails", "runner", containerDir+"/runner.rb", containerDir+"/runs.json")
	id, err := docker(env, args...)
	if err != nil {
		return nil, err
	}
	container := strings.TrimSpace(string(id))
	defer docker(nil, "rm", "-f", container)
	if err := r.copyInto(container); err != nil {
		return nil, err
	}
	return docker(nil, "start", "-a", container)
}

// templateEnv is the template container's environment that its image does
// not set, without DATABASE_URL and REDIS_URL (wc.sh's template_env).
func templateEnv(template, image string) ([]string, error) {
	containerEnv, err := dockerOutput("inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", template)
	if err != nil {
		return nil, err
	}
	imageEnv, err := dockerOutput("inspect", "-f", "{{range .Config.Env}}{{println .}}{{end}}", image)
	if err != nil {
		return nil, err
	}
	fromImage := map[string]bool{}
	for _, line := range strings.Split(imageEnv, "\n") {
		fromImage[line] = true
	}
	var env []string
	for _, line := range strings.Split(containerEnv, "\n") {
		if line == "" || fromImage[line] || strings.HasPrefix(line, "DATABASE_URL=") || strings.HasPrefix(line, "REDIS_URL=") {
			continue
		}
		env = append(env, line)
	}
	return env, nil
}

func dockerOutput(args ...string) (string, error) {
	out, err := docker(nil, args...)
	return strings.TrimSpace(string(out)), err
}

// docker runs the docker CLI with extra environment variables; on failure
// the error carries the last lines of its output, never the environment.
func docker(env []string, args ...string) ([]byte, error) {
	cmd := exec.Command("docker", args...)
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("docker %s: %w\n%s", args[0], err, tail(stderr.String()+stdout.String(), 15))
	}
	return stdout.Bytes(), nil
}

func tail(s string, lines int) string {
	all := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(all) > lines {
		all = all[len(all)-lines:]
	}
	return strings.Join(all, "\n")
}

func parseResults(output []byte, expected int) ([]railsResult, error) {
	var results []railsResult
	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 1<<20), 1<<24)
	for scanner.Scan() {
		line, ok := strings.CutPrefix(scanner.Text(), "BALANCE_RESULT ")
		if !ok {
			continue
		}
		var result railsResult
		if err := json.Unmarshal([]byte(line), &result); err != nil {
			return nil, fmt.Errorf("runner output %q: %w", line, err)
		}
		results = append(results, result)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(results) != expected {
		return nil, fmt.Errorf("Rails reported %d of %d runs:\n%s", len(results), expected, tail(string(output), 15))
	}
	return results, nil
}

func (r railsResult) duration() time.Duration {
	return time.Duration(r.Seconds * float64(time.Second))
}
