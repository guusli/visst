package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"time"

	"github.com/guusli/visst/server/internal/categorize"
	"github.com/guusli/visst/server/internal/jobs"
	"github.com/guusli/visst/server/internal/syncs"
)

const (
	openaiRetryKey      = "[Provider::Openai::RetryableError]"
	openaiRetryAttempts = 5
)

func init() {
	Register(JobType{Class: jobs.CategorizeNew, Perform: performCategorizeTransactions})
	Register(JobType{Class: jobs.AutoCategorize, Perform: performAutoCategorize, RetryOn: retryOnOpenAI})
}

func categorizeJob(run *Run, familyID string) (categorize.Env, categorize.Job) {
	zone := syncs.Zone{Location: time.UTC, Name: "UTC"}
	if run.Queue != nil && run.Queue.zones != nil {
		zone = run.Queue.zones(&run.Job.Timezone)
	}
	return categorize.Env{Getenv: run.Env, CheckRequest: run.CheckRequest}, categorize.Job{FamilyID: familyID, Location: zone.Location}
}

func performCategorizeTransactions(ctx context.Context, run *Run) error {
	args, err := decodeArgs[jobs.FamilyArgs](run.Job)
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
	args, err := decodeArgs[jobs.AutoCategorizeArgs](run.Job)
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

// openaiFailure logs the failure when the job ends: a retryable error is
// left to retryOnOpenAI until its last attempt.
func openaiFailure(ctx context.Context, run *Run, env categorize.Env, args jobs.AutoCategorizeArgs, failure *categorize.ProviderError) error {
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
	if errors.Is(err, categorize.ErrFamilyNotFound) {
		return fmt.Errorf("%w: %w", ErrDiscard, err)
	}
	return err
}

func enqueueAutoCategorize(ctx context.Context, run *Run, familyID string, ids []string) error {
	return run.Queue.Enqueue(ctx, jobs.Job{
		Class: jobs.AutoCategorize, Timezone: run.Job.Timezone,
		Args: jobs.AutoCategorizeArgs{FamilyID: familyID, TransactionIDs: ids},
	})
}
