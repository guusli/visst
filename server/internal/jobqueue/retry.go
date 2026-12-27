package jobqueue

import (
	"math/rand/v2"
	"time"
)

const (
	concurrentSyncKey  = "[Sync::ConcurrentSyncError]"
	concurrentSyncWait = 30 * time.Second
	deadlockedKey      = "[ActiveRecord::Deadlocked]"
	deadlockedWait     = 3 * time.Second
	deadlockedAttempts = 5
	retryJitter        = 0.15
	maxRetries         = 25
)

// retryOnDelay is the wait plus up to 15% of it.
func retryOnDelay(wait time.Duration) time.Duration {
	return wait + time.Duration(rand.Float64()*float64(wait)*retryJitter)
}

// retryOn retries one kind of error, unless its attempts are used up (0 is
// unlimited). It reports whether the job was rescheduled.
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

// backOff retries a failed job 25 times, waiting (count**4) + 15 seconds plus
// some of rand(10 * (count + 1)).
func backOff(job *Job, now time.Time) (time.Time, bool) {
	count := 0
	if job.RetryCount != nil {
		count = *job.RetryCount + 1
	}
	job.RetryCount = &count
	if count >= maxRetries {
		return time.Time{}, false
	}
	delay := time.Duration(count*count*count*count+15)*time.Second + time.Duration(rand.IntN(10*(count+1)))*time.Second
	return now.Add(delay), true
}
