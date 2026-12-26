package jobqueue

import (
	"testing"
	"time"
)

func TestRetryOnConcurrentSyncIsUnlimited(t *testing.T) {
	now := time.Now()
	job := &Job{}
	for i := 1; i <= 200; i++ {
		at, retried := retryOn(job, concurrentSyncKey, concurrentSyncWait, 0, now)
		if !retried {
			t.Fatalf("attempt %d not retried", i)
		}
		if delay := at.Sub(now); delay < 30*time.Second || delay > 34500*time.Millisecond {
			t.Fatalf("delay %v outside 30 s plus 15%% jitter", delay)
		}
	}
	if job.Executions != 200 || job.ExceptionExecutions[concurrentSyncKey] != 200 {
		t.Errorf("executions %d, exception executions %v", job.Executions, job.ExceptionExecutions)
	}
}

func TestRetryOnDeadlockStopsAfterFiveAttempts(t *testing.T) {
	job := &Job{}
	for i := 1; i < deadlockedAttempts; i++ {
		if _, retried := retryOn(job, deadlockedKey, deadlockedWait, deadlockedAttempts, time.Now()); !retried {
			t.Fatalf("attempt %d not retried", i)
		}
	}
	if _, retried := retryOn(job, deadlockedKey, deadlockedWait, deadlockedAttempts, time.Now()); retried {
		t.Error("fifth deadlock retried")
	}
}

func TestSidekiqRetryDelaysAndDeath(t *testing.T) {
	now := time.Now()
	job := &Job{}
	for count := 0; count < sidekiqMaxRetries; count++ {
		at, retried := sidekiqRetry(job, now)
		if !retried {
			t.Fatalf("retry %d: job died early", count)
		}
		base := time.Duration(count*count*count*count+15) * time.Second
		jitter := time.Duration(10*(count+1)) * time.Second
		if delay := at.Sub(now); delay < base || delay >= base+jitter {
			t.Fatalf("retry %d: delay %v not in [%v, %v)", count, delay, base, base+jitter)
		}
		if *job.RetryCount != count {
			t.Fatalf("retry_count %d, want %d", *job.RetryCount, count)
		}
	}
	if _, retried := sidekiqRetry(job, now); retried {
		t.Error("job retried past Sidekiq's 25 retries")
	}
}
