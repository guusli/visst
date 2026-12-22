# Runs daily at market close, scheduled by MarketDataScheduler.
#
# Fetches every exchange rate the accounts need to show historical balances.
# Each account sync still fetches any rate it is missing; this job keeps
# overlapping syncs from all asking for the same ones.
class ImportMarketDataJob < ApplicationJob
  queue_as :scheduled

  def perform(opts)
    return if Rails.env.development?

    opts = opts.symbolize_keys
    mode = opts.fetch(:mode, :full)
    clear_cache = opts.fetch(:clear_cache, false)

    MarketDataImporter.new(mode: mode, clear_cache: clear_cache).import_exchange_rates
  end
end
