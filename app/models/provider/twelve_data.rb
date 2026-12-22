class Provider::TwelveData < Provider
  include ExchangeRateConcept, EnvTuning
  extend SslConfigurable

  # Subclass so errors caught in this provider are raised as Provider::TwelveData::Error
  Error = Class.new(Provider::Error)
  InvalidExchangeRateError = Class.new(Error)
  RateLimitError = Class.new(Error)

  # Minimum delay between requests to avoid rate limiting (in seconds)
  MIN_REQUEST_INTERVAL = 1.0

  # time_series answers can hold years of daily rows and are slow to start, so
  # they get a 60 s read limit rather than the client's 20 s.
  # A retry after a timeout is not counted against the per-minute credits.
  HISTORY_READ_TIMEOUT = 60

  def initialize(api_key)
    @api_key = api_key
  end

  def healthy?
    with_provider_response do
      response = client.get("#{base_url}/api_usage")
      JSON.parse(response.body).dig("plan_category").present?
    end
  end

  def usage
    with_provider_response do
      response = client.get("#{base_url}/api_usage")

      parsed = JSON.parse(response.body)

      limit = parsed.dig("plan_daily_limit")
      used = parsed.dig("daily_usage")

      unless used.is_a?(Numeric) && limit.is_a?(Numeric) && limit.positive?
        raise Error, "Twelve Data returned no usable usage figures"
      end

      UsageData.new(
        used: used,
        limit: limit,
        utilization: (used.to_f / limit * 100).round(1),
        plan: parsed.dig("plan_category"),
      )
    end
  end

  # ================================
  #          Exchange Rates
  # ================================

  def fetch_exchange_rate(from:, to:, date:)
    with_provider_response do
      throttle_request
      response = client.get("#{base_url}/exchange_rate") do |req|
        req.params["symbol"] = "#{from}/#{to}"
        req.params["date"] = date.to_s
      end

      parsed = JSON.parse(response.body)
      check_api_error!(parsed)

      Rate.new(date: date.to_date, from:, to:, rate: parsed.dig("rate"))
    end
  end

  def fetch_exchange_rates(from:, to:, start_date:, end_date:)
    with_provider_response do
      # Try to fetch the currency pair via the time_series API (consumes 1 credit) - this might not return anything as the API does not provide time series data for all possible currency pairs
      throttle_request
      begin
        response = client.get("#{base_url}/time_series") do |req|
          req.options.timeout = HISTORY_READ_TIMEOUT
          req.params["symbol"] = "#{from}/#{to}"
          req.params["start_date"] = start_date.to_s
          req.params["end_date"] = end_date.to_s
          req.params["interval"] = "1day"
        end

        parsed = JSON.parse(response.body)
        check_api_error!(parsed)
        data = parsed.dig("values")
      rescue Faraday::BadRequestError, Faraday::ResourceNotFound
        # Pairs Twelve Data only serves as a cross (e.g. KGS/EUR) are rejected
        # here with an HTTP 4xx, which the raise_error middleware turns into an
        # exception before the cross fallback below could run.
        data = nil
      end

      # If currency pair is not available, try to fetch via the time_series/cross API (consumes 5 credits)
      if data.nil?
        Rails.logger.info("#{self.class.name}: Currency pair #{from}/#{to} not available, fetching via time_series/cross API")
        throttle_request(credits: 5)
        response = client.get("#{base_url}/time_series/cross") do |req|
          req.options.timeout = HISTORY_READ_TIMEOUT
          req.params["base"] = from
          req.params["quote"] = to
          req.params["start_date"] = start_date.to_s
          req.params["end_date"] = end_date.to_s
          req.params["interval"] = "1day"
        end

        parsed = JSON.parse(response.body)
        check_api_error!(parsed)
        data = parsed.dig("values")
      end

      if data.nil?
        error_message = parsed.dig("message") || "No data returned"
        error_code = parsed.dig("code") || "unknown"
        raise InvalidExchangeRateError, "API error (code: #{error_code}): #{error_message}"
      end

      data.map do |resp|
        rate = resp.dig("close")
        date = resp.dig("datetime")
        if rate.nil? || rate.to_f <= 0
          Rails.logger.warn("#{self.class.name} returned invalid rate data for pair from: #{from} to: #{to} on: #{date}.  Rate data: #{rate.inspect}")
          next
        end

        Rate.new(date: date.to_date, from:, to:, rate:)
      end.compact
    end
  end

  private
    attr_reader :api_key

    def base_url
      ENV["TWELVE_DATA_URL"] || "https://api.twelvedata.com"
    end

    def client
      @client ||= Faraday.new(url: base_url, ssl: self.class.faraday_ssl_options) do |faraday|
        faraday.options.open_timeout = 5
        faraday.options.timeout      = 20

        faraday.request(:retry, {
          max: 3,
          interval: 1.0,
          interval_randomness: 0.5,
          backoff_factor: 2,
          exceptions: Faraday::Retry::Middleware::DEFAULT_EXCEPTIONS + [ Faraday::ConnectionFailed ]
        })

        faraday.request :json
        faraday.response :raise_error
        faraday.headers["Authorization"] = "apikey #{api_key}"
      end
    end

    # Paces API requests to stay within TwelveData's rate limits. Sleeps inline
    # because the API physically cannot be called faster — this is unavoidable
    # with a rate-limited provider. The 5-minute cache lock TTL in
    # ExchangeRate::Provided accounts for worst-case throttle waits.
    def throttle_request(credits: 1)
      # Layer 1: Per-instance minimum interval between calls
      @last_request_time ||= Time.at(0)
      elapsed = Time.current - @last_request_time
      sleep_time = min_request_interval - elapsed
      sleep(sleep_time) if sleep_time > 0

      # Layer 2: Global per-minute credit counter via cache (Redis in prod).
      # Read current usage first — if adding these credits would exceed the limit,
      # wait for the next minute BEFORE incrementing. This ensures credits are
      # charged to the minute the request actually fires in, not a stale minute
      # we slept through (which would undercount the new minute's usage).
      minute_key = "twelve_data:credits:#{Time.current.to_i / 60}"
      # `increment` stores a raw integer (Redis INCRBY), so it must be read back
      # with `raw: true`; a plain `read` returns nil on RedisCacheStore.
      current_count = Rails.cache.read(minute_key, raw: true).to_i

      if current_count + credits > max_requests_per_minute
        wait_seconds = 60 - (Time.current.to_i % 60) + 1
        Rails.logger.info("TwelveData: #{current_count + credits}/#{max_requests_per_minute} credits this minute, waiting #{wait_seconds}s")
        sleep(wait_seconds)
      end

      # Charge credits to the minute the request actually fires in
      active_minute_key = "twelve_data:credits:#{Time.current.to_i / 60}"
      Rails.cache.increment(active_minute_key, credits, expires_in: 120.seconds)

      # Set timestamp after all waits so the next call's 1s pacing is measured
      # from when this request actually fires, not from before the minute wait.
      @last_request_time = Time.current
    end

    def min_request_interval
      env_interval("TWELVE_DATA_MIN_REQUEST_INTERVAL", MIN_REQUEST_INTERVAL)
    end

    def max_requests_per_minute
      env_positive_integer("TWELVE_DATA_MAX_REQUESTS_PER_MINUTE", 7)
    end

    def check_api_error!(parsed)
      return unless parsed.is_a?(Hash) && parsed["code"].present?

      if parsed["code"] == 429
        raise RateLimitError, parsed["message"] || "Rate limit exceeded"
      end

      raise Error, "API error (code: #{parsed["code"]}): #{parsed["message"] || "Unknown error"}"
    end

    def default_error_transformer(error)
      case error
      when RateLimitError
        error
      when Faraday::TooManyRequestsError
        RateLimitError.new("TwelveData rate limit exceeded", details: error.response&.dig(:body))
      when Faraday::Error
        body = error.response&.dig(:body)
        # Faraday's `raise_error` middleware raises before our own
        # `JSON.parse(response.body); check_api_error!(parsed)` code runs, so
        # for any 4xx/5xx we'd otherwise only ever see Faraday's generic
        # "the server responded with status ..." message — never TwelveData's
        # actual JSON error body (which is what plan_upgrade_required? needs
        # to detect plan-tier restrictions). Parse it here instead.
        parsed_body = begin
          body.is_a?(String) ? JSON.parse(body) : body
        rescue JSON::ParserError
          nil
        end
        api_message = parsed_body.is_a?(Hash) ? parsed_body["message"] : nil

        self.class::Error.new(api_message.presence || error.message, details: body)
      else
        self.class::Error.new(error.message)
      end
    end
end
