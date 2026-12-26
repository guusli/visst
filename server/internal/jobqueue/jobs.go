package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/guusli/visst/server/internal/maintenance"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/syncs"
)

// JobType is a job class Go's queue runs. Each area registers its classes
// with Register from an init function in its own jobs_<area>.go file.
type JobType struct {
	Class string
	// Perform runs one execution of the job. It returns ErrDiscard (wrapped)
	// for a job Active Job would discard, a *syncs.HandOff for a job Rails
	// must run instead (it goes to Sidekiq as RailsArgs gives it), and any
	// other error as the job's failure.
	Perform func(ctx context.Context, run *Run) error
	// RailsArgs are perform_later's arguments for the stored ones, for
	// handing the job to Sidekiq.
	RailsArgs func(args json.RawMessage) ([]any, error)
	// FromRails, when set, turns perform_later's arguments (railsjobs
	// values: GlobalID, Hash, ...) into the stored ones: Router.Enqueue then
	// puts a job of the class on Go's queue instead of Sidekiq.
	FromRails func(args []any) (any, error)
	// RetryOn is the class's own retry_on, checked before
	// ApplicationJob's: it reports the run time of the retry and whether
	// the error is one it retries (it counts the attempt on the job).
	RetryOn func(job *Job, err error, now time.Time) (runAt time.Time, retried bool)
}

// Run is what a job's Perform gets: the job, a connection it has to itself
// for the whole run, and the runner's parts.
type Run struct {
	Job    *Job
	Conn   *pgx.Conn
	Pool   *pgxpool.Pool
	Runner *syncs.Runner
	Router *Router
	Rails  *railsjobs.Client
	// Maintenance runs the clean-up jobs (jobs_sched.go).
	Maintenance *maintenance.Cleaner
	// Env is the process environment; CheckRequest may refuse a request to
	// an outside service (WorkerConfig).
	Env          func(string) string
	CheckRequest func(*http.Request) error
}

// ErrDiscard marks a job Active Job discards (discard_on, a record
// argument that no longer exists): it leaves the queue without a retry.
var ErrDiscard = errors.New("job discarded")

var jobTypes = map[string]JobType{}

// Register adds a job class to the queue. It panics on a class registered
// twice or a registration without Perform or RailsArgs.
func Register(t JobType) {
	if t.Class == "" || t.Perform == nil || t.RailsArgs == nil {
		panic(fmt.Sprintf("jobqueue: incomplete registration of %q", t.Class))
	}
	if _, ok := jobTypes[t.Class]; ok {
		panic(fmt.Sprintf("jobqueue: %s registered twice", t.Class))
	}
	jobTypes[t.Class] = t
}

// Registered reports whether Go's queue runs the class.
func Registered(class string) bool {
	_, ok := jobTypes[class]
	return ok
}

// RegisteredClasses are the classes Go's queue runs, sorted.
func RegisteredClasses() []string {
	classes := make([]string, 0, len(jobTypes))
	for class := range jobTypes {
		classes = append(classes, class)
	}
	sort.Strings(classes)
	return classes
}

// runsInGo reports whether Router.Enqueue puts the class on Go's queue.
func runsInGo(class string) (JobType, bool) {
	t, ok := jobTypes[class]
	return t, ok && t.FromRails != nil
}

// RecordID is the id of a record argument (a GlobalID of model).
func RecordID(args []any, index int, model string) (string, error) {
	if index >= len(args) {
		return "", fmt.Errorf("argument %d missing", index)
	}
	gid, ok := args[index].(railsjobs.GlobalID)
	if !ok || gid.Model != model {
		return "", fmt.Errorf("argument %d is not a %s", index, model)
	}
	return gid.ID, nil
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

func decodeRawArgs[T any](class string, raw json.RawMessage) (T, error) {
	var args T
	if err := json.Unmarshal(raw, &args); err != nil {
		return args, fmt.Errorf("%s arguments: %w", class, err)
	}
	return args, nil
}

// ActiveJobArguments are a queued job's arguments as Active Job serializes
// them in Sidekiq.
func ActiveJobArguments(job *Job) (json.RawMessage, error) {
	jobType, err := jobTypeOf(job.Class)
	if err != nil {
		return nil, err
	}
	args, err := jobType.RailsArgs(job.Args)
	if err != nil {
		return nil, err
	}
	return railsjobs.ArgumentsJSON(args)
}

// ArgsFromRails are the stored arguments of a class Go runs for
// perform_later's arguments.
func ArgsFromRails(class string, args []any) (any, error) {
	jobType, ok := runsInGo(class)
	if !ok {
		return nil, fmt.Errorf("Go does not run %s", class)
	}
	return jobType.FromRails(args)
}
