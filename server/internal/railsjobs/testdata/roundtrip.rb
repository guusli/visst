# Loads every job in this Rails' Sidekiq Redis the way the worker would
# (without performing it), and checks Active Job serializes the loaded job
# back to the same arguments, locale, time zone and schedule. Prints one line
# per job and raises if any fails. Run by server/writecompare/wc.sh check-jobs.
payloads = Sidekiq.redis do |conn|
  queued = conn.call("SMEMBERS", "queues").flat_map { |queue| conn.call("LRANGE", "queue:#{queue}", 0, -1) }
  queued + conn.call("ZRANGE", "schedule", 0, -1)
end
raise "no jobs found" if payloads.empty?

failures = payloads.filter_map do |raw|
  payload = JSON.parse(raw)
  data = payload.fetch("args").first
  job = ActiveJob::Base.deserialize(data)
  job.send(:deserialize_arguments_if_needed)
  again = job.serialize
  same = %w[job_class job_id queue_name priority arguments locale timezone scheduled_at].all? { |key| again[key] == data[key] }
  wrapper_ok = payload["class"] == "Sidekiq::ActiveJob::Wrapper" && payload["wrapped"] == data["job_class"] && payload["queue"] == data["queue_name"]
  puts "#{same && wrapper_ok ? "ok  " : "FAIL"} #{job.class.name} on #{job.queue_name}: #{job.arguments.inspect[0, 160]}"
  "#{job.class.name}: #{again.inspect}" unless same && wrapper_ok
rescue => e
  puts "FAIL #{raw[0, 120]}: #{e.class}: #{e.message}"
  e.message
end
Sidekiq.redis { |conn| conn.call("FLUSHDB") }
raise "#{failures.size} job(s) did not load back: #{failures.join("; ")}" if failures.any?
puts "#{payloads.size} jobs loaded back"
