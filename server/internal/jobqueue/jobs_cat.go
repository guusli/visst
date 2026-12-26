package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/guusli/visst/server/internal/categorize"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// The categorization jobs: CategorizeTransactionsJob (after every family
// sync) and AutoCategorizeJob (its AI batches, and the uncategorized
// page's button).
const (
	CategorizeTransactionsJobClass = "CategorizeTransactionsJob"
	AutoCategorizeJobClass         = "AutoCategorizeJob"
	// AutoCategorizeJob: retry_on Provider::Openai::RetryableError,
	// wait: :polynomially_longer, attempts: 5.
	openaiRetryKey      = "[Provider::Openai::RetryableError]"
	openaiRetryAttempts = 5
)

// CategorizeTransactionsJobArgs are CategorizeTransactionsJob's arguments.
type CategorizeTransactionsJobArgs struct {
	FamilyID string `json:"family_id"`
}

// AutoCategorizeJobArgs are AutoCategorizeJob's arguments.
type AutoCategorizeJobArgs struct {
	FamilyID       string   `json:"family_id"`
	TransactionIDs []string `json:"transaction_ids"`
}

func init() {
	Register(JobType{
		Class: CategorizeTransactionsJobClass, Perform: performCategorizeTransactions,
		RailsArgs: categorizeTransactionsRailsArgs, FromRails: categorizeTransactionsFromRails,
	})
	Register(JobType{
		Class: AutoCategorizeJobClass, Perform: performAutoCategorize,
		RailsArgs: autoCategorizeRailsArgs, FromRails: autoCategorizeFromRails, RetryOn: retryOnOpenAI,
	})
}

func categorizeJob(run *Run, familyID string) (categorize.Env, categorize.Job) {
	zone := syncs.Zone{Location: time.UTC, Name: "UTC"}
	if run.Router != nil && run.Router.zones != nil {
		zone = run.Router.zones(&run.Job.Timezone)
	}
	return categorize.Env{Getenv: run.Env, CheckRequest: run.CheckRequest}, categorize.Job{FamilyID: familyID, Location: zone.Location}
}

func performCategorizeTransactions(ctx context.Context, run *Run) error {
	args, err := decodeArgs[CategorizeTransactionsJobArgs](run.Job)
	if err != nil {
		return err
	}
	env, job := categorizeJob(run, args.FamilyID)
	result, err := categorize.CategorizeNewTransactions(ctx, run.Conn, env, job)
	if err != nil {
		return categorizeOutcome(err)
	}
	if !result.Queue {
		return nil
	}
	return enqueueAutoCategorize(ctx, run, args.FamilyID, result.AutoCategorize)
}

func performAutoCategorize(ctx context.Context, run *Run) error {
	args, err := decodeArgs[AutoCategorizeJobArgs](run.Job)
	if err != nil {
		return err
	}
	env, job := categorizeJob(run, args.FamilyID)
	result, err := categorize.AutoCategorize(ctx, run.Conn, env, job, args.TransactionIDs)
	var failure *categorize.ProviderError
	if errors.As(err, &failure) {
		return openaiFailure(ctx, run, env, args, failure)
	}
	if err != nil {
		return categorizeOutcome(err)
	}
	if len(result.Rest) == 0 {
		return nil
	}
	return enqueueAutoCategorize(ctx, run, args.FamilyID, result.Rest)
}

// openaiFailure is AutoCategorizeJob's discard_on Provider::Openai::Error
// and retry_on RetryableError, each logging the failure (log_failure) when
// the job ends: a retryable error is left to retryOnOpenAI until its last
// attempt.
func openaiFailure(ctx context.Context, run *Run, env categorize.Env, args AutoCategorizeJobArgs, failure *categorize.ProviderError) error {
	if failure.Retryable() && run.Job.ExceptionExecutions[openaiRetryKey]+1 < openaiRetryAttempts {
		return failure
	}
	categorize.LogFailure(ctx, run.Conn, env, args.FamilyID, failure, len(args.TransactionIDs))
	if failure.Retryable() {
		return nil
	}
	return fmt.Errorf("%w: %s: %s", ErrDiscard, failure.Class, failure.Message)
}

