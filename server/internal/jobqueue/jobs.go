package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/maintenance"
	"github.com/guusli/visst/server/internal/syncs"
)

// JobType is a job class the queue runs. Each area registers its classes
// with Register from an init function in its own jobs_<area>.go file.
type JobType struct {
	Class string
	// Perform runs one execution of the job. It returns ErrDiscard (wrapped)
	// for a job that has nothing left to do, and any other error as its
	// failure.
	Perform func(ctx context.Context, run *Run) error
	// RetryOn is the class's own retry rule, checked before the general
	// ones: it reports the run time of the retry and whether the error is
	// one it retries (it counts the attempt on the job).
	RetryOn func(job *Job, err error, now time.Time) (runAt time.Time, retried bool)
}

// Run is what a job's Perform gets: the job, a connection it has to itself
// for the whole run, and the runner's parts.
type Run struct {
	Job    *Job
	Conn   *pgx.Conn
	Pool   *pgxpool.Pool
	Runner *syncs.Runner
	Queue  *Queue
	// Maintenance runs the clean-up jobs (jobs_sched.go).
	Maintenance *maintenance.Cleaner
	// Env is the process environment; CheckRequest may refuse a request to
	// an outside service (WorkerConfig).
	Env          func(string) string
	CheckRequest func(*http.Request) error
}

// ErrDiscard marks a job that has nothing left to do, such as one whose
// record is gone: it leaves the queue without a retry.
var ErrDiscard = errors.New("job discarded")

var jobTypes = map[string]JobType{}

// Register adds a job class to the queue. It panics on a class registered
// twice or a registration without Perform.
func Register(t JobType) {
	if t.Class == "" || t.Perform == nil {
		panic(fmt.Sprintf("jobqueue: incomplete registration of %q", t.Class))
	}
	if _, ok := jobTypes[t.Class]; ok {
		panic(fmt.Sprintf("jobqueue: %s registered twice", t.Class))
	}
	jobTypes[t.Class] = t
}

func jobTypeOf(class string) (JobType, error) {
	t, ok := jobTypes[class]
	if !ok {
		return JobType{}, fmt.Errorf("no handler for job class %s", class)
	}
	return t, nil
}

func decodeArgs[T any](job *Job) (T, error) {
	var args T
	if err := json.Unmarshal(job.Args, &args); err != nil {
		return args, fmt.Errorf("%s arguments: %w", job.Class, err)
	}
	return args, nil
}
