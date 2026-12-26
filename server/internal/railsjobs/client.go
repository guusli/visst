// Package railsjobs enqueues Active Job jobs into Sidekiq exactly as Rails'
// perform_later does, so a Go write handler can leave the same work for the
// Rails Sidekiq worker as the Rails action it replaces.
//
// Rails (Active Job 8.1 with Sidekiq 8's adapter) pushes:
//
//	{"retry":true,"queue":"high_priority","wrapped":"SyncJob",
//	 "args":[{"job_class":"SyncJob","job_id":"<uuid>","provider_job_id":null,
//	   "queue_name":"high_priority","priority":null,
//	   "arguments":[{"_aj_globalid":"gid://sure/Sync/<uuid>"}],
//	   "executions":0,"exception_executions":{},"locale":"en","timezone":"UTC",
//	   "enqueued_at":"2026-12-23T17:47:01.450510260Z","scheduled_at":null}],
//	 "class":"Sidekiq::ActiveJob::Wrapper","jid":"<24 hex>",
//	 "created_at":1798048021450,"enqueued_at":1798048021450}
//
// with SADD queues <queue> and LPUSH queue:<queue> in one MULTI. A job set to
// run later goes into the sorted set "schedule" instead, scored by its run
// time in seconds, without the top-level enqueued_at.
//
// ApplicationJob sets enqueue_after_transaction_commit, so Rails pushes only
// after the request's transaction commits, and not at all if it rolls back:
// call Enqueue after Commit.
package railsjobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// DefaultApp is the GlobalID app name of this Rails app (GlobalID.app).
const DefaultApp = "sure"

const wrapperClass = "Sidekiq::ActiveJob::Wrapper"

// Job is one perform_later call.
type Job struct {
	// Class is the job class, such as "SyncJob".
	Class string
	// Queue is the class's queue_as; QueueFor knows this app's.
	Queue string
	// Args are perform_later's arguments; see Record, Hash, Kwargs and the
	// other types of this package for the Ruby values they stand for.
	Args []any
	// Locale is I18n.locale when Rails enqueues; "en" when empty.
	Locale string
	// Timezone is Time.zone.name when Rails enqueues; "UTC" when empty.
	Timezone string
	// Priority is the job's priority, which this app never sets.
	Priority *int
	// RunAt, when set, is set(wait_until:) (or now plus set(wait:)): the job
	// waits in the schedule until then. A time not after now enqueues it
	// straight away, as Sidekiq does, but scheduled_at still says RunAt.
	RunAt time.Time
}

// Enqueued identifies the pushed job: JobID is Active Job's job_id, JID is
// Sidekiq's jid (Rails' provider_job_id).
type Enqueued struct {
	JobID string
	JID   string
}

type Client struct {
	redis    redis.Cmdable
	now      func() time.Time
	newJobID func() string
	newJID   func() string
}

// New connects to the Sidekiq Redis at redisURL, the REDIS_URL Rails uses.
func New(redisURL string) (*Client, error) {
	options, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("railsjobs: parse REDIS_URL: %w", err)
	}
	return NewWithRedis(redis.NewClient(options)), nil
}

func NewWithRedis(rdb redis.Cmdable) *Client {
	return &Client{redis: rdb, now: time.Now, newJobID: newUUID, newJID: newJID}
}

// Redis is Sidekiq's Redis, for the scheduler's sidekiq-cron handover.
func (c *Client) Redis() redis.Cmdable { return c.redis }

// Close closes the Redis connection when the client opened it.
func (c *Client) Close() error {
	if closer, ok := c.redis.(interface{ Close() error }); ok {
		return closer.Close()
	}
	return nil
}

// Enqueue pushes the job as perform_later would.
func (c *Client) Enqueue(ctx context.Context, job Job) (Enqueued, error) {
	payload, enqueued, pushedAt, err := c.payload(job)
	if err != nil {
		return Enqueued{}, err
	}
	if job.RunAt.After(pushedAt) {
		err = c.schedule(ctx, payload, job.RunAt)
	} else {
		err = c.push(ctx, job.Queue, payload)
	}
	if err != nil {
		return Enqueued{}, fmt.Errorf("railsjobs: enqueue %s: %w", job.Class, err)
	}
	return enqueued, nil
}

