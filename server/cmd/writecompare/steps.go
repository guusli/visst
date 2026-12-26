package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/guusli/visst/server/internal/webauthn/webauthntest"
)

// Step is a request a case sends before its write, on each side, with the
// cookies the earlier responses set: the passkey options call that stores
// a challenge in the session, or a first registration before a second.
type Step struct {
	Method  string            `yaml:"method"`
	Path    string            `yaml:"path"`
	Body    any               `yaml:"body"`
	Headers map[string]string `yaml:"headers"`
	// Credential and ChallengeFrom work as on a case.
	Credential    *webauthntest.Spec `yaml:"credential"`
	ChallengeFrom *int               `yaml:"challenge_from"`
}

// beforeResult is what a side's before steps left: when the first was
// sent, their statuses, and the challenge each answered with ("" if none).
type beforeResult struct {
	started    time.Time
	statuses   []int
	challenges []string
}

// runBefore sends the case's before steps on one side, carrying the
// session cookie on in jar.
func (s *side) runBefore(ctx context.Context, c Case, token string, jar *cookieJar) (beforeResult, error) {
	result := beforeResult{started: time.Now()}
	for i, step := range c.Before {
		body, err := bodyWithCredential(step.Body, step.Credential, step.ChallengeFrom, result.challenges)
		if err != nil {
			return result, fmt.Errorf("before[%d]: %w", i, err)
		}
		headers := map[string]string{"X-CSRF-Token": token}
		for name, value := range step.Headers {
			headers[name] = value
		}
		res, err := s.do(ctx, step.Method, step.Path, body, *jar, headers)
		if err != nil {
			return result, fmt.Errorf("before[%d]: %w", i, err)
		}
		jar.update(res.header)
		result.statuses = append(result.statuses, res.status)
		result.challenges = append(result.challenges, optionsChallenge(res.body))
	}
	return result, nil
}

// addTo puts the before steps' statuses into a side's effects, so the
// sides must agree on them too.
func (b beforeResult) addTo(e effects) {
	for i, status := range b.statuses {
		e.lines[fmt.Sprintf("before[%d] response status", i)] = strconv.Itoa(status)
	}
}

func optionsChallenge(body []byte) string {
	var parsed struct {
		Options struct {
			Challenge string `json:"challenge"`
		} `json:"options"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ""
	}
	return parsed.Options.Challenge
}

// bodyWithCredential is the request body, with body.credential built by the
// software authenticator when spec is set: for the challenge of before step
// from, or of the last step that answered with one.
func bodyWithCredential(body any, spec *webauthntest.Spec, from *int, challenges []string) (string, error) {
	if spec == nil {
		return requestBody(body)
	}
	challenge, err := pickChallenge(challenges, from)
	if err != nil {
		return "", err
	}
	credential, err := webauthntest.Build(*spec, challenge)
	if err != nil {
		return "", fmt.Errorf("build credential: %w", err)
	}
	fields := map[string]any{}
	switch b := body.(type) {
	case nil:
	case map[string]any:
		for key, value := range b {
			fields[key] = value
		}
	default:
		return "", fmt.Errorf("a body with a credential must be a map, not %T", body)
	}
	fields["credential"] = credential
	return requestBody(fields)
}

func pickChallenge(challenges []string, from *int) (string, error) {
	if from != nil {
		if *from < 0 || *from >= len(challenges) {
			return "", fmt.Errorf("challenge_from %d: there are %d before steps", *from, len(challenges))
		}
		return challenges[*from], nil
	}
	for i := len(challenges) - 1; i >= 0; i-- {
		if challenges[i] != "" {
			return challenges[i], nil
		}
	}
	return "", nil
}
