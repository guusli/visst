// Command schedhandover checks the handover of the scheduled jobs between
// sidekiq-cron (Rails' Sidekiq) and Go's scheduler, against a real
// sidekiq-cron in the Rails container and a Redis DB of its own: Sidekiq's
// boot creates the jobs, Go takes them over (disabled in sidekiq-cron), a
// Sidekiq reboot and a schedule change in the settings keep them disabled,
// each tick is enqueued once across Go processes, restarts and a
// sidekiq-cron that still has a job enabled, the payload of a job Go pushes
// into Sidekiq is sidekiq-cron's, and the release gives the jobs back. See
// the "Scheduler" section of server/README.md.
package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/guusli/visst/server/internal/api"
	"github.com/guusli/visst/server/internal/jobqueue"
	"github.com/guusli/visst/server/internal/railsjobs"
	"github.com/guusli/visst/server/internal/scheduler"
	"github.com/guusli/visst/server/internal/syncs"
)

//go:embed handover.rb
var handoverScript []byte

type options struct {
	railsContainer string
	railsRedis     string
	redis          string
	goDB           string
	cronScheduler  string
}

func main() {
	var opts options
	flag.StringVar(&opts.railsContainer, "rails-container", "visst-wc-rails-transfer", "a Rails container (its image's sidekiq-cron)")
	flag.StringVar(&opts.railsRedis, "rails-redis", "redis://visst-spike-redis:6379/15", "the Redis DB as the Rails container reaches it")
	flag.StringVar(&opts.redis, "redis", "redis://localhost:36379/15", "the same Redis DB as this host reaches it (emptied first)")
	flag.StringVar(&opts.goDB, "go-db", "postgres://visst:spike@localhost:55432/wc_go_transfer?sslmode=disable", "a database for Go's queue and schedule (its go_jobs rows are emptied)")
	flag.StringVar(&opts.cronScheduler, "cron-scheduler", "../app/services/cron_scheduler.rb", "this checkout's CronScheduler, loaded over the image's")
	flag.Parse()
	if err := run(context.Background(), opts); err != nil {
		fmt.Fprintln(os.Stderr, "schedhandover:", err)
		os.Exit(1)
	}
}

type check struct {
	rdb     *redis.Client
	pool    *pgxpool.Pool
	router  *jobqueue.Router
	opts    options
	failed  bool
	tempDir string
}

func run(ctx context.Context, opts options) error {
	redisOptions, err := redis.ParseURL(opts.redis)
	if err != nil {
		return err
	}
	if redisOptions.DB == 0 {
		return errors.New("refusing Redis DB 0")
	}
	c := &check{rdb: redis.NewClient(redisOptions), opts: opts}
	defer c.rdb.Close()
	if c.pool, err = pgxpool.New(ctx, opts.goDB); err != nil {
		return err
	}
	defer c.pool.Close()
	if err := c.setUp(ctx); err != nil {
		return err
	}
	defer os.RemoveAll(c.tempDir)
	defer c.cleanGoJobs(context.Background())
	if err := c.steps(ctx); err != nil {
		return err
	}
	if c.failed {
		return errors.New("some checks failed")
	}
	fmt.Println("all checks pass")
	return nil
}

func (c *check) setUp(ctx context.Context) error {
	if err := c.rdb.FlushDB(ctx).Err(); err != nil {
		return err
	}
	if err := jobqueue.EnsureSchema(ctx, c.pool); err != nil {
		return err
	}
	if err := scheduler.EnsureSchema(ctx, c.pool); err != nil {
		return err
	}
	if err := c.cleanGoJobs(ctx); err != nil {
		return err
	}
	rails := railsjobs.NewWithRedis(c.rdb)
	c.router, _ = jobqueue.New(c.pool, rails, syncs.Config{Zones: api.FamilyZone}, jobqueue.WorkerConfig{})
	var err error
	if c.tempDir, err = os.MkdirTemp("", "schedhandover"); err != nil {
		return err
	}
	return os.Chmod(c.tempDir, 0o755)
}

func (c *check) cleanGoJobs(ctx context.Context) error {
	_, err := c.pool.Exec(ctx, `TRUNCATE go_jobs.schedule; TRUNCATE go_jobs.jobs`)
	return err
}

