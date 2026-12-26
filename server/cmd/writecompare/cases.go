package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/guusli/visst/server/internal/webauthn/webauthntest"
)

// Case is one write to send to both backends. See server/writecompare/README.md.
type Case struct {
	Name string `yaml:"name"`
	// Cookie names a cookie file given with -cookie name=path, or is a path
	// (relative to the cases file) of a file holding a Cookie header value.
	Cookie string `yaml:"cookie"`
	Method string `yaml:"method"`
	Path   string `yaml:"path"`
	// Body is sent as JSON; a string is sent as it is.
	Body    any               `yaml:"body"`
	Headers map[string]string `yaml:"headers"`
	// DropCookies are cookie names left out of the request after signing in,
	// such as session_token for a request without a signed-in session.
	DropCookies []string `yaml:"drop_cookies"`
	// SetupSQL runs on both copies after the reset, before the request.
	SetupSQL string `yaml:"setup_sql"`
	// AfterSignInSQL runs on both copies after signing in, for state the
	// sign-in would undo or refuse, such as an expired session.
	AfterSignInSQL string `yaml:"after_sign_in_sql"`
	// SetupRedis are Redis commands run on both Redis DBs after signing in,
	// such as a rate-limit counter: [[SET, "rate-limit:...", "10", EX, "60"]].
	SetupRedis [][]string `yaml:"setup_redis"`
	// BcryptPasswords are the passwords a bcrypt digest in the effects is
	// checked against: a digest becomes <bcrypt $2a$12$ of "password">, or
	// <bcrypt $2a$12$ of an unknown password>, since its salt is random.
	BcryptPasswords []string `yaml:"bcrypt_passwords"`
	// IgnoreColumns ("table.column") are left out of the database comparison.
	IgnoreColumns []string `yaml:"ignore_columns"`
	// IgnoreBody are paths ("details.token", "items[].id") left out of the
	// response comparison.
	IgnoreBody []string `yaml:"ignore_body"`
	// IgnorePaths are lines of the output left out of the comparison: a path
	// as writecompare prints it, * for any text, such as
	// "response set-cookie _sure_session" or "db syncs[*].window_start_date".
	IgnorePaths []string `yaml:"ignore_paths"`
	// CompareCache makes differences in Rails.cache entries fail the case;
	// by default they are only reported.
	CompareCache bool `yaml:"compare_cache"`
	// Before are requests sent on each side after signing in and before the
	// write, with the cookies they set carried on (see Step). Their effects
	// count with the write's, and their statuses are compared.
	Before []Step `yaml:"before"`
	// Credential makes body.credential a passkey credential from the
	// software authenticator (internal/webauthn/webauthntest), for the
	// challenge the before step ChallengeFrom answered with, or the last one
	// that answered with options.challenge. Each side gets the challenge it
	// made itself.
	Credential    *webauthntest.Spec `yaml:"credential"`
	ChallengeFrom *int               `yaml:"challenge_from"`

	// EnableBanking are the fake Enable Banking server's answers (needs
	// -fake-eb). What each side sent it is compared.
	EnableBanking []EnableBankingResponse `yaml:"enable_banking"`

	// GoBody and GoSetupSQL replace Body and add to SetupSQL on the Go side
	// only. They exist to check that the tool notices a different write.
	GoBody     any    `yaml:"go_body"`
	GoSetupSQL string `yaml:"go_setup_sql"`
	// ExpectDifferent inverts the result: the case passes when a difference
	// is found. For the sabotage cases that check the tool itself.
	ExpectDifferent bool `yaml:"expect_different"`
}

type caseFile struct {
	Cases []Case `yaml:"cases"`
}

func loadCases(path string) ([]Case, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read cases: %w", err)
	}
	var file caseFile
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	for i, c := range file.Cases {
		if err := c.validate(); err != nil {
			return nil, fmt.Errorf("%s case %d (%s): %w", path, i+1, c.Name, err)
		}
	}
	return file.Cases, nil
}

func (c Case) validate() error {
	switch {
	case c.Name == "":
		return fmt.Errorf("name is missing")
	case c.Cookie == "":
		return fmt.Errorf("cookie is missing")
	case c.Method == "" || c.Path == "":
		return fmt.Errorf("method and path are required")
	case !strings.HasPrefix(c.Path, "/"):
		return fmt.Errorf("path must start with /")
	}
	for _, command := range c.SetupRedis {
		if len(command) == 0 {
			return fmt.Errorf("setup_redis has an empty command")
		}
	}
	for i, step := range c.Before {
		if step.Method == "" || !strings.HasPrefix(step.Path, "/") {
			return fmt.Errorf("before[%d] needs a method and a path starting with /", i)
		}
	}
	for _, column := range c.IgnoreColumns {
		if !strings.Contains(column, ".") {
			return fmt.Errorf("ignore_columns entry %q is not table.column", column)
		}
	}
	return nil
}

// requestBody is the body for one side, JSON-encoded unless it is a string.
func requestBody(body any) (string, error) {
	switch v := body.(type) {
	case nil:
		return "", nil
	case string:
		return v, nil
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("encode body: %w", err)
	}
	return string(encoded), nil
}

func (c Case) bodyFor(side string, before beforeResult) (string, error) {
	body := c.Body
	if side == goSide && c.GoBody != nil {
		body = c.GoBody
	}
	return bodyWithCredential(body, c.Credential, c.ChallengeFrom, before.challenges)
}

func (c Case) setupFor(side string) string {
	if side == goSide && c.GoSetupSQL != "" {
		return c.SetupSQL + ";\n" + c.GoSetupSQL
	}
	return c.SetupSQL
}

// cookieFiles maps the names given with -cookie name=path.
type cookieFiles map[string]string

func (f cookieFiles) String() string { return fmt.Sprint(map[string]string(f)) }

func (f cookieFiles) Set(value string) error {
	name, path, ok := strings.Cut(value, "=")
	if !ok || name == "" || path == "" {
		return fmt.Errorf("want name=path, got %q", value)
	}
	f[name] = path
	return nil
}

func (f cookieFiles) read(name, casesPath string) (string, error) {
	path, ok := f[name]
	if !ok {
		path = name
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(casesPath), path)
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("cookie %q: %w (give it with -cookie %s=/path/to/file)", name, err, name)
	}
	return strings.TrimSpace(string(data)), nil
}
