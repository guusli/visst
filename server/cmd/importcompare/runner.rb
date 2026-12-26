# Runs an Enable Banking item sync for cmd/importcompare, as Sync#perform
# calls it: in the family's time zone, perform_sync then perform_post_sync.
# Reads one JSON line {"sync_id": ...} per run from stdin and answers with
# one line starting with the marker; everything else on stdout is logging.
# Answers go through a descriptor of their own: $stdout, which the app's
# logger shares, only flushed at exit here.
ANSWERS = IO.new(1, "w")
ANSWERS.sync = true
MARKER = "IMPORTCOMPARE_RESULT "

# Point Provider::EnableBanking at the fake, as the container's
# writecompare initializer would, and refuse to run against the real API.
base_url = ENV["ENABLE_BANKING_BASE_URL"].presence
if base_url && Provider::EnableBanking::BASE_URL != base_url
  Provider::EnableBanking.send(:remove_const, :BASE_URL)
  Provider::EnableBanking.const_set(:BASE_URL, base_url.freeze)
end
if Provider::EnableBanking::BASE_URL.include?("api.enablebanking.com")
  ANSWERS.puts "#{MARKER}#{ { fatal: "Provider::EnableBanking::BASE_URL is the real API; set ENABLE_BANKING_BASE_URL in the container" }.to_json }"
  exit 1
end

ANSWERS.puts "#{MARKER}#{ { ready: true, base_url: Provider::EnableBanking::BASE_URL }.to_json }"

$stdin.each_line do |line|
  request = JSON.parse(line)
  started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
  result = { error: nil, post_error: nil }
  begin
    Rails.application.executor.wrap do
      ActiveRecord::Base.connection.clear_query_cache
      sync = Sync.find(request.fetch("sync_id"))
      item = sync.syncable
      Time.use_zone(item.family.resolved_time_zone) do
        begin
          EnableBankingItem::Syncer.new(item).perform_sync(sync)
        rescue => e
          result[:error] = e.message
          result[:error_class] = e.class.name
        end
        begin
          EnableBankingItem::Syncer.new(item).perform_post_sync(sync)
        rescue => e
          result[:post_error] = e.message
        end
      end
    end
  rescue => e
    result[:harness_error] = "#{e.class}: #{e.message}"
  end
  result[:ms] = ((Process.clock_gettime(Process::CLOCK_MONOTONIC) - started) * 1000).round
  ANSWERS.puts "#{MARKER}#{result.to_json}"
end