func (c *check) steps(ctx context.Context) error {
	owned := scheduler.OwnedNames()
	booted, err := c.rails(ctx, map[string]any{"op": "boot"})
	if err != nil {
		return err
	}
	statuses := booted[0].Statuses
	c.expect(len(statuses) == len(owned)+1, "Sidekiq's boot creates the schedule: %v", statuses)
	c.expectStatuses(statuses, "enabled", "before the takeover")

	// An admin disabled clean_sessions in Sidekiq's web UI before Go took
	// over: the release must leave it disabled.
	if err := c.rdb.HSet(ctx, "cron_job:default:clean_sessions", "status", "disabled").Err(); err != nil {
		return err
	}
	disabled, err := scheduler.Take(ctx, c.rdb, owned)
	if err != nil {
		return err
	}
	c.expect(disabled == len(owned)-1, "Go's takeover disables the %d enabled jobs (%d)", len(owned)-1, disabled)
	if err := c.checkTakenOver(ctx, "after Go's takeover"); err != nil {
		return err
	}

	if err := c.rdb.Del(ctx, "cron_job:default:clean_data").Err(); err != nil {
		return err
	}
	if err := c.rdb.SRem(ctx, "cron_jobs:default", "cron_job:default:clean_data").Err(); err != nil {
		return err
	}
	rebooted, err := c.rails(ctx, map[string]any{"op": "boot"}, map[string]any{"op": "settings_change"})
	if err != nil {
		return err
	}
	c.expectTakenOver(rebooted[0].Statuses, "after a Sidekiq reboot that creates clean_data again")
	c.expectTakenOver(rebooted[1].Statuses, "after the auto-sync schedule is removed and created again in the settings")

	if err := c.ticks(ctx); err != nil {
		return err
	}
	if err := c.payload(ctx); err != nil {
		return err
	}
	return c.release(ctx)
}

// ticks: a tick sidekiq-cron enqueued first (it still has the job
// enabled) is not enqueued by Go; Go enqueues a tick once across three
// polls (processes or restarts), and a unique job not again while one is
// queued; sidekiq-cron does not enqueue a tick Go enqueued.
func (c *check) ticks(ctx context.Context) error {
	hour := time.Now().UTC().Truncate(time.Hour)
	// An hour back: sidekiq-cron marks the current tick enqueued when it
	// creates a job, so that it does not run straight after a deploy.
	at := hour.Add(-time.Hour + 30*time.Second)
	polled, err := c.rails(ctx, map[string]any{"op": "poll", "name": "clean_syncs", "time": at.Format(time.RFC3339), "force_enabled": true})
	if err != nil {
		return err
	}
	c.expect(polled[0].Enqueued == 1, "sidekiq-cron, still enabled, enqueues a tick first (enqueued %d)", polled[0].Enqueued)
	if err := c.newScheduler(at.Add(5 * time.Second)).Poll(ctx); err != nil {
		return err
	}
	counts, err := c.goJobCounts(ctx)
	if err != nil {
		return err
	}
	c.expect(counts["SyncCleanerJob"] == 0 && counts["SyncScheduledItemsJob"] == 1,
		"Go does not enqueue the tick sidekiq-cron enqueued, and enqueues the other job's: %v", counts)

	later := hour.Add(time.Hour + 30*time.Second)
	for i := range 3 {
		if err := c.newScheduler(later).Poll(ctx); err != nil {
			return fmt.Errorf("poll %d: %w", i, err)
		}
	}
	if counts, err = c.goJobCounts(ctx); err != nil {
		return err
	}
	c.expect(counts["SyncCleanerJob"] == 1, "three polls (processes or restarts) enqueue the next tick once: %v", counts)
	c.expect(counts["SyncScheduledItemsJob"] == 1, "SyncScheduledItemsJob (until_executed) is not enqueued while one is queued: %v", counts)

	polled, err = c.rails(ctx, map[string]any{"op": "poll", "name": "clean_syncs", "time": later.Add(10 * time.Second).Format(time.RFC3339), "force_enabled": true})
	if err != nil {
		return err
	}
	c.expect(polled[0].Enqueued == 0, "sidekiq-cron, still enabled, does not enqueue the tick Go enqueued (enqueued %d)", polled[0].Enqueued)
	lastEnqueue, err := c.rdb.HGet(ctx, "cron_job:default:clean_syncs", "last_enqueue_time").Result()
	c.expect(err == nil && lastEnqueue == later.Format("2006-01-02 15:04:05 -0700"), "Go keeps sidekiq-cron's last_enqueue_time: %q %v", lastEnqueue, err)
	return c.rdb.Del(ctx, "queue:scheduled").Err()
}

