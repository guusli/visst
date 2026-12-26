package main

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// Scenario is a setup and the steps both sides run after it.
type Scenario struct {
	Name     string `yaml:"name"`
	SetupSQL string `yaml:"setup_sql"`
	Steps    []Step `yaml:"steps"`
	// ExpectHandOff lists sync ids Go must hand to Rails' Sidekiq (a SyncJob
	// in Go's Redis DB) instead of queueing them itself.
	ExpectHandOff []string `yaml:"expect_hand_off"`
	// ExpectGoQueued lists sync ids that must be on Go's queue at the end.
	ExpectGoQueued []string `yaml:"expect_go_queued"`
	// EnableBanking are the fake Enable Banking's answers for the
	// scenario's item syncs (needs -fake-eb).
	EnableBanking []ebAnswer `yaml:"enable_banking"`
	// Frankfurter are the fake Frankfurter's answers; every request either
	// side sends it is compared.
	Frankfurter []fxAnswer `yaml:"frankfurter"`
	// OpenAI are the fake OpenAI's answers, in order (needs -fake-openai).
	OpenAI []openaiAnswer `yaml:"openai"`
	// OpenAIEnv are Provider::Openai's environment variables for both sides
	// (the others are empty); {{openai_base}} is the side's fake.
	OpenAIEnv map[string]string `yaml:"openai_env"`
}

// openaiEnvKeys are the variables Provider::Openai and Setting read.
var openaiEnvKeys = []string{"OPENAI_ACCESS_TOKEN", "OPENAI_URI_BASE", "OPENAI_MODEL", "LLM_JSON_MODE",
	"OPENAI_REQUEST_TIMEOUT", "LLM_MAX_ITEMS_PER_CALL", "OPENAI_EXTRA_HEADERS"}

// Step is one action, run on each side.
type Step struct {
	// Perform is SyncJob.perform_now(Sync.find(id)).
	Perform string `yaml:"perform" json:"perform,omitempty"`
	// PerformQueued runs the queued SyncJob and EntryScheduledSyncJob jobs
	// that are due, and those they enqueue, until none is left.
	PerformQueued bool `yaml:"perform_queued" json:"perform_queued,omitempty"`
	// RunScheduled runs the scheduled ones too, as if their time had come.
	RunScheduled bool `yaml:"run_scheduled" json:"run_scheduled,omitempty"`
	// GoWorker runs Go's due jobs only; on Rails it does nothing, as if
	// Sidekiq had not got to its queue yet. It shows what Go's runner does
	// with a job it must hand to Rails at run time.
	GoWorker bool `yaml:"go_worker" json:"go_worker,omitempty"`
	// PerformJob runs a job as Sidekiq runs its payload
	// (ActiveJob::Base.execute): retry_on and discard_on apply, other
	// errors raise. Go runs it with its worker's PerformNow.
	PerformJob *JobStep `yaml:"perform_job" json:"perform_job,omitempty"`
	// Enqueue is SyncJob.perform_later(Sync.find(id)): Go routes it to its
	// queue or to Rails' Sidekiq.
	Enqueue string `yaml:"enqueue" json:"enqueue,omitempty"`
	// ScheduleEntrySync is EntryScheduledSyncJob.schedule_for(Entry.find(id)).
	ScheduleEntrySync string `yaml:"schedule_entry_sync" json:"schedule_entry_sync,omitempty"`
	// Cancel is Sync#request_cancel!.
	Cancel string `yaml:"cancel" json:"cancel,omitempty"`
	// SQL runs on the side's copy ({{openai_base}} and {{id:label}}
	// expanded); Rails clears its settings cache after it.
	SQL string `yaml:"sql" json:"sql,omitempty"`
	// PerformCategorize is CategorizeTransactionsJob.perform_now(Family.find(id)).
	PerformCategorize string `yaml:"perform_categorize" json:"perform_categorize,omitempty"`
	// PerformAutoCategorize is AutoCategorizeJob.perform_now(family, ids).
	PerformAutoCategorize *AutoCategorizeStep `yaml:"perform_auto_categorize" json:"perform_auto_categorize,omitempty"`
	// HoldLock takes a syncable's execution lock on another connection, as
	// a sync running elsewhere holds it; ReleaseLocks gives it back.
	HoldLock     *LockTarget `yaml:"hold_lock" json:"hold_lock,omitempty"`
	ReleaseLocks bool        `yaml:"release_locks" json:"release_locks,omitempty"`
	// ImportMarketData is ImportMarketDataJob.perform_now(opts);
	// EnqueueImportMarketData is perform_later (Go's queue on Go's side).
	ImportMarketData        *MarketDataOptions `yaml:"import_market_data" json:"import_market_data,omitempty"`
	EnqueueImportMarketData *MarketDataOptions `yaml:"enqueue_import_market_data" json:"enqueue_import_market_data,omitempty"`
	// RefreshRates is ExchangeRate::BalanceRefresh.enqueue for these stored
	// rates (their created_at as stored_at): ExchangeRateBalanceRefreshJob.
	RefreshRates []RateKey `yaml:"refresh_rates" json:"refresh_rates,omitempty"`
	// Request is sent to each side's server (Rails, and Go with GO_JOBS=1).
	// Go's runner then runs what it enqueued; Rails' jobs run with the next
	// perform_queued step.
	Request *Request `yaml:"request" json:"-"`
}

type AutoCategorizeStep struct {
	Family string   `yaml:"family" json:"family"`
	IDs    []string `yaml:"ids" json:"ids"`
}

// JobStep is a job class with its arguments: Family is a family record
// argument (by id, which need not exist).
type JobStep struct {
	Class    string `yaml:"class" json:"class"`
	Family   string `yaml:"family" json:"family,omitempty"`
	Timezone string `yaml:"timezone" json:"timezone,omitempty"`
}

type MarketDataOptions struct {
	Mode       string `yaml:"mode" json:"mode"`
	ClearCache bool   `yaml:"clear_cache" json:"clear_cache"`
}

type RateKey struct {
	From string `yaml:"from" json:"from"`
	To   string `yaml:"to" json:"to"`
	Date string `yaml:"date" json:"date"`
}

type LockTarget struct {
	Type string `yaml:"type" json:"type"`
	ID   string `yaml:"id" json:"id"`
}

type Request struct {
	Method string `yaml:"method"`
	Path   string `yaml:"path"`
	Body   any    `yaml:"body"`
}

func (s Step) railsOnly() bool { return s.Request == nil }

func loadScenarios(path string) ([]Scenario, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file struct {
		Scenarios []Scenario `yaml:"scenarios"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for i, scenario := range file.Scenarios {
		if scenario.Name == "" {
			return nil, fmt.Errorf("%s: scenario %d has no name", path, i)
		}
	}
	return file.Scenarios, nil
}
