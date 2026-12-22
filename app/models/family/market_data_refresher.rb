# Downloads again the exchange rates a family's accounts use, overwriting the
# stored values. They are shared by every family on the instance, so they are
# refreshed in place rather than deleted. Each currency pair is fetched once,
# over the widest window any account needs.
class Family::MarketDataRefresher
  def initialize(family)
    @family = family
  end

  def refresh
    refresh_exchange_rates
  end

  private
    attr_reader :family

    def importers
      @importers ||= family.accounts.map { |account| Account::MarketDataImporter.new(account) }
    end

    def refresh_exchange_rates
      provider = ExchangeRate.configured_provider
      return unless provider

      pair_dates = importers.each_with_object({}) do |importer, merged|
        importer.exchange_rate_pair_dates.each do |pair, start_date|
          merged[pair] = [ merged[pair], start_date ].compact.min
        end
      end

      pair_dates.each do |(from, to), start_date|
        ExchangeRate.import_provider_rates(from: from, to: to, start_date: start_date, end_date: Date.current, clear_cache: true)
      rescue => e
        report_failure(e, provider: provider, from_currency: from, to_currency: to)
      end
    end

    def report_failure(error, provider:, **metadata)
      Sentry.capture_exception(error)
      report_provider_error("#{error.class}: #{error.message}", provider: provider, **metadata)
    end

    def report_provider_error(error_message, provider:, **metadata)
      DebugLogEntry.capture(
        category: "provider_sync_error",
        level: "error",
        message: "Could not refresh market data: #{error_message}",
        source: self.class.name,
        family: family,
        provider: provider,
        metadata: metadata
      )
    end
end