func (c *check) newScheduler(at time.Time) *scheduler.Scheduler {
	return scheduler.New(scheduler.Config{
		Pool: c.pool, Redis: c.rdb, Enqueuer: c.router, ZoneName: api.ScheduleZoneName,
		Settings: func(context.Context) (scheduler.Settings, error) {
			utc := "UTC"
			off := "03:00"
			return scheduler.Settings{AutoSyncEnabled: true, AutoSyncTime: &off, AutoSyncTimezone: &utc,
				MarketDataSyncEnabled: true, MarketDataSyncTime: &off, MarketDataSyncTimezone: &utc}, nil
		},
		Clock: func() time.Time { return at },
	})
}

func (c *check) goJobCounts(ctx context.Context) (map[string]int, error) {
	rows, err := c.pool.Query(ctx, `SELECT class, count(*) FROM go_jobs.jobs GROUP BY class`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var class string
		var count int
		if err := rows.Scan(&class, &count); err != nil {
			return nil, err
		}
		counts[class] = count
	}
	return counts, rows.Err()
}

// payload: ImportMarketDataJob, which Go pushes into Sidekiq until it runs
// it, has the payload sidekiq-cron pushes.
func (c *check) payload(ctx context.Context) error {
	pushed, err := c.rails(ctx, map[string]any{"op": "payload", "name": scheduler.MarketDataName})
	if err != nil {
		return err
	}
	entries, err := scheduler.Entries(scheduler.Settings{MarketDataSyncEnabled: true}, api.ScheduleZoneName)
	if err != nil {
		return err
	}
	entry := entries[len(entries)-1]
	if _, err := railsjobs.NewWithRedis(c.rdb).Enqueue(ctx, railsjobs.Job{
		Class: entry.Class, Queue: entry.Queue, Args: entry.Args, Timezone: "UTC",
	}); err != nil {
		return err
	}
	raw, err := c.rdb.RPop(ctx, "queue:scheduled").Result()
	if err != nil {
		return err
	}
	var goPayload map[string]any
	if err := json.Unmarshal([]byte(raw), &goPayload); err != nil {
		return err
	}
	railsPayload, goNormalized := normalizePayload(pushed[0].Payload), normalizePayload(goPayload)
	c.expect(railsPayload == goNormalized, "ImportMarketDataJob's payload is sidekiq-cron's:\n      rails %s\n      go    %s", railsPayload, goNormalized)
	return nil
}

// normalizePayload drops what is random or the moment's.
func normalizePayload(payload map[string]any) string {
	for _, key := range []string{"jid", "created_at", "enqueued_at"} {
		delete(payload, key)
	}
	if args, ok := payload["args"].([]any); ok && len(args) == 1 {
		if data, ok := args[0].(map[string]any); ok {
			for _, key := range []string{"job_id", "enqueued_at", "provider_job_id"} {
				delete(data, key)
			}
		}
	}
	text, _ := json.Marshal(payload)
	return string(text)
}

// release: the jobs go back to sidekiq-cron enabled, a Sidekiq reboot
// keeps them enabled, and sidekiq-cron does not enqueue again a tick Go
// enqueued.
func (c *check) release(ctx context.Context) error {
	at := time.Now().UTC().Truncate(time.Hour).Add(2*time.Hour + 30*time.Second)
	if err := c.newScheduler(at).Poll(ctx); err != nil {
		return err
	}
	enabled, err := scheduler.Release(ctx, c.rdb)
	if err != nil {
		return err
	}
	c.expect(enabled == len(scheduler.OwnedNames())-1, "the release enables the %d jobs that were enabled (%d)", len(scheduler.OwnedNames())-1, enabled)
	owned, err := c.rdb.Exists(ctx, scheduler.OwnedKey).Result()
	c.expect(err == nil && owned == 0, "the release forgets Go's ownership")
	after, err := c.rails(ctx, map[string]any{"op": "boot"},
		map[string]any{"op": "poll", "name": "clean_syncs", "time": at.Add(5 * time.Second).Format(time.RFC3339)})
	if err != nil {
		return err
	}
	disabledBefore := after[0].Statuses["clean_sessions"]
	delete(after[0].Statuses, "clean_sessions")
	c.expectStatuses(after[0].Statuses, "enabled", "after the release and a Sidekiq reboot")
	c.expect(disabledBefore == "disabled", "after the release: clean_sessions, disabled before the takeover, stays disabled (%s)", disabledBefore)
	c.expect(after[1].Enqueued == 0, "sidekiq-cron does not enqueue again the tick Go enqueued before the release (enqueued %d)", after[1].Enqueued)
	return nil
}

