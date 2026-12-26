# Runs a synccompare scenario's steps in Rails (bin/rails runner), as Rails'
# worker would: SyncJob.perform_now, a job's payload executed as Sidekiq
# executes it, the Sidekiq jobs queued for the classes Go runs executed in
# order, request_cancel!, SQL, and a second connection holding a syncable's
# execution lock. Prints one JSON line per step.
require "json"

# Point Provider::EnableBanking at the fake when the container names one
# (the EB container), and never at the real API.
base_url = ENV["ENABLE_BANKING_BASE_URL"].presence
if base_url && Provider::EnableBanking::BASE_URL != base_url
  Provider::EnableBanking.send(:remove_const, :BASE_URL)
  Provider::EnableBanking.const_set(:BASE_URL, base_url.freeze)
end

# Frankfurter only ever at synccompare's fake: the URL comes from the tool
# (ARGV[1]), and the runner refuses to run without it.
fake_frankfurter = ARGV[1].to_s
abort "synccompare: no fake Frankfurter URL" unless fake_frankfurter.match?(%r{\Ahttp://[^/]+/rails\z})
ENV["FRANKFURTER_URL"] = fake_frankfurter
abort "synccompare: Frankfurter is not the fake" unless Provider::Frankfurter.new.send(:base_url) == fake_frankfurter

# The AI client may call the fake OpenAI only (SYNCCOMPARE_OPENAI_BASE, set
# by synccompare -fake-openai); any other URL raises before a request.
FAKE_OPENAI_BASE = ENV["SYNCCOMPARE_OPENAI_BASE"].to_s
OpenAI::Client.prepend(Module.new do
  def uri(path:)
    url = super
    raise "synccompare: refusing to call #{url}: not the fake OpenAI" if FAKE_OPENAI_BASE.empty? || !url.start_with?("#{FAKE_OPENAI_BASE}/")
    url
  end
end)

input = JSON.parse(File.read(ARGV.fetch(0)))
steps = input.fetch("steps")
JOB_CLASSES = input.fetch("classes").freeze
QUEUES = %w[high_priority medium_priority low_priority scheduled].freeze

def lock_key(type, id)
  Digest::MD5.hexdigest("sync:#{type}:#{id}").to_i(16) % (2**62)
end

def execute_payload(raw)
  payload = JSON.parse(raw)
  ActiveJob::Base.execute(payload["args"][0])
end

# One job at a time, from the highest-priority queue that has one, oldest
# first, as Go's runner claims them (high, medium, then the rest by age).
def run_queued
  ran = 0
  while (raw = next_queued)
    execute_payload(raw)
    ran += 1
  end
  ran
end

def next_queued
  QUEUES.each do |queue|
    raws = Sidekiq.redis { |conn| conn.call("LRANGE", "queue:#{queue}", 0, -1) }.reverse
    raws.each do |raw|
      next unless JOB_CLASSES.include?(JSON.parse(raw)["wrapped"])
      removed = Sidekiq.redis { |conn| conn.call("LREM", "queue:#{queue}", 1, raw) }
      return raw unless removed.to_i.zero?
    end
  end
  nil
end

def run_scheduled
  ran = 0
  Sidekiq.redis { |conn| conn.call("ZRANGE", "schedule", 0, -1) }.each do |raw|
    next unless JOB_CLASSES.include?(JSON.parse(raw)["wrapped"])
    removed = Sidekiq.redis { |conn| conn.call("ZREM", "schedule", raw) }
    next if removed.to_i.zero?
    execute_payload(raw)
    ran += 1
  end
  ran + run_queued
end

# The payload Sidekiq would hand ActiveJob::Base.execute for perform_later
# of the job, in the job's zone.
def job_payload(step)
  job_class = step.fetch("class").constantize
  arguments = step["family"] ? [ { "_aj_globalid" => "gid://#{GlobalID.app}/Family/#{step["family"]}" } ] : []
  {
    "job_class" => job_class.name, "job_id" => SecureRandom.uuid, "provider_job_id" => nil,
    "queue_name" => job_class.new.queue_name, "priority" => nil, "arguments" => arguments,
    "executions" => 0, "exception_executions" => {}, "locale" => "en",
    "timezone" => step["timezone"] || "UTC", "enqueued_at" => Time.now.utc.iso8601(9), "scheduled_at" => nil
  }
end

holder = nil
steps.each_with_index do |step, index|
  result = { step: index }
  begin
    if step["perform"]
      SyncJob.perform_now(Sync.find(step["perform"]))
    elsif step["perform_categorize"]
      CategorizeTransactionsJob.perform_now(Family.find(step["perform_categorize"]))
    elsif step["perform_auto_categorize"]
      AutoCategorizeJob.perform_now(Family.find(step["perform_auto_categorize"]["family"]), step["perform_auto_categorize"]["ids"])
    elsif step["perform_job"]
      ActiveJob::Base.execute(job_payload(step["perform_job"]))
    elsif step["perform_queued"]
      result[:ran] = run_queued
    elsif step["run_scheduled"]
      result[:ran] = run_scheduled
    elsif step["enqueue"]
      SyncJob.perform_later(Sync.find(step["enqueue"]))
    elsif step["schedule_entry_sync"]
      EntryScheduledSyncJob.schedule_for(Entry.find(step["schedule_entry_sync"]))
    elsif step["import_market_data"]
      ImportMarketDataJob.perform_now(step["import_market_data"])
    elsif step["enqueue_import_market_data"]
      ImportMarketDataJob.perform_later(step["enqueue_import_market_data"])
    elsif step["refresh_rates"]
      rates = step["refresh_rates"].flat_map do |key|
        ExchangeRate.where(from_currency: key["from"], to_currency: key["to"]).where("date = #{key["date"]}").map do |rate|
          { from: rate.from_currency, to: rate.to_currency, date: rate.date, stored_at: rate.created_at }
        end
      end
      ExchangeRate::BalanceRefresh.enqueue(rates, source: "synccompare")
    elsif step["cancel"]
      result[:cancelled] = Sync.find(step["cancel"]).request_cancel!
    elsif step["sql"]
      ActiveRecord::Base.connection.execute(step["sql"])
      Setting.clear_cache
    elsif step["hold_lock"]
      holder ||= ActiveRecord::Base.connection_pool.checkout
      holder.execute("SELECT pg_advisory_lock(#{lock_key(step["hold_lock"]["type"], step["hold_lock"]["id"])})")
    elsif step["release_locks"]
      holder&.execute("SELECT pg_advisory_unlock_all()")
    end
  rescue => e
    result[:error] = "#{e.class}: #{e.message}"
  end
  puts "SYNCCOMPARE #{result.to_json}"
end
holder&.execute("SELECT pg_advisory_unlock_all()")
