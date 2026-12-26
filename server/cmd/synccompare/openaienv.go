package main

import (
	"fmt"
	"net/http"
	"strings"
)

// expand fills in a side's {{openai_base}} and the prelude's {{id:label}}.
func (c *comparison) expand(side, s string) string {
	if c.openaiFake != nil {
		s = strings.ReplaceAll(s, "{{openai_base}}", c.openaiFake.base(side))
	}
	return expandLabels(s)
}

func (c *comparison) expandSteps(side string, steps []Step) []Step {
	out := make([]Step, len(steps))
	for i, step := range steps {
		out[i] = step
		out[i].SQL = c.expand(side, step.SQL)
		out[i].PerformCategorize = c.expand(side, step.PerformCategorize)
		if step.PerformAutoCategorize != nil {
			auto := AutoCategorizeStep{Family: c.expand(side, step.PerformAutoCategorize.Family)}
			for _, id := range step.PerformAutoCategorize.IDs {
				auto.IDs = append(auto.IDs, c.expand(side, id))
			}
			out[i].PerformAutoCategorize = &auto
		}
	}
	return out
}

// goEnv is the environment Go's jobs see: the scenario's openai_env and
// SECRET_KEY_BASE, nothing of this process's own.
func (c *comparison) goEnv(name string) string {
	if name == "SECRET_KEY_BASE" {
		return c.opts.secretKeyBase
	}
	return c.expand("go", c.scenarioEnv[name])
}

// railsEnv are the docker exec variables for the Rails runner: every
// Provider::Openai variable (empty unless the scenario sets it) and the
// fake's base, the only URL its guard lets the client call.
func (c *comparison) railsEnv() []string {
	var env []string
	for _, key := range openaiEnvKeys {
		env = append(env, key+"="+c.expand("rails", c.scenarioEnv[key]))
	}
	base := ""
	if c.openaiFake != nil {
		base = c.openaiFake.base("rails")
	}
	return append(env, "SYNCCOMPARE_OPENAI_BASE="+base)
}

// checkGoRequest lets Go's jobs call the fake only.
func (c *comparison) checkGoRequest(req *http.Request) error {
	if c.openaiFake == nil || !strings.HasPrefix(req.URL.String(), c.openaiFake.base("go")+"/") {
		return fmt.Errorf("synccompare: refusing to call %s: not the fake OpenAI", req.URL.Redacted())
	}
	return nil
}