func (c *check) checkTakenOver(ctx context.Context, when string) error {
	statuses, err := c.statuses(ctx)
	if err != nil {
		return err
	}
	c.expectTakenOver(statuses, when)
	return nil
}

func (c *check) statuses(ctx context.Context) (map[string]string, error) {
	keys, err := c.rdb.SMembers(ctx, "cron_jobs:default").Result()
	if err != nil {
		return nil, err
	}
	statuses := map[string]string{}
	for _, key := range keys {
		status, err := c.rdb.HGet(ctx, key, "status").Result()
		if err != nil {
			return nil, err
		}
		statuses[strings.TrimPrefix(key, "cron_job:default:")] = status
	}
	return statuses, nil
}

func (c *check) expectTakenOver(statuses map[string]string, when string) {
	for _, name := range scheduler.OwnedNames() {
		c.expect(statuses[name] == "disabled", "%s: %s is disabled in sidekiq-cron (%q)", when, name, statuses[name])
	}
	c.expect(statuses["backfill_account_logos"] == "enabled", "%s: backfill_account_logos stays on sidekiq-cron (%q)", when, statuses["backfill_account_logos"])
}

func (c *check) expectStatuses(statuses map[string]string, want, when string) {
	for name, status := range statuses {
		c.expect(status == want, "%s: %s is %s (%s)", when, name, want, status)
	}
}

func (c *check) expect(ok bool, format string, args ...any) {
	verdict := "PASS"
	if !ok {
		verdict = "FAIL"
		c.failed = true
	}
	fmt.Printf("%s  %s\n", verdict, fmt.Sprintf(format, args...))
}

type railsResult struct {
	Step     int               `json:"step"`
	Op       string            `json:"op"`
	Error    string            `json:"error"`
	Statuses map[string]string `json:"statuses"`
	Enqueued int               `json:"enqueued"`
	Payload  map[string]any    `json:"payload"`
}

// rails runs the steps in the Rails container against the Redis DB.
func (c *check) rails(ctx context.Context, steps ...map[string]any) ([]railsResult, error) {
	data, err := json.Marshal(steps)
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{"handover.rb": handoverScript, "steps.json": data}
	if c.opts.cronScheduler != "" {
		source, err := os.ReadFile(c.opts.cronScheduler)
		if err != nil {
			return nil, err
		}
		files["cron_scheduler.rb"] = source
	}
	for name, content := range files {
		if err := c.copyIntoContainer(ctx, name, content); err != nil {
			return nil, err
		}
	}
	args := []string{"exec", "-e", "REDIS_URL=" + c.opts.railsRedis, c.opts.railsContainer, "bin/rails", "runner", "/tmp/schedhandover/handover.rb", "/tmp/schedhandover/steps.json"}
	if c.opts.cronScheduler != "" {
		args = append(args, "/tmp/schedhandover/cron_scheduler.rb")
	}
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("rails runner: %v: %s", err, out)
	}
	var results []railsResult
	for _, line := range strings.Split(string(out), "\n") {
		payload, ok := strings.CutPrefix(line, "SCHEDHANDOVER ")
		if !ok {
			continue
		}
		var result railsResult
		if err := json.Unmarshal([]byte(payload), &result); err != nil {
			return nil, err
		}
		if result.Error != "" {
			return nil, fmt.Errorf("rails step %d (%s): %s", result.Step, result.Op, result.Error)
		}
		results = append(results, result)
	}
	if len(results) != len(steps) {
		return nil, fmt.Errorf("rails ran %d of %d steps: %s", len(results), len(steps), out)
	}
	return results, nil
}

func (c *check) copyIntoContainer(ctx context.Context, name string, content []byte) error {
	path := filepath.Join(c.tempDir, name)
	if err := os.WriteFile(path, content, 0o644); err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	cmd := exec.CommandContext(ctx, "docker", "exec", "-i", "-u", "0", c.opts.railsContainer, "sh", "-c",
		`mkdir -p /tmp/schedhandover && cat > "$1" && chmod a+r "$1"`, "sh", "/tmp/schedhandover/"+name)
	cmd.Stdin = file
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("copy %s into %s: %v: %s", name, c.opts.railsContainer, err, out)
	}
	return nil
}