func (c *Client) push(ctx context.Context, queue string, payload []byte) error {
	_, err := c.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.SAdd(ctx, "queues", queue)
		pipe.LPush(ctx, "queue:"+queue, payload)
		return nil
	})
	return err
}

func (c *Client) schedule(ctx context.Context, payload []byte, runAt time.Time) error {
	_, err := c.redis.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		pipe.ZAdd(ctx, "schedule", redis.Z{Score: epochSeconds(runAt), Member: payload})
		return nil
	})
	return err
}

// payload reads the clock three times, as Rails does: Active Job stamps
// enqueued_at when it serializes the job, Sidekiq created_at when its client
// takes the job and enqueued_at as it pushes it.
func (c *Client) payload(job Job) ([]byte, Enqueued, time.Time, error) {
	if job.Class == "" || job.Queue == "" {
		return nil, Enqueued{}, time.Time{}, fmt.Errorf("railsjobs: a job needs Class and Queue")
	}
	arguments, err := serializeArguments(job.Args)
	if err != nil {
		return nil, Enqueued{}, time.Time{}, fmt.Errorf("railsjobs: %s: %w", job.Class, err)
	}
	enqueued := Enqueued{JobID: c.newJobID(), JID: c.newJID()}
	data := activeJobData(job, enqueued.JobID, arguments, c.now())
	createdAt := c.now()
	pushedAt := c.now()
	encoded, err := encodeJSON(sidekiqPayload(job, data, enqueued.JID, createdAt, pushedAt))
	if err != nil {
		return nil, Enqueued{}, time.Time{}, fmt.Errorf("railsjobs: %s: %w", job.Class, err)
	}
	return encoded, enqueued, pushedAt, nil
}

// activeJobData is ActiveJob::Core#serialize.
func activeJobData(job Job, jobID string, arguments []any, now time.Time) object {
	var priority any
	if job.Priority != nil {
		priority = *job.Priority
	}
	var scheduledAt any
	if !job.RunAt.IsZero() {
		scheduledAt = rubyISO8601(job.RunAt.UTC(), true)
	}
	return object{
		{"job_class", job.Class},
		{"job_id", jobID},
		{"provider_job_id", nil},
		{"queue_name", job.Queue},
		{"priority", priority},
		{"arguments", arguments},
		{"executions", 0},
		{"exception_executions", object{}},
		{"locale", orDefault(job.Locale, "en")},
		{"timezone", orDefault(job.Timezone, "UTC")},
		{"enqueued_at", rubyISO8601(now.UTC(), true)},
		{"scheduled_at", scheduledAt},
	}
}

func sidekiqPayload(job Job, data object, jid string, createdAt, pushedAt time.Time) object {
	payload := object{
		{"retry", true},
		{"queue", job.Queue},
		{"wrapped", job.Class},
		{"args", []any{data}},
		{"class", wrapperClass},
		{"jid", jid},
		{"created_at", createdAt.UnixMilli()},
	}
	if !job.RunAt.After(pushedAt) {
		payload = append(payload, member{"enqueued_at", pushedAt.UnixMilli()})
	}
	return payload
}

// epochSeconds is Time#to_f, which divides the nanoseconds as a double by
// 1e9 (rounding twice, so not always the double nearest the exact time).
func epochSeconds(t time.Time) float64 {
	return float64(t.UnixNano()) / 1e9
}

func orDefault(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}

func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("railsjobs: read random bytes: %v", err))
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func newJID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("railsjobs: read random bytes: %v", err))
	}
	return hex.EncodeToString(b[:])
}

// SetIfAbsent is SET key value NX EX ttl in Sidekiq's Redis, as Rails code
// does with Sidekiq.redis for guards: true when the key was set.
func (c *Client) SetIfAbsent(ctx context.Context, key, value string, ttl time.Duration) (bool, error) {
	set, err := c.redis.SetNX(ctx, key, value, ttl).Result()
	if err != nil {
		return false, fmt.Errorf("railsjobs: SET %s NX: %w", key, err)
	}
	return set, nil
}
