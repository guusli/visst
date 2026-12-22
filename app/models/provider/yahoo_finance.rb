require "set"

class Provider::YahooFinance < Provider
  include ExchangeRateConcept
  extend SslConfigurable

  # Subclass so errors caught in this provider are raised as Provider::YahooFinance::Error
  Error = Class.new(Provider::Error)
  RateLimitError = Class.new(Error)
  AuthenticationError = Class.new(Error)

  # Cache duration for repeated requests (5 minutes)
  CACHE_DURATION = 5.minutes

  # Maximum cache duration for cookie/crumb authentication
  # Even if cookie has longer expiry, cap it to avoid stale crumbs
  MAX_CRUMB_CACHE_DURATION = 1.hour

  HEALTH_STATUS_FRESHNESS = {
    healthy: 15.minutes,
    rate_limited: 30.minutes,
    unavailable: 5.minutes
  }.freeze
  HEALTH_STATUS_RETENTION = 1.hour
  HEALTH_LOCK_DURATION = 15.seconds
  HEALTH_STATUS_CACHE_KEY = "yahoo_finance_health_status"
  HEALTH_LOCK_CACHE_KEY = "yahoo_finance_health_status_lock"

  INVALID_CRUMBS = Set.new([ "too many requests" ]).freeze

  # Maximum lookback window for historical data (configurable)
  MAX_LOOKBACK_WINDOW = 10.years

  def max_history_days
    (MAX_LOOKBACK_WINDOW / 1.day).to_i
  end

  # Minimum delay between requests to avoid rate limiting (in seconds)
  MIN_REQUEST_INTERVAL = 0.5
  REQUEST_SLOT_CACHE_KEY = "yahoo_finance_request_slot"
  # Longest a request queues for a shared request slot (in seconds)
  MAX_REQUEST_WAIT = 30

  # Runs a hook immediately before every HTTP attempt, including retries, so
  # each one claims a shared request slot.
  class BeforeEachAttempt < Faraday::Middleware
    def initialize(app, hook)
      super(app)
      @hook = hook
    end

    def on_request(_env)
      @hook.call
    end
  end

  # Pool of modern browser user-agents to rotate through
  # Based on https://github.com/ranaroussi/yfinance/pull/2277
  # UPDATED user-agents string on 2026-02-27 with current versions of browsers (Chrome 145, Firefox 148, Safari 26)
  USER_AGENTS = [
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36",
    "Mozilla/5.0 (Macintosh; Intel Mac OS X 15_7_4) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/26.0 Safari/605.1.15",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/145.0.0.0 Safari/537.36 Edg/145.0.0.0",
    "Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:148.0) Gecko/20100101 Firefox/148.0"
  ].freeze

  def initialize
    # Yahoo Finance doesn't require an API key but we may want to add proxy support later
    @cache_prefix = "yahoo_finance"
  end

  def health_status
    assessment = read_health_cache(HEALTH_STATUS_CACHE_KEY)
    return assessment[:status] if assessment_fresh?(assessment)

    YahooFinanceHealthCheckJob.perform_later
    assessment&.dig(:status) || :unknown
  rescue HealthCacheError => e
    record_health_cache_failure(e)
    :unknown
  end

  def refresh_health_status
    assessment = read_health_cache(HEALTH_STATUS_CACHE_KEY)
    return assessment[:status] if assessment_fresh?(assessment)

    lock_token = SecureRandom.uuid
    lock_acquired = write_health_cache(
      HEALTH_LOCK_CACHE_KEY,
      lock_token,
      expires_in: HEALTH_LOCK_DURATION,
      unless_exist: true
    )
    return assessment&.dig(:status) || :unknown unless lock_acquired
    return :unknown unless health_lock_owned?(lock_token)

    result = perform_health_check
    completed_assessment = result.merge(checked_at: Time.current)
    unless publish_health_assessment(lock_token, completed_assessment)
      return read_health_cache(HEALTH_STATUS_CACHE_KEY)&.dig(:status) || :unknown
    end

    record_health_transition(assessment, result)
    status = result.fetch(:status)
    released = release_health_lock(lock_token)
    lock_token = nil
    released ? status : :unknown
  rescue HealthCacheError => e
    record_health_cache_failure(e)
    :unknown
  ensure
    release_health_lock(lock_token) if lock_token.present?
  end

  def healthy?
    health_status == :healthy
  end

  def usage
    # Yahoo Finance doesn't expose usage data, so we return a mock structure
    with_provider_response do
      usage_data = UsageData.new(
        used: 0,
        limit: 2000, # Estimated daily limit based on community knowledge
        utilization: 0,
        plan: "Free"
      )

      usage_data
    end
  end

  # ================================
  #          Exchange Rates
  # ================================

  def fetch_exchange_rate(from:, to:, date:)
    with_provider_response do
      # Return 1.0 if same currency
      if from == to
        Rate.new(date: date, from: from, to: to, rate: 1.0)
      else
        cache_key = "exchange_rate_#{from}_#{to}_#{date}"
        if cached_result = get_cached_result(cache_key)
          cached_result
        else
          # For a single date, we'll fetch a range and find the closest match
          end_date = date
          start_date = date - 10.days # Extended range for better coverage

          rates_response = fetch_exchange_rates(
            from: from,
            to: to,
            start_date: start_date,
            end_date: end_date
          )

          unless rates_response.success?
            error = rates_response.error
            # Kept as is, so callers can tell the provider failing from the pair missing.
            raise error if error.is_a?(RateLimitError) || error.is_a?(AuthenticationError)

            raise Error, "Failed to fetch exchange rates: #{error.message}"
          end

          rates = rates_response.data
          if rates.length == 1
            rates.first
          else
            # Find the exact date or the closest previous date
            target_rate = rates.find { |r| r.date == date } ||
                         rates.select { |r| r.date <= date }.max_by(&:date)

            raise Error, "No exchange rate found for #{from}/#{to} on or before #{date}" unless target_rate

            cache_result(cache_key, target_rate)
            target_rate
          end
        end
      end
    end
  end

  def fetch_exchange_rates(from:, to:, start_date:, end_date:)
    with_provider_response do
      validate_date_range!(start_date, end_date)
      # Return 1.0 rates if same currency
      if from == to
        generate_same_currency_rates(from, to, start_date, end_date)
      else
        cache_key = "exchange_rates_#{from}_#{to}_#{start_date}_#{end_date}"
        if cached_result = get_cached_result(cache_key)
          cached_result
        else
          # Try both direct and inverse currency pairs
          rates = fetch_currency_pair_data(from, to, start_date, end_date) ||
                  fetch_inverse_currency_pair_data(from, to, start_date, end_date)

          raise Error, "No chart data found for currency pair #{from}/#{to}" unless rates&.any?

          cache_result(cache_key, rates)
          rates
        end
      end
    rescue JSON::ParserError => e
      raise Error, "Invalid response format: #{e.message}"
    end
  end

  private

    HealthCacheError = Class.new(StandardError)

    def perform_health_check
      stage = :cookie

      cookie, crumb, stage = fetch_health_cookie_and_crumb

      stage = :chart
      chart_response = health_authenticated_client(cookie).get("#{base_url}/v8/finance/chart/AAPL") do |req|
        req.params["interval"] = "1d"
        req.params["range"] = "1d"
        req.params["crumb"] = crumb
      end
      return health_result(:rate_limited, stage:, http_status: 429) if chart_response.status == 429
      return health_result(:unavailable, stage:, http_status: chart_response.status) unless chart_response.success?

      data = JSON.parse(chart_response.body)
      if data.dig("chart", "error", "code") == "Unauthorized"
        delete_health_cache("#{@cache_prefix}_auth_crumb")
        return health_result(:unavailable, stage:, http_status: chart_response.status)
      end
      return health_result(:unavailable, stage:, http_status: chart_response.status) if data.dig("chart", "error").present?

      results = data.dig("chart", "result")
      health_result(results.present? ? :healthy : :unavailable, stage:, http_status: chart_response.status)
    rescue HealthCacheError
      raise
    rescue Faraday::Error, JSON::ParserError => e
      health_result(:unavailable, stage:, exception_class: e.class.name, http_status: faraday_status(e))
    rescue RateLimitError => e
      health_result(:rate_limited, stage: :crumb, exception_class: e.class.name, http_status: e.details&.dig(:status))
    rescue AuthenticationError => e
      health_result(:unavailable, stage:, exception_class: e.class.name, http_status: e.details&.dig(:status))
    rescue => e
      health_result(:unavailable, stage:, exception_class: e.class.name)
    end

    def health_result(status, stage:, exception_class: nil, http_status: nil)
      {
        status: status,
        stage: stage,
        exception_class: exception_class,
        http_status: http_status
      }.compact
    end

    def fetch_health_cookie_and_crumb
      cache_key = "#{@cache_prefix}_auth_crumb"
      cached = read_health_cache(cache_key)
      if cached.present?
        return [ cached.first, cached.second, :authentication_cache ] if valid_crumb?(cached.second)

        delete_health_cache(cache_key)
      end

      cookie, crumb, cache_duration = request_cookie_and_crumb(health_auth_client)
      write_health_cache!(cache_key, [ cookie, crumb ], expires_in: cache_duration)
      [ cookie, crumb, :crumb ]
    end

    def faraday_status(error)
      error.response&.dig(:status) if error.respond_to?(:response)
    end

    def health_auth_client
      @health_auth_client ||= Faraday.new(ssl: self.class.faraday_ssl_options) do |faraday|
        configure_health_client(faraday)
        faraday.headers["Accept"] = "*/*"
      end
    end

    def health_authenticated_client(cookie)
      Faraday.new(url: base_url, ssl: self.class.faraday_ssl_options) do |faraday|
        configure_health_client(faraday)
        faraday.request :json
        faraday.headers["Accept"] = "application/json"
        faraday.headers["Cookie"] = cookie
      end
    end

    def configure_health_client(faraday)
      faraday.headers["User-Agent"] = random_user_agent
      faraday.headers["Accept-Language"] = "en-US,en;q=0.9"
      faraday.headers["Cache-Control"] = "no-cache"
      faraday.headers["Pragma"] = "no-cache"
      faraday.options.timeout = 5
      faraday.options.open_timeout = 3
    end

    def read_health_cache(key)
      Rails.cache.read(key)
    rescue => e
      raise HealthCacheError, e.class.name
    end

    def write_health_cache(key, value, **options)
      Rails.cache.write(key, value, **options)
    rescue => e
      raise HealthCacheError, e.class.name
    end

    def write_health_cache!(key, value, **options)
      return true if write_health_cache(key, value, **options)

      raise HealthCacheError, "CacheWriteFailed"
    end

    def delete_health_cache(key)
      Rails.cache.delete(key)
    rescue => e
      raise HealthCacheError, e.class.name
    end

    def publish_health_assessment(lock_token, assessment)
      return false unless health_lock_owned?(lock_token)

      write_health_cache!(HEALTH_STATUS_CACHE_KEY, assessment, expires_in: HEALTH_STATUS_RETENTION)
      return true if health_lock_owned?(lock_token)

      delete_health_cache(HEALTH_STATUS_CACHE_KEY) if read_health_cache(HEALTH_STATUS_CACHE_KEY) == assessment
      false
    end

    def release_health_lock(lock_token)
      return true unless health_lock_owned?(lock_token)

      Rails.cache.delete(HEALTH_LOCK_CACHE_KEY)
      true
    rescue HealthCacheError => e
      record_health_cache_failure(e)
      false
    rescue => e
      record_health_cache_failure(HealthCacheError.new(e.class.name))
      false
    end

    def health_lock_owned?(lock_token)
      read_health_cache(HEALTH_LOCK_CACHE_KEY) == lock_token
    end

    def record_health_transition(previous_assessment, result)
      previous_status = previous_assessment&.dig(:status)
      return if previous_status == result[:status]

      status = result.fetch(:status)
      DebugLogEntry.capture(
        category: "provider_health",
        level: status == :healthy ? "info" : "warn",
        message: "Yahoo Finance Provider Health Status changed to #{status}",
        source: self.class.name,
        provider_key: "yahoo_finance",
        metadata: {
          previous_state: previous_status || :unknown,
          new_state: status,
          health_check_stage: result[:stage],
          exception_class: result[:exception_class],
          http_status: result[:http_status]
        }.compact
      )
    end

    def record_health_cache_failure(error)
      DebugLogEntry.capture(
        category: "provider_health_cache",
        level: "warn",
        message: "Yahoo Finance Provider Health Status cache is unavailable",
        source: self.class.name,
        provider_key: "yahoo_finance",
        metadata: { exception_class: error.message }
      )
    end

    def assessment_fresh?(assessment)
      return false unless assessment

      freshness = HEALTH_STATUS_FRESHNESS[assessment[:status]]
      freshness && assessment[:checked_at] >= freshness.ago
    end

    def base_url
      ENV["YAHOO_FINANCE_URL"] || "https://query1.finance.yahoo.com"
    end

    # ================================
    #           Validation
    # ================================


    def validate_date_range!(start_date, end_date)
      raise Error, "Start date cannot be after end date" if start_date > end_date
      raise Error, "Date range too large (max 5 years)" if end_date > start_date + 5.years
    end

    def validate_date_params!(start_date, end_date)
      # Validate presence and coerce to dates
      validated_start_date = validate_and_coerce_date!(start_date, "start_date")
      validated_end_date = validate_and_coerce_date!(end_date, "end_date")

      # Ensure start_date <= end_date
      if validated_start_date > validated_end_date
        error_msg = "Start date (#{validated_start_date}) cannot be after end date (#{validated_end_date})"
        raise ArgumentError, error_msg
      end

      # Ensure end_date is not in the future
      today = Date.current
      if validated_end_date > today
        error_msg = "End date (#{validated_end_date}) cannot be in the future"
        raise ArgumentError, error_msg
      end

      # Optional: Enforce max lookback window (configurable via constant)
      max_lookback = MAX_LOOKBACK_WINDOW.ago.to_date
      if validated_start_date < max_lookback
        error_msg = "Start date (#{validated_start_date}) exceeds maximum lookback window (#{max_lookback})"
        raise ArgumentError, error_msg
      end
    end

    def validate_and_coerce_date!(date_param, param_name)
      # Check presence
      if date_param.blank?
        error_msg = "#{param_name} cannot be blank"
        raise ArgumentError, error_msg
      end

      # Try to coerce to date
      begin
        if date_param.respond_to?(:to_date)
          date_param.to_date
        else
          Date.parse(date_param.to_s)
        end
      rescue ArgumentError => e
        error_msg = "Invalid #{param_name}: #{date_param} (#{e.message})"
        raise ArgumentError, error_msg
      end
    end

    # ================================
    #           Caching
    # ================================

    def get_cached_result(key)
      full_key = "#{@cache_prefix}_#{key}"
      data = Rails.cache.read(full_key)
      data
    end

    def cache_result(key, data)
      full_key = "#{@cache_prefix}_#{key}"
      Rails.cache.write(full_key, data, expires_in: CACHE_DURATION)
    end



    # ================================
    #         Helper Methods
    # ================================

    def generate_same_currency_rates(from, to, start_date, end_date)
      (start_date..end_date).map do |date|
        Rate.new(date: date, from: from, to: to, rate: 1.0)
      end
    end

    def fetch_currency_pair_data(from, to, start_date, end_date)
      symbol = "#{from}#{to}=X"
      fetch_chart_data(symbol, start_date, end_date, currency: to) do |date, close_rate|
        Rate.new(
          date: date,
          from: from,
          to: to,
          rate: close_rate.to_f
        )
      end
    end

    def fetch_inverse_currency_pair_data(from, to, start_date, end_date)
      symbol = "#{to}#{from}=X"
      rates = fetch_chart_data(symbol, start_date, end_date, currency: from) do |date, close_rate|
        Rate.new(
          date: date,
          from: from,
          to: to,
          rate: (BigDecimal("1") / BigDecimal(close_rate.to_s)).round(12)
        )
      end

      rates
    end

    # Makes a single authenticated GET to /v8/finance/chart/:symbol.
    # If Yahoo returns a stale-crumb error (200 OK with Unauthorized body),
    # clears the crumb cache and retries once with fresh credentials.
    def fetch_authenticated_chart(symbol, params)
      # The /v8/finance/chart endpoint does NOT require cookie/crumb auth, and
      # Yahoo rate-limits AUTHENTICATED chart requests far more aggressively than
      # anonymous ones (verified live: cookie+crumb => 429, same symbol/IP with
      # no auth => 200). Use the plain client for price/chart data. Cookie+crumb
      # remains scoped to quoteSummary (fetch_security_info), which needs it.
      begin
        response = client.get("#{base_url}/v8/finance/chart/#{symbol}") do |req|
          params.each { |k, v| req.params[k] = v }
        end
        data = JSON.parse(response.body)
        needs_auth = data.dig("chart", "error", "code") == "Unauthorized"
      rescue Faraday::UnauthorizedError
        # Hard HTTP 401 (raised by client's :raise_error) -- fall through to the
        # authenticated retry below, same as a soft Unauthorized body code.
        needs_auth = true
      end

      # Rare fallback: if Yahoo demands auth for a specific symbol (a hard 401
      # or a 200 OK with an Unauthorized body), retry once with FRESH cookie+
      # crumb. Clear any cached crumb first so a stale-but-shape-valid one
      # isn't reused.
      if needs_auth
        clear_crumb_cache
        cookie, crumb = fetch_cookie_and_crumb
        begin
          response = authenticated_client(cookie).get("#{base_url}/v8/finance/chart/#{symbol}") do |req|
            params.each { |k, v| req.params[k] = v }
            req.params["crumb"] = crumb
          end
        rescue Faraday::UnauthorizedError
          raise AuthenticationError, "Yahoo Finance authentication failed after crumb refresh"
        end
        data = JSON.parse(response.body)
        if data.dig("chart", "error", "code") == "Unauthorized"
          raise AuthenticationError, "Yahoo Finance authentication failed after crumb refresh"
        end
      end

      data
    end

    # Yahoo reads the bounds as instants and picks sessions by their date, so
    # they are UTC midnights whatever the host's or the family's zone.
    def chart_period(dates)
      { "period1" => dates.begin.to_time(:utc).to_i, "period2" => dates.end.to_time(:utc).end_of_day.to_i }
    end

    # Yahoo stamps a daily bar with the time its session opens, which can fall
    # on the previous day in UTC: the ASX opens at 10:00 in Sydney, and London
    # FX sessions open at midnight local time, 23:00 UTC during summer time. A
    # bar's date is its date on the exchange's clock.
    def exchange_zone(chart_data)
      ActiveSupport::TimeZone[chart_data.dig("meta", "exchangeTimezoneName").to_s] || ActiveSupport::TimeZone["UTC"]
    end

    # `currency` is what the quote must be in. Yahoo leaves it blank on some
    # scaled crosses: RUBGEL=X is GEL per 100 RUB, a 100x error once inverted.
    def fetch_chart_data(symbol, start_date, end_date, currency:, &block)
      dates = start_date.to_date..end_date.to_date

      begin
        throttle_request
        data = fetch_authenticated_chart(symbol, {
          **chart_period(dates),
          "interval" => "1d",
          "includeAdjustedClose" => true
        })

        # Check for Yahoo Finance errors
        if data.dig("chart", "error")
          return nil
        end

        chart_data = data.dig("chart", "result", 0)
        return nil unless chart_data

        quote_currency = chart_data.dig("meta", "currency")
        unless quote_currency&.casecmp?(currency)
          DebugLogEntry.capture(
            category: "exchange_rates",
            level: "warn",
            message: "Yahoo Finance quote for #{symbol} is in #{quote_currency.presence || "no currency"}, not #{currency}; ignored",
            source: self.class.name,
            provider_key: "yahoo_finance",
            metadata: { symbol: symbol, expected_currency: currency, quote_currency: quote_currency }
          )
          return nil
        end

        timestamps = chart_data.dig("timestamp") || []
        quotes = chart_data.dig("indicators", "quote", 0) || {}
        closes = quotes["close"] || []

        zone = exchange_zone(chart_data)
        results = []
        timestamps.each_with_index do |timestamp, index|
          close_value = closes[index]
          next if close_value.nil? || close_value <= 0

          date = zone.at(timestamp).to_date
          next unless dates.cover?(date)

          results << block.call(date, close_value)
        end

        results.sort_by(&:date)
      rescue Faraday::Error, JSON::ParserError => e
        Rails.logger.warn("#{self.class.name}: fetch_chart_data failed for #{symbol}: #{e.class}: #{e.message}")
        DebugLogEntry.capture(
          category: "provider_chart_fetch",
          level: "warn",
          message: "Yahoo Finance fetch_chart_data failed",
          source: self.class.name,
          provider_key: "yahoo_finance",
          metadata: { symbol: symbol, exception_class: e.class.name, exception_message: e.message }
        )
        # Not a missing pair: the inverse symbol would only be limited too.
        raise RateLimitError.new("Yahoo Finance rate limit exceeded", details: e.response&.dig(:body)) if e.is_a?(Faraday::TooManyRequestsError)

        nil
      end
    end

    def client
      @client ||= Faraday.new(url: base_url, ssl: self.class.faraday_ssl_options) do |faraday|
        faraday.request(:retry, {
          max: max_retries,
          interval: retry_interval,
          interval_randomness: 0.5,
          backoff_factor: 2,
          retry_statuses: [ 429, 500, 502, 503, 504 ],
          exceptions: [ Faraday::ConnectionFailed, Faraday::TimeoutError ]
        })

        # After the retry middleware, so it runs for each attempt.
        faraday.use BeforeEachAttempt, -> { wait_for_request_slot }
        faraday.request :json
        faraday.response :raise_error

        # Yahoo Finance requires common browser headers to avoid blocking
        # Rotate user-agents to reduce rate limiting (based on yfinance PR #2277)
        faraday.headers["User-Agent"] = random_user_agent
        faraday.headers["Accept"] = "application/json"
        faraday.headers["Accept-Language"] = "en-US,en;q=0.9"
        faraday.headers["Cache-Control"] = "no-cache"
        faraday.headers["Pragma"] = "no-cache"

        # Set reasonable timeouts
        faraday.options.timeout = 10
        faraday.options.open_timeout = 5
      end
    end

    def random_user_agent
      USER_AGENTS.sample
    end

    def max_retries
      ENV.fetch("YAHOO_FINANCE_MAX_RETRIES", 5).to_i
    end

    def retry_interval
      ENV.fetch("YAHOO_FINANCE_RETRY_INTERVAL", 1.0).to_f
    end

    def min_request_interval
      ENV.fetch("YAHOO_FINANCE_MIN_REQUEST_INTERVAL", MIN_REQUEST_INTERVAL).to_f
    end

    def max_request_wait
      ENV.fetch("YAHOO_FINANCE_MAX_REQUEST_WAIT", MAX_REQUEST_WAIT).to_f
    end

    # Every HTTP attempt, retries included, claims one min_request_interval-wide
    # time slot in the shared cache (Redis in production), so provider
    # instances, Sidekiq workers and web processes share one request budget
    # instead of each pacing itself. A request queues for at most
    # max_request_wait seconds. When every slot in that window is taken, the
    # request does not claim one: it waits out the window and then goes, so
    # callers beyond the window can burst together. That bounds latency at the
    # cost of a strict budget. A cache that refuses the claim (Redis down)
    # leaves the request unpaced after that single attempt.
    def wait_for_request_slot
      interval = min_request_interval
      return unless interval.positive?

      now = Time.current.to_f
      current = (now / interval).floor
      horizon = current + [ (max_request_wait / interval).ceil, 1 ].max
      next_slot_key = "#{REQUEST_SLOT_CACHE_KEY}:next"
      first = [ current, Rails.cache.read(next_slot_key).to_i ].max
      slot = nil

      (first...horizon).each do |candidate|
        key = "#{REQUEST_SLOT_CACHE_KEY}:#{candidate}"
        if Rails.cache.write(key, true, unless_exist: true, expires_in: (candidate * interval - now + interval + 1).seconds)
          slot = candidate
          break
        end
        return unless Rails.cache.exist?(key)
      end

      if slot
        Rails.cache.write(next_slot_key, slot + 1, expires_in: (max_request_wait + interval + 1).seconds)
      else
        slot = horizon
      end

      wait = slot * interval - now
      sleep(wait) if wait.positive?
    end

    def throttle_request
      @last_request_time ||= Time.at(0)
      elapsed = Time.current - @last_request_time
      sleep_time = min_request_interval - elapsed
      sleep(sleep_time) if sleep_time > 0
      @last_request_time = Time.current
    end

    # ================================
    #    Cookie/Crumb Authentication
    # ================================

    # Fetches and caches the Yahoo Finance cookie and crumb for authenticated endpoints
    # The crumb is a CSRF token required by some Yahoo Finance endpoints (e.g., quoteSummary)
    def fetch_cookie_and_crumb
      cache_key = "#{@cache_prefix}_auth_crumb"
      cached = Rails.cache.read(cache_key)
      if cached.present?
        return cached if valid_crumb?(cached.second)

        Rails.cache.delete(cache_key)
      end

      cookie, crumb, cache_duration = request_cookie_and_crumb(auth_client)
      result = [ cookie, crumb ]
      Rails.cache.write(cache_key, result, expires_in: cache_duration)
      result
    rescue Faraday::TooManyRequestsError => e
      raise RateLimitError.new(
        "Yahoo Finance rate limit exceeded",
        details: { status: e.response&.dig(:status) }
      )
    rescue Faraday::Error => e
      raise AuthenticationError, "Failed to authenticate with Yahoo Finance: #{e.message}"
    end

    def request_cookie_and_crumb(authentication_client)
      cookie_response = authentication_client.get("https://fc.yahoo.com")
      if cookie_response.respond_to?(:status) && cookie_response.status == 429
        raise RateLimitError.new(
          "Yahoo Finance rate limit exceeded",
          details: { status: cookie_response.status }
        )
      end

      cookie = extract_cookie(cookie_response)
      cookie_max_age = extract_cookie_max_age(cookie_response)
      raise AuthenticationError, "Failed to obtain Yahoo Finance cookie" if cookie.blank?

      crumb_response = authentication_client.get("#{base_url}/v1/test/getcrumb") do |req|
        req.headers["Cookie"] = cookie
      end
      if crumb_response.status == 429
        raise RateLimitError.new(
          "Yahoo Finance rate limit exceeded",
          details: { status: crumb_response.status }
        )
      end
      unless crumb_response.success?
        raise AuthenticationError.new(
          "Failed to obtain Yahoo Finance crumb",
          details: { status: crumb_response.status }
        )
      end

      crumb = crumb_response.body.to_s.strip
      unless valid_crumb?(crumb)
        error_class = INVALID_CRUMBS.include?(crumb.downcase) ? RateLimitError : AuthenticationError
        raise error_class.new(
          "Failed to obtain Yahoo Finance crumb",
          details: { status: crumb_response.status }
        )
      end

      cache_duration = [ cookie_max_age || MAX_CRUMB_CACHE_DURATION, MAX_CRUMB_CACHE_DURATION ].min
      [ cookie, crumb, cache_duration ]
    end

    def valid_crumb?(crumb)
      crumb.present? && !INVALID_CRUMBS.include?(crumb.to_s.strip.downcase)
    end

    def clear_crumb_cache
      Rails.cache.delete("#{@cache_prefix}_auth_crumb")
    end

    # Extract the authentication cookie from Yahoo Finance response
    def extract_cookie(response)
      set_cookie = response.headers["set-cookie"]
      return nil if set_cookie.blank?

      # Extract the cookie value (format: "A3=d=xxx&S=xxx; Max-Age=31557600; ...")
      # We only need the part before the first semicolon
      set_cookie.split(";").first
    end

    # Extract Max-Age from cookie header and convert to seconds
    # Format: "...; Max-Age=31557600; ..."
    def extract_cookie_max_age(response)
      set_cookie = response.headers["set-cookie"]
      return nil if set_cookie.blank?

      max_age_match = set_cookie.match(/Max-Age=(\d+)/i)
      return nil unless max_age_match

      max_age_match[1].to_i.seconds
    end

    # Client for authentication requests (no error raising - fc.yahoo.com returns 404 but sets cookie)
    def auth_client
      @auth_client ||= Faraday.new(ssl: self.class.faraday_ssl_options) do |faraday|
        faraday.use BeforeEachAttempt, -> { wait_for_request_slot }
        faraday.headers["User-Agent"] = random_user_agent
        faraday.headers["Accept"] = "*/*"
        faraday.headers["Accept-Language"] = "en-US,en;q=0.9"
        faraday.options.timeout = 10
        faraday.options.open_timeout = 5
      end
    end

    # Client for authenticated requests (includes cookie header)
    def authenticated_client(cookie)
      Faraday.new(url: base_url, ssl: self.class.faraday_ssl_options) do |faraday|
        faraday.request(:retry, {
          max: max_retries,
          interval: retry_interval,
          interval_randomness: 0.5,
          backoff_factor: 2,
          retry_statuses: [ 429, 500, 502, 503, 504 ],
          exceptions: [ Faraday::ConnectionFailed, Faraday::TimeoutError ]
        })

        faraday.use BeforeEachAttempt, -> { wait_for_request_slot }
        faraday.request :json
        faraday.response :raise_error

        faraday.headers["User-Agent"] = random_user_agent
        faraday.headers["Accept"] = "application/json"
        faraday.headers["Accept-Language"] = "en-US,en;q=0.9"
        faraday.headers["Cache-Control"] = "no-cache"
        faraday.headers["Pragma"] = "no-cache"
        faraday.headers["Cookie"] = cookie

        faraday.options.timeout = 10
        faraday.options.open_timeout = 5
      end
    end

    # Override default error transformer to handle Yahoo Finance specific errors
    def default_error_transformer(error)
      case error
      when Faraday::TooManyRequestsError
        RateLimitError.new("Yahoo Finance rate limit exceeded", details: error.response&.dig(:body))
      when Faraday::UnauthorizedError
        # 401 indicates missing or invalid crumb/cookie authentication
        AuthenticationError.new("Yahoo Finance authentication failed (invalid crumb)", details: error.response&.dig(:body))
      when AuthenticationError
        # Already an authentication error, return as is
        error
      when Faraday::Error
        Error.new(
          error.message,
          details: error.response&.dig(:body)
        )
      when Error
        # Already a Yahoo Finance error, return as is
        error
      else
        Error.new(error.message)
      end
    end
end
