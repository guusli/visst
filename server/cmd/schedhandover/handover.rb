# Runs schedhandover's Rails steps (bin/rails runner) against the Redis DB in
# REDIS_URL: Sidekiq's boot as config/initializers/sidekiq.rb does it, a
# schedule change in the settings, sidekiq-cron's poller for one moment.
# Prints one JSON line per step.
require "json"

# The CronScheduler of this checkout, in case the container's image predates it.
load ARGV.fetch(1) if ARGV[1].present?

def statuses
  Sidekiq::Cron::Job.all.to_h { |job| [ job.name, job.status ] }
end

def boot
  Sidekiq::Cron::ScheduleLoader.new.load_schedule
  AutoSyncScheduler.sync!
  MarketDataScheduler.sync!
  CronScheduler.disable_go_owned_jobs!
end

# sidekiq-cron's poller at `time` for one job, with the job enabled when
# `force_enabled` (a sidekiq-cron that has not seen Go's takeover yet).
def poll(name, time, force_enabled)
  job = Sidekiq::Cron::Job.find(name)
  return { found: false } unless job

  job.instance_variable_set(:@status, "enabled") if force_enabled
  before = Sidekiq.redis { |conn| conn.call("LLEN", "queue:scheduled") }
  job.test_and_enqueue_for_time!(time)
  after = Sidekiq.redis { |conn| conn.call("LLEN", "queue:scheduled") }
  { found: true, enqueued: after - before }
end

# The payload sidekiq-cron pushes for the job, taken off the queue.
def enqueue_payload(name)
  Sidekiq::Cron::Job.find(name).enqueue!
  JSON.parse(Sidekiq.redis { |conn| conn.call("RPOP", "queue:scheduled") })
end

JSON.parse(File.read(ARGV.fetch(0))).each_with_index do |step, index|
  result = { step: index, op: step["op"] }
  begin
    case step["op"]
    when "boot" then boot
    when "settings_change"
      AutoSyncScheduler.remove_job
      AutoSyncScheduler.sync!
    when "poll" then result.merge!(poll(step["name"], Time.iso8601(step["time"]), step["force_enabled"]))
    when "payload" then result[:payload] = enqueue_payload(step["name"])
    end
    result[:statuses] = statuses
  rescue => e
    result[:error] = "#{e.class}: #{e.message}"
  end
  puts "SCHEDHANDOVER #{result.to_json}"
end
