package scheduler

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"
)

// OwnedKey is the Redis hash (in Sidekiq's Redis) that says which
// sidekiq-cron jobs Go runs: field = the job's name, value = its status
// before Go took it over ("enabled", "disabled" or "absent"). Rails'
// CronScheduler reads it so that Sidekiq's boot and a schedule change in
// the settings create those jobs disabled.
const OwnedKey = "go_scheduler:owned"

// cronJobKey is sidekiq-cron's hash of a job in the default namespace.
func cronJobKey(name string) string { return "cron_job:default:" + name }

// enqueuedKey is the sorted set of the ticks sidekiq-cron has enqueued.
func enqueuedKey(name string) string { return cronJobKey(name) + ":enqueued" }

func jidHistoryKey(name string) string { return cronJobKey(name) + ":jid_history" }

// takeScript records the job as Go's (with its status, once) and disables
// it in sidekiq-cron, atomically, so a status Rails writes at the same time
// is either seen or overwritten.
var takeScript = redis.NewScript(`
local status = redis.call('HGET', KEYS[1], 'status')
redis.call('HSETNX', KEYS[2], ARGV[1], status or 'absent')
if status and status ~= 'disabled' then
  redis.call('HSET', KEYS[1], 'status', 'disabled')
  return 1
end
return 0`)

// releaseScript gives every job Go owns back to sidekiq-cron with the
// status it had (a job Rails created while Go owned it is enabled), then
// forgets the ownership.
var releaseScript = redis.NewScript(`
local owned = redis.call('HGETALL', KEYS[1])
local enabled = 0
for i = 1, #owned, 2 do
  local key = ARGV[1] .. owned[i]
  if owned[i + 1] ~= 'disabled' and redis.call('EXISTS', key) == 1 then
    redis.call('HSET', key, 'status', 'enabled')
    enabled = enabled + 1
  end
end
redis.call('DEL', KEYS[1])
return enabled`)

// Take makes Go the owner of the named sidekiq-cron jobs: each one that
// exists is disabled, so sidekiq-cron no longer enqueues it. It returns how
// many it disabled. Safe to repeat: the status kept is the first one seen.
func Take(ctx context.Context, rdb redis.Scripter, names []string) (int, error) {
	disabled := 0
	for _, name := range names {
		changed, err := takeScript.Run(ctx, rdb, []string{cronJobKey(name), OwnedKey}, name).Int()
		if err != nil {
			return disabled, fmt.Errorf("take sidekiq-cron job %s: %w", name, err)
		}
		disabled += changed
	}
	return disabled, nil
}

// Release hands the jobs Go owns back to sidekiq-cron (GO_JOBS off): each
// gets its status from before Go took it, and Rails creates them enabled
// again. It returns how many it enabled.
func Release(ctx context.Context, rdb redis.Scripter) (int, error) {
	enabled, err := releaseScript.Run(ctx, rdb, []string{OwnedKey}, cronJobKey("")).Int()
	if err != nil {
		return 0, fmt.Errorf("release sidekiq-cron jobs: %w", err)
	}
	return enabled, nil
}
