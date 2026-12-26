# Runs Rails' balance step (Account::Syncer#perform_sync without
# import_market_data) for each run in the JSON file given as the first
# argument, in order, and prints one BALANCE_RESULT line of JSON per run.
# The exchange rate provider is replaced by one that never answers, so a
# rate that is not stored is missing, as it is for Go.

module BalanceCompareNoProvider
  class NullProvider
    def fetch_exchange_rate(from:, to:, date:)
      Provider::Response.new(success?: false, data: nil, error: Provider::Error.new("provider disabled by balancecompare"))
    end
  end

  def provider
    NullProvider.new
  end
end
ExchangeRate.singleton_class.prepend(BalanceCompareNoProvider)

runs = JSON.parse(File.read(ARGV.fetch(0)))
$stdout.sync = true

runs.each do |run|
  account = Account.find(run.fetch("account_id"))
  window_start_date = run["window_start_date"] && Date.iso8601(run["window_start_date"])
  Time.use_zone(account.family&.resolved_time_zone || Time.zone) do
    today = Date.current
    error = nil
    started = Process.clock_gettime(Process::CLOCK_MONOTONIC)
    begin
      Account::Syncer.new(account).send(:materialize_balances, window_start_date: window_start_date)
    rescue => e
      error = "#{e.class}: #{e.message}"
    end
    elapsed = Process.clock_gettime(Process::CLOCK_MONOTONIC) - started
    puts "BALANCE_RESULT " + {
      account_id: account.id, window_start_date: window_start_date&.iso8601, today: today.iso8601,
      seconds: elapsed, error: error
    }.to_json
  end
end