// retryOnOpenAI reschedules a RetryableError polynomially longer:
// executions**4 plus up to 15% of it, plus 2 seconds.
func retryOnOpenAI(job *Job, err error, now time.Time) (time.Time, bool) {
	var failure *categorize.ProviderError
	if !errors.As(err, &failure) || !failure.Retryable() {
		return time.Time{}, false
	}
	if job.ExceptionExecutions == nil {
		job.ExceptionExecutions = map[string]int{}
	}
	job.ExceptionExecutions[openaiRetryKey]++
	job.Executions++
	return now.Add(polynomiallyLonger(job.ExceptionExecutions[openaiRetryKey])), true
}

func polynomiallyLonger(executions int) time.Duration {
	delay := float64(executions * executions * executions * executions)
	return time.Duration((delay + rand.Float64()*delay*retryJitter + 2) * float64(time.Second))
}

func categorizeOutcome(err error) error {
	var handOff categorize.HandOff
	switch {
	case errors.Is(err, categorize.ErrFamilyNotFound):
		return fmt.Errorf("%w: %w", ErrDiscard, err)
	case errors.As(err, &handOff):
		return &syncs.HandOff{Reason: handOff.Reason}
	}
	return err
}

// enqueueAutoCategorize is AutoCategorizeJob.perform_later(family, ids) in
// the job's zone.
func enqueueAutoCategorize(ctx context.Context, run *Run, familyID string, ids []string) error {
	_, err := run.Router.Enqueue(ctx, railsjobs.Job{
		Class: AutoCategorizeJobClass, Queue: "low_priority", Timezone: run.Job.Timezone,
		Args: []any{railsjobs.Record("Family", familyID), ids},
	})
	return err
}

func categorizeTransactionsRailsArgs(raw json.RawMessage) ([]any, error) {
	args, err := decodeRawArgs[CategorizeTransactionsJobArgs](CategorizeTransactionsJobClass, raw)
	if err != nil {
		return nil, err
	}
	return []any{railsjobs.Record("Family", args.FamilyID)}, nil
}

func categorizeTransactionsFromRails(args []any) (any, error) {
	familyID, err := RecordID(args, 0, "Family")
	if err != nil {
		return nil, err
	}
	return CategorizeTransactionsJobArgs{FamilyID: familyID}, nil
}

func autoCategorizeRailsArgs(raw json.RawMessage) ([]any, error) {
	args, err := decodeRawArgs[AutoCategorizeJobArgs](AutoCategorizeJobClass, raw)
	if err != nil {
		return nil, err
	}
	ids := make([]any, len(args.TransactionIDs))
	for i, id := range args.TransactionIDs {
		ids[i] = id
	}
	return []any{railsjobs.Record("Family", args.FamilyID), ids}, nil
}

func autoCategorizeFromRails(args []any) (any, error) {
	familyID, err := RecordID(args, 0, "Family")
	if err != nil {
		return nil, err
	}
	if len(args) != 2 {
		return nil, fmt.Errorf("AutoCategorizeJob takes a family and transaction ids, not %d arguments", len(args))
	}
	var ids []string
	switch list := args[1].(type) {
	case []string:
		ids = list
	case []any:
		for _, item := range list {
			id, ok := item.(string)
			if !ok {
				return nil, fmt.Errorf("AutoCategorizeJob transaction id %v is not a string", item)
			}
			ids = append(ids, id)
		}
	default:
		return nil, fmt.Errorf("AutoCategorizeJob transaction ids are %T", args[1])
	}
	return AutoCategorizeJobArgs{FamilyID: familyID, TransactionIDs: ids}, nil
}
