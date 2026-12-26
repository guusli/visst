package jobqueue

import (
	"math/rand/v2"
	"time"
)

const (
	// SyncJob: retry_on Sync::ConcurrentSyncError, wait: 30.seconds, attempts: :unlimited.
	concurrentSyncKey  = "[Sync::ConcurrentSyncError]"
	concurrentSyncWait = 30 * time.Second
	// ApplicationJob: retry_on ActiveRecord::Deadlocked (3 s, 5 attempts).
	deadlockedKey      = "[ActiveRecord::Deadlocked]"
	deadlockedWait     = 3 * time.Second
	deadlockedAttempts = 5
	// Active Job's retry_jitter.
	retryJitter = 0.15
	// Sidekiq's default retry count for "retry": true.
	sidekiqMaxRetries = 25
)

// retryOnDelay is Active Job's determine_delay for a fixed wait:
// wait plus up to 15% jitter.
func retryOnDelay(wait time.Duration) time.Duration {
	return wait + time.Duration(rand.Float64()*float64(wait)*retryJitter)
}

// retryOn is Active Job's retry_on for one exception class: the job is
// enqueued again with executions counted, unless its attempts are used up
// (attempts 0 is unlimited). It reports whether the job was rescheduled.
func retryOn(job *Job, key string, wait time.Duration, attempts int, now time.Time) (time.Time, bool) {
	if job.ExceptionExecutions == nil {
		job.ExceptionExecutions = map[string]int{}
	}
	job.ExceptionExecutions[key]++
	if attempts > 0 && job.ExceptionExecutions[key] >= attempts {
		return time.Time{}, false
	}
	job.Executions++
	return now.Add(retryOnDelay(wait)), true
}

// sidekiqRetry is Sidekiq's retry of a job whose error escaped Active Job:
// retry_count from 0, (count**4) + 15 seconds plus rand(10 * (count + 1)),
// dead after 25 retries.
func sidekiqRetry(job *Job, now time.Time) (time.Time, bool) {
	count := 0
	if job.RetryCount != nil {
		count = *job.RetryCount + 1
	}
	job.RetryCount = &count
	if count >= sidekiqMaxRetries {
		return time.Time{}, false
	}
	delay := time.Duration(count*count*count*count+15)*time.Second + time.Duration(rand.IntN(10*(count+1)))*time.Second
	return now.Add(delay), true
}
