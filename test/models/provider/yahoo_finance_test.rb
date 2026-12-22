require "test_helper"

class Provider::YahooFinanceTest < ActiveSupport::TestCase
  include ActiveJob::TestHelper

  setup do
    @provider = Provider::YahooFinance.new
    @cache = ActiveSupport::Cache::MemoryStore.new
    Rails.stubs(:cache).returns(@cache)
    DebugLogEntry.stubs(:capture)
  end

  # ================================
  #        Health Check Tests
  # ================================

  test "health_status returns cached status and schedules a stale refresh" do
    @cache.write(
      Provider::YahooFinance::HEALTH_STATUS_CACHE_KEY,
      { status: :healthy, checked_at: 16.minutes.ago },
      expires_in: Provider::YahooFinance::HEALTH_STATUS_RETENTION
    )
    @provider.expects(:perform_health_check).never

    assert_enqueued_with(job: YahooFinanceHealthCheckJob) do
      assert_equal :healthy, @provider.health_status
    end
  end

  test "health_status returns unknown and schedules a cold refresh" do
    @provider.expects(:perform_health_check).never

    assert_enqueued_with(job: YahooFinanceHealthCheckJob) do
      assert_equal :unknown, @provider.health_status
    end
  end

  test "health_status does not schedule a refresh for fresh evidence" do
    @cache.write(
      Provider::YahooFinance::HEALTH_STATUS_CACHE_KEY,
      { status: :healthy, checked_at: Time.current },
      expires_in: Provider::YahooFinance::HEALTH_STATUS_RETENTION
    )

    assert_no_enqueued_jobs only: YahooFinanceHealthCheckJob do
      assert_equal :healthy, @provider.health_status
    end
  end

  test "health_status caches a healthy provider assessment" do
    stub_successful_health_authentication
    stub_health_chart_responses(healthy_chart_response)

    assert_equal :healthy, @provider.refresh_health_status
    assert_equal :healthy, @provider.refresh_health_status
  end

  test "health_status classifies a crumb HTTP 429 without retrying" do
    cookie_response = health_response(
      status: 404,
      headers: { "set-cookie" => "A3=test-cookie; Max-Age=3600" }
    )
    crumb_response = health_response(status: 429, body: "secret response body")
    auth_client = mock
    auth_client.expects(:get).twice.returns(cookie_response, crumb_response)
    @provider.stubs(:health_auth_client).returns(auth_client)
    @provider.expects(:health_authenticated_client).never

    assert_equal :rate_limited, @provider.refresh_health_status
  end

  test "health_status classifies a cookie HTTP 429 without continuing crumb acquisition" do
    auth_client = mock
    auth_client.expects(:get).once.returns(health_response(status: 429, body: "secret response body"))
    @provider.stubs(:health_auth_client).returns(auth_client)
    @provider.expects(:health_authenticated_client).never

    assert_equal :rate_limited, @provider.refresh_health_status
  end

  test "health_status classifies a chart HTTP 429 without retrying" do
    stub_successful_health_authentication
    stub_health_chart_responses(health_response(status: 429, body: "secret response body"))

    assert_equal :rate_limited, @provider.refresh_health_status
  end

  test "health_status classifies connection failures and timeouts as unavailable" do
    [ Faraday::ConnectionFailed.new("connection failed"), Faraday::TimeoutError.new("timed out") ].each do |error|
      provider = Provider::YahooFinance.new
      @cache.clear
      auth_client = mock
      auth_client.expects(:get).once.raises(error)
      provider.stubs(:health_auth_client).returns(auth_client)

      assert_equal :unavailable, provider.refresh_health_status
    end
  end

  test "health_status clears Unauthorized credentials without retrying immediately" do
    auth_client = mock
    auth_client.expects(:get).times(4).returns(
      cookie_health_response("cookie-1"), health_response(status: 200, body: "crumb-1"),
      cookie_health_response("cookie-2"), health_response(status: 200, body: "crumb-2")
    )
    @provider.stubs(:health_auth_client).returns(auth_client)
    stub_health_chart_responses(
      health_response(status: 200, body: '{"chart":{"error":{"code":"Unauthorized"}}}'),
      healthy_chart_response
    )

    travel_to Time.zone.parse("2026-07-20 12:00:00") do
      assert_equal :unavailable, @provider.refresh_health_status
      travel 5.minutes + 1.second
      assert_equal :healthy, @provider.refresh_health_status
    end
  end

  test "health_status classifies malformed and empty chart responses as unavailable" do
    stub_successful_health_authentication
    stub_health_chart_responses(
      health_response(status: 200, body: "not-json"),
      health_response(status: 200, body: '{"chart":{"result":[]}}')
    )

    travel_to Time.zone.parse("2026-07-20 12:00:00") do
      assert_equal :unavailable, @provider.refresh_health_status
      travel 5.minutes + 1.second
      assert_equal :unavailable, @provider.refresh_health_status
    end
  end

  test "health_status applies status-specific freshness windows" do
    [
      [ healthy_chart_response, 15.minutes, :healthy ],
      [ health_response(status: 429), 30.minutes, :rate_limited ],
      [ health_response(status: 503), 5.minutes, :unavailable ]
    ].each do |first_response, freshness, first_status|
      provider = Provider::YahooFinance.new
      @cache.clear
      stub_successful_health_authentication(provider: provider)
      stub_health_chart_responses(first_response, healthy_chart_response, provider: provider)

      travel_to Time.zone.parse("2026-07-20 12:00:00") do
        assert_equal first_status, provider.refresh_health_status
        travel freshness - 1.second
        assert_equal first_status, provider.refresh_health_status
        travel 2.seconds
        assert_equal :healthy, provider.refresh_health_status
      end
    end
  end

  test "health_status returns stale evidence while one refresh is in progress" do
    stub_successful_health_authentication
    started = Queue.new
    finish = Queue.new
    calls = 0
    chart_client = Object.new
    chart_client.define_singleton_method(:get) do |*_args|
      calls += 1
      next healthy_chart_response if calls == 1

      started << true
      finish.pop
      health_response(status: 503)
    end
    chart_client.define_singleton_method(:healthy_chart_response) { health_response(status: 200, body: '{"chart":{"result":[{}]}}') }
    chart_client.define_singleton_method(:health_response) do |status:, body: ""|
      OpenStruct.new(status: status, body: body, headers: {}, success?: status.between?(200, 299))
    end
    @provider.stubs(:health_authenticated_client).returns(chart_client)

    travel_to Time.zone.parse("2026-07-20 12:00:00") do
      assert_equal :healthy, @provider.refresh_health_status
      travel 15.minutes + 1.second

      refreshing = Thread.new { @provider.refresh_health_status }
      started.pop
      assert_equal :healthy, Provider::YahooFinance.new.health_status
      finish << true
      assert_equal :unavailable, refreshing.value
    end
  end

  test "health_status returns unknown during a cold concurrent refresh" do
    stub_successful_health_authentication
    started = Queue.new
    finish = Queue.new
    chart_client = Object.new
    response = healthy_chart_response
    chart_client.define_singleton_method(:get) do |*_args|
      started << true
      finish.pop
      response
    end
    @provider.stubs(:health_authenticated_client).returns(chart_client)

    refreshing = Thread.new { @provider.refresh_health_status }
    started.pop
    assert_equal :unknown, Provider::YahooFinance.new.health_status
    finish << true
    assert_equal :healthy, refreshing.value
  end

  test "health_status discards stale evidence after one hour" do
    stub_successful_health_authentication(count: 2)
    started = Queue.new
    finish = Queue.new
    calls = 0
    first_response = healthy_chart_response
    refresh_response = healthy_chart_response
    chart_client = Object.new
    chart_client.define_singleton_method(:get) do |*_args|
      calls += 1
      next first_response if calls == 1

      started << true
      finish.pop
      refresh_response
    end
    @provider.stubs(:health_authenticated_client).returns(chart_client)

    travel_to Time.zone.parse("2026-07-20 12:00:00") do
      assert_equal :healthy, @provider.refresh_health_status
      travel 1.hour + 1.second

      refreshing = Thread.new { @provider.refresh_health_status }
      started.pop
      assert_equal :unknown, Provider::YahooFinance.new.health_status
      finish << true
      assert_equal :healthy, refreshing.value
    end
  end

  test "health_status lock expires and an obsolete refresh cannot overwrite newer evidence" do
    stub_successful_health_authentication
    started = Queue.new
    finish = Queue.new
    obsolete_response = health_response(status: 503)
    blocking_client = Object.new
    blocking_client.define_singleton_method(:get) do |*_args|
      started << true
      finish.pop
      obsolete_response
    end
    @provider.stubs(:health_authenticated_client).returns(blocking_client)

    first_refresh = Thread.new { @provider.refresh_health_status }
    started.pop
    travel 15.seconds + 1.second do
      replacement = Provider::YahooFinance.new
      stub_health_chart_responses(healthy_chart_response, provider: replacement)
      assert_equal :healthy, replacement.refresh_health_status
    end
    finish << true

    assert_equal :healthy, first_refresh.value
    assert_equal :healthy, Provider::YahooFinance.new.health_status
  end

  test "health_status returns unknown without contacting Yahoo when cache access fails" do
    failing_cache = mock
    failing_cache.expects(:read).once.raises(Redis::BaseError.new("cache details"))
    Rails.stubs(:cache).returns(failing_cache)
    @provider.expects(:perform_health_check).never
    DebugLogEntry.expects(:capture).with do |attributes|
      attributes[:category] == "provider_health_cache" &&
        attributes[:metadata] == { exception_class: "Redis::BaseError" } &&
        attributes.to_s.exclude?("cache details")
    end

    assert_equal :unknown, @provider.health_status
  end

  test "health_status reports a credential-cache failure as unknown" do
    backing_cache = @cache
    read_count = 0
    failing_cache = Object.new
    failing_cache.define_singleton_method(:read) do |key|
      read_count += 1
      raise Redis::BaseError, "cache details" if read_count == 3

      backing_cache.read(key)
    end
    failing_cache.define_singleton_method(:write) { |key, value, **options| backing_cache.write(key, value, **options) }
    failing_cache.define_singleton_method(:delete) { |key| backing_cache.delete(key) }
    Rails.stubs(:cache).returns(failing_cache)
    @provider.expects(:health_auth_client).never

    diagnostics = []
    DebugLogEntry.stubs(:capture).with { |attributes| diagnostics << attributes }

    assert_equal :unknown, @provider.refresh_health_status
    assert_equal [ "provider_health_cache" ], diagnostics.map { |entry| entry[:category] }
    assert diagnostics.none? { |entry| entry.to_s.include?("cache details") }
  end

  test "health_status records only safe state transitions" do
    stub_successful_health_authentication
    stub_health_chart_responses(health_response(status: 429, body: "secret-body"))
    DebugLogEntry.expects(:capture).with do |attributes|
      attributes[:category] == "provider_health" &&
        attributes[:level] == "warn" &&
        attributes[:metadata] == {
          previous_state: :unknown,
          new_state: :rate_limited,
          health_check_stage: :chart,
          http_status: 429
        } &&
        attributes.to_s.exclude?("secret-body")
    end

    assert_equal :rate_limited, @provider.refresh_health_status
  end

  test "health_status omits repeated diagnostics and records healthy recovery" do
    stub_successful_health_authentication(count: 2)
    stub_health_chart_responses(
      health_response(status: 429),
      health_response(status: 429),
      healthy_chart_response
    )
    events = []
    DebugLogEntry.stubs(:capture).with { |attributes| events << attributes }

    travel_to Time.zone.parse("2026-07-20 12:00:00") do
      assert_equal :rate_limited, @provider.refresh_health_status
      travel 30.minutes + 1.second
      assert_equal :rate_limited, @provider.refresh_health_status
      travel 30.minutes + 1.second
      assert_equal :healthy, @provider.refresh_health_status
    end

    assert_equal %i[rate_limited healthy], events.map { |event| event.dig(:metadata, :new_state) }
    assert_equal %w[warn info], events.map { |event| event[:level] }
  end

  test "healthy? is true only for healthy" do
    %i[healthy rate_limited unavailable unknown].each do |status|
      provider = Provider::YahooFinance.new
      provider.stubs(:health_status).returns(status)

      assert_equal status == :healthy, provider.healthy?
    end
  end

  test "rate-limited health status does not gate or change exchange-rate operations" do
    stub_successful_health_authentication
    stub_health_chart_responses(health_response(status: 429))
    assert_equal :rate_limited, @provider.refresh_health_status

    @provider.stubs(:fetch_authenticated_chart).returns(
      "chart" => {
        "result" => [ {
          "meta" => { "currency" => "USD", "exchangeName" => "NMS" },
          "timestamp" => [ Time.utc(2026, 7, 17).to_i ],
          "indicators" => { "quote" => [ { "close" => [ 210.25 ] } ] }
        } ]
      }
    )
    @provider.stubs(:throttle_request)

    exchange_rate_response = @provider.fetch_exchange_rates(
      from: "USD",
      to: "EUR",
      start_date: Date.new(2026, 7, 17),
      end_date: Date.new(2026, 7, 17)
    )

    assert exchange_rate_response.success?
    assert_equal :rate_limited, @provider.refresh_health_status
  end

  # ================================
  #      Exchange Rate Tests
  # ================================

  test "fetch_exchange_rates rejects a quote Yahoo gives no currency for" do
    @provider.stubs(:throttle_request)
    date = Date.new(2026, 10, 22)
    @provider.stubs(:fetch_authenticated_chart).with("GELRUB=X", anything)
             .returns("chart" => { "error" => { "code" => "Not Found" } })
    # Live on that date: GEL per 100 RUB, with no currency.
    @provider.stubs(:fetch_authenticated_chart).with("RUBGEL=X", anything).returns(fx_chart(date, nil, 3.1481))
    DebugLogEntry.expects(:capture).with do |attributes|
      attributes[:category] == "exchange_rates" &&
        attributes[:metadata] == { symbol: "RUBGEL=X", expected_currency: "GEL", quote_currency: nil }
    end

    response = @provider.fetch_exchange_rates(from: "GEL", to: "RUB", start_date: date, end_date: date)

    assert_not response.success?
  end

  test "fetch_exchange_rates takes a quote in the pair's currency as is and inverts the reverse quote" do
    @provider.stubs(:throttle_request)
    date = Date.new(2026, 10, 22)
    @provider.stubs(:fetch_authenticated_chart).with("EURUSD=X", anything).returns(fx_chart(date, "USD", 1.12))
    @provider.stubs(:fetch_authenticated_chart).with("USDEUR=X", anything)
             .returns("chart" => { "error" => { "code" => "Not Found" } })

    eur_usd = @provider.fetch_exchange_rates(from: "EUR", to: "USD", start_date: date, end_date: date)
    usd_eur = @provider.fetch_exchange_rates(from: "USD", to: "EUR", start_date: date, end_date: date)

    assert_in_delta 1.12, eur_usd.data.first.rate.to_f
    assert_in_delta 1 / 1.12, usd_eur.data.first.rate.to_f, 1e-9
  end

  # Yahoo stamps a daily bar with the time its session opens. London's FX
  # sessions open at midnight local time, which during summer time is 23:00 UTC
  # the day before.
  test "fetch_exchange_rates dates each bar on the exchange's calendar" do
    @provider.stubs(:throttle_request)
    chart = { "chart" => { "result" => [ {
      "meta" => { "currency" => "USD", "exchangeTimezoneName" => "Europe/London" },
      "timestamp" => [ Time.utc(2026, 6, 23, 23), Time.utc(2026, 6, 24, 23), Time.utc(2026, 6, 25, 23) ].map(&:to_i),
      "indicators" => { "quote" => [ { "close" => [ 1.11, 1.12, 1.13 ] } ] }
    } ] } }
    @provider.stubs(:fetch_authenticated_chart).with("EURUSD=X", anything).returns(chart)

    response = @provider.fetch_exchange_rates(from: "EUR", to: "USD", start_date: Date.new(2026, 6, 24), end_date: Date.new(2026, 6, 25))

    assert_equal [ [ Date.new(2026, 6, 24), 1.11 ], [ Date.new(2026, 6, 25), 1.12 ] ], response.data.map { |rate| [ rate.date, rate.rate.to_f ] }
  end

  test "fetch_exchange_rates matches the quote currency regardless of case" do
    @provider.stubs(:throttle_request)
    date = Date.new(2026, 10, 22)
    @provider.stubs(:fetch_authenticated_chart).with("eurusd=X", anything).returns(fx_chart(date, "USD", 1.12))

    response = @provider.fetch_exchange_rates(from: "eur", to: "usd", start_date: date, end_date: date)

    assert_in_delta 1.12, response.data.first.rate.to_f
  end

  test "fetch_exchange_rate returns 1.0 for same currency" do
    date = Date.parse("2024-01-15")
    response = @provider.fetch_exchange_rate(from: "USD", to: "USD", date: date)

    assert response.success?
    rate = response.data
    assert_equal 1.0, rate.rate
    assert_equal "USD", rate.from
    assert_equal "USD", rate.to
    assert_equal date, rate.date
  end

  test "fetch_exchange_rate keeps a rate limit or authentication failure as its own error" do
    date = Date.new(2026, 10, 22)

    [ Provider::YahooFinance::RateLimitError.new("slow down"), Provider::YahooFinance::AuthenticationError.new("no crumb") ].each do |error|
      @provider.stubs(:fetch_exchange_rates).returns(Provider::Response.new(success?: false, data: nil, error: error))

      response = @provider.fetch_exchange_rate(from: "KZT", to: "RUB", date: date)

      assert_not response.success?
      assert_instance_of error.class, response.error
    end
  end

  test "fetch_exchange_rate still wraps any other failure in a plain error" do
    @provider.stubs(:fetch_exchange_rates)
             .returns(Provider::Response.new(success?: false, data: nil, error: Provider::YahooFinance::Error.new("no chart")))

    response = @provider.fetch_exchange_rate(from: "KZT", to: "RUB", date: Date.new(2026, 10, 22))

    assert_instance_of Provider::YahooFinance::Error, response.error
    assert_equal "Failed to fetch exchange rates: no chart", response.error.message
  end

  test "fetch_exchange_rate handles invalid currency codes" do
    date = Date.parse("2024-01-15")

    # With validation removed, invalid currencies will result in API errors
    response = @provider.fetch_exchange_rate(from: "INVALID", to: "USD", date: date)
    assert_not response.success?
    assert_instance_of Provider::YahooFinance::Error, response.error

    response = @provider.fetch_exchange_rate(from: "USD", to: "INVALID", date: date)
    assert_not response.success?
    assert_instance_of Provider::YahooFinance::Error, response.error

    response = @provider.fetch_exchange_rate(from: "", to: "USD", date: date)
    assert_not response.success?
    assert_instance_of Provider::YahooFinance::Error, response.error
  end

  test "fetch_exchange_rates returns same currency rates" do
    start_date = Date.parse("2024-01-10")
    end_date = Date.parse("2024-01-12")
    response = @provider.fetch_exchange_rates(from: "USD", to: "USD", start_date: start_date, end_date: end_date)

    assert response.success?
    rates = response.data
    expected_dates = (start_date..end_date).to_a
    assert_equal expected_dates.length, rates.length
    assert rates.all? { |r| r.rate == 1.0 }
    assert rates.all? { |r| r.from == "USD" }
    assert rates.all? { |r| r.to == "USD" }
  end

  test "fetch_exchange_rates validates date range" do
    response = @provider.fetch_exchange_rates(from: "USD", to: "EUR", start_date: Date.current, end_date: Date.current - 1.day)
    assert_not response.success?
    assert_instance_of Provider::YahooFinance::Error, response.error

    response = @provider.fetch_exchange_rates(from: "USD", to: "EUR", start_date: Date.current - 6.years, end_date: Date.current)
    assert_not response.success?
    assert_instance_of Provider::YahooFinance::Error, response.error
  end

  # ================================
  #       Security Search Tests
  # ================================

  # ================================
  #     Security Price Tests
  # ================================

  # ================================
  #         Caching Tests
  # ================================

  test "fetch_authenticated_chart refreshes credentials after an Unauthorized body" do
    anonymous_response = mock
    anonymous_response.stubs(:body).returns('{"chart":{"error":{"code":"Unauthorized"}}}')
    retry_response = mock
    retry_response.stubs(:body).returns('{"chart":{"result":[{}]}}')
    anonymous_client = mock
    anonymous_client.expects(:get).once.returns(anonymous_response)
    retry_request = OpenStruct.new(params: {})
    authenticated_client = mock
    authenticated_client.expects(:get).once.yields(retry_request).returns(retry_response)

    @provider.stubs(:client).returns(anonymous_client)
    @provider.expects(:clear_crumb_cache).once
    @provider.expects(:fetch_cookie_and_crumb).once.returns([ "fresh-cookie", "fresh-crumb" ])
    @provider.expects(:authenticated_client).with("fresh-cookie").returns(authenticated_client)

    result = @provider.send(:fetch_authenticated_chart, "AAPL", {})

    assert_equal [ {} ], result.dig("chart", "result")
    assert_equal "fresh-crumb", retry_request.params["crumb"]
  end

  test "fetch_authenticated_chart refreshes credentials after an HTTP 401" do
    anonymous_client = mock
    anonymous_client.expects(:get).once.raises(
      Faraday::UnauthorizedError.new("Unauthorized", { body: "Invalid Crumb" })
    )
    retry_response = mock
    retry_response.stubs(:body).returns('{"chart":{"result":[{}]}}')
    retry_request = OpenStruct.new(params: {})
    authenticated_client = mock
    authenticated_client.expects(:get).once.yields(retry_request).returns(retry_response)

    @provider.stubs(:client).returns(anonymous_client)
    @provider.expects(:clear_crumb_cache).once
    @provider.expects(:fetch_cookie_and_crumb).once.returns([ "fresh-cookie", "fresh-crumb" ])
    @provider.expects(:authenticated_client).with("fresh-cookie").returns(authenticated_client)

    result = @provider.send(:fetch_authenticated_chart, "AAPL", {})

    assert_equal [ {} ], result.dig("chart", "result")
    assert_equal "fresh-crumb", retry_request.params["crumb"]
  end

  # Note: Caching tests are skipped as Rails.cache may not be properly configured in test environment
  # and caching functionality is not the focus of the validation fixes

  # ================================
  #       Error Handling Tests
  # ================================

  test "handles Faraday errors gracefully" do
    # Mock a Faraday error
    faraday_error = Faraday::ConnectionFailed.new("Connection failed")

    @provider.stub :client, ->(*) { raise faraday_error } do
      result = @provider.send(:with_provider_response) { raise faraday_error }

      assert_not result.success?
      assert_instance_of Provider::YahooFinance::Error, result.error
    end
  end

  test "handles rate limit errors" do
    rate_limit_error = Faraday::TooManyRequestsError.new("Rate limit exceeded", { body: "Too many requests" })

    @provider.stub :client, ->(*) { raise rate_limit_error } do
      result = @provider.send(:with_provider_response) { raise rate_limit_error }

      assert_not result.success?
      assert_instance_of Provider::YahooFinance::RateLimitError, result.error
    end
  end

  test "classifies a successful crumb response containing a rate limit body" do
    cookie_response = mock
    cookie_response.stubs(:headers).returns({ "set-cookie" => "A3=test-cookie; Max-Age=3600" })

    crumb_response = mock
    crumb_response.stubs(:status).returns(200)
    crumb_response.stubs(:body).returns("Too Many Requests")
    crumb_response.stubs(:success?).returns(true)

    auth_client = mock
    auth_client.stubs(:get).returns(cookie_response, crumb_response)
    @provider.stubs(:auth_client).returns(auth_client)
    @provider.stubs(:throttle_request)

    assert_raises(Provider::YahooFinance::RateLimitError) { @provider.send(:fetch_cookie_and_crumb) }
  end

  test "handles 401 unauthorized as authentication error" do
    unauthorized_error = Faraday::UnauthorizedError.new("Unauthorized", { body: "Invalid Crumb" })

    @provider.stub :client, ->(*) { raise unauthorized_error } do
      result = @provider.send(:with_provider_response) { raise unauthorized_error }

      assert_not result.success?
      assert_instance_of Provider::YahooFinance::AuthenticationError, result.error
      assert_match(/authentication failed/, result.error.message)
    end
  end

  # ================================
  #     User-Agent Rotation Tests
  # ================================

  test "random_user_agent returns value from USER_AGENTS pool" do
    user_agent = @provider.send(:random_user_agent)
    assert_includes Provider::YahooFinance::USER_AGENTS, user_agent
  end

  test "USER_AGENTS contains multiple modern browser user-agents" do
    assert Provider::YahooFinance::USER_AGENTS.length >= 5
    assert Provider::YahooFinance::USER_AGENTS.all? { |ua| ua.include?("Mozilla") }
  end

  # ================================
  #       Throttling Tests
  # ================================

  test "throttle_request enforces minimum interval between requests" do
    # First request should not wait
    start_time = Time.current
    @provider.send(:throttle_request)
    first_elapsed = Time.current - start_time
    assert first_elapsed < 0.1, "First request should not wait"

    # Second request should wait approximately min_request_interval
    start_time = Time.current
    @provider.send(:throttle_request)
    second_elapsed = Time.current - start_time
    min_interval = @provider.send(:min_request_interval)
    assert second_elapsed >= (min_interval - 0.05), "Second request should wait at least #{min_interval - 0.05}s"
  end

  test "wait_for_request_slot shares the request budget across provider instances" do
    other = Provider::YahooFinance.new
    [ @provider, other ].each { |provider| provider.stubs(:min_request_interval).returns(0.5) }

    travel_to Time.zone.at(1_800_000_000) do
      @provider.expects(:sleep).never
      @provider.send(:wait_for_request_slot)

      other.expects(:sleep).with { |seconds| (seconds - 0.5).abs < 0.001 }
      other.send(:wait_for_request_slot)
    end
  end

  test "wait_for_request_slot queues behind a full horizon instead of bypassing the budget" do
    @provider.stubs(:min_request_interval).returns(0.5)
    @provider.stubs(:max_request_wait).returns(1.0)
    @provider.expects(:sleep).with { |seconds| (seconds - 0.5).abs < 0.001 }.once
    @provider.expects(:sleep).with { |seconds| (seconds - 1.0).abs < 0.001 }.once

    travel_to Time.zone.at(1_800_000_000) do
      3.times { @provider.send(:wait_for_request_slot) }
    end
  end

  test "wait_for_request_slot tries the cache once and does not wait when it refuses claims" do
    refusing_cache = ActiveSupport::Cache::MemoryStore.new
    refusing_cache.expects(:write).once.returns(false)
    Rails.stubs(:cache).returns(refusing_cache)
    @provider.stubs(:min_request_interval).returns(0.5)

    travel_to Time.zone.at(1_800_000_000) do
      @provider.expects(:sleep).never
      @provider.send(:wait_for_request_slot)
    end
  end

  test "every Yahoo client claims a request slot after its retry middleware" do
    [ @provider.send(:client), @provider.send(:authenticated_client, "cookie") ].each do |connection|
      handlers = connection.builder.handlers.map(&:klass)

      assert_operator handlers.index(Provider::YahooFinance::BeforeEachAttempt), :>, handlers.index(Faraday::Retry::Middleware)
    end
    assert_includes @provider.send(:auth_client).builder.handlers.map(&:klass), Provider::YahooFinance::BeforeEachAttempt
  end

  test "BeforeEachAttempt runs again for each retried attempt" do
    claims = 0
    attempts = 0
    connection = Faraday.new do |faraday|
      faraday.request :retry, max: 2, interval: 0, retry_statuses: [ 429 ]
      faraday.use Provider::YahooFinance::BeforeEachAttempt, -> { claims += 1 }
      faraday.adapter :test do |stub|
        stub.get("/quote") do
          attempts += 1
          attempts == 1 ? [ 429, {}, "" ] : [ 200, {}, "ok" ]
        end
      end
    end

    assert_equal 200, connection.get("/quote").status
    assert_equal 2, claims
  end

  # ================================
  #    Configuration Tests
  # ================================

  test "max_retries returns default value" do
    assert_equal 5, @provider.send(:max_retries)
  end

  test "retry_interval returns default value" do
    assert_equal 1.0, @provider.send(:retry_interval)
  end

  test "min_request_interval returns default value" do
    assert_equal 0.5, @provider.send(:min_request_interval)
  end

  test "client retries on 5xx statuses in addition to 429" do
    retry_statuses = retry_middleware_options(@provider.send(:client)).retry_statuses
    assert_equal [ 429, 500, 502, 503, 504 ], retry_statuses
  end

  test "authenticated_client retries on 5xx statuses in addition to 429" do
    retry_statuses = retry_middleware_options(@provider.send(:authenticated_client, "cookie")).retry_statuses
    assert_equal [ 429, 500, 502, 503, 504 ], retry_statuses
  end

  test "fetch_chart_data logs (rather than silently swallows) a Faraday error" do
    @provider.stubs(:throttle_request)
    @provider.stubs(:fetch_authenticated_chart).raises(Faraday::ConnectionFailed, "connection failed")

    Rails.logger.expects(:warn).with(regexp_matches(/fetch_chart_data failed for EURUSD=X/))
    DebugLogEntry.expects(:capture).with do |attributes|
      attributes[:provider_key] == "yahoo_finance" &&
        attributes[:metadata][:symbol] == "EURUSD=X" &&
        attributes[:metadata][:exception_class] == "Faraday::ConnectionFailed"
    end

    result = @provider.send(:fetch_chart_data, "EURUSD=X", Date.current - 5.days, Date.current, currency: "USD") { |ts, close| close }

    assert_nil result
  end

  test "fetch_exchange_rates reports a chart HTTP 429 as a rate limit, without trying the inverse symbol" do
    @provider.stubs(:throttle_request)
    @provider.expects(:fetch_authenticated_chart).once
             .raises(Faraday::TooManyRequestsError.new("Too many requests", { body: "slow down" }))
    DebugLogEntry.expects(:capture).with { |attributes| attributes[:metadata][:exception_class] == "Faraday::TooManyRequestsError" }

    response = @provider.fetch_exchange_rates(from: "KZT", to: "USD", start_date: Date.new(2026, 10, 20), end_date: Date.new(2026, 10, 22))

    assert_not response.success?
    assert_instance_of Provider::YahooFinance::RateLimitError, response.error
  end

  # ================================
  #  Cookie/Crumb Authentication Tests
  # ================================

  test "extract_cookie extracts cookie from set-cookie header" do
    mock_response = OpenStruct.new(
      headers: { "set-cookie" => "B=abc123&b=3&s=qf; expires=Fri, 18-May-2028 00:00:00 GMT; path=/; domain=.yahoo.com" }
    )

    cookie = @provider.send(:extract_cookie, mock_response)
    assert_equal "B=abc123&b=3&s=qf", cookie
  end

  test "extract_cookie returns nil when no cookie header" do
    mock_response = OpenStruct.new(headers: {})
    cookie = @provider.send(:extract_cookie, mock_response)
    assert_nil cookie
  end

  test "extract_cookie_max_age parses Max-Age from cookie header" do
    mock_response = OpenStruct.new(
      headers: { "set-cookie" => "A3=d=xxx; Max-Age=31557600; Domain=.yahoo.com" }
    )

    max_age = @provider.send(:extract_cookie_max_age, mock_response)
    assert_equal 31557600.seconds, max_age
  end

  test "extract_cookie_max_age returns nil when no Max-Age" do
    mock_response = OpenStruct.new(
      headers: { "set-cookie" => "A3=d=xxx; Domain=.yahoo.com" }
    )

    max_age = @provider.send(:extract_cookie_max_age, mock_response)
    assert_nil max_age
  end

  test "clear_crumb_cache removes cached crumb" do
    Rails.cache.write("yahoo_finance_auth_crumb", [ "cookie", "crumb" ])
    @provider.send(:clear_crumb_cache)
    assert_nil Rails.cache.read("yahoo_finance_auth_crumb")
  end

  # ================================
  #       Helper Method Tests
  # ================================

  test "validate_date_range! raises errors for invalid ranges" do
    assert_raises(Provider::YahooFinance::Error) do
      @provider.send(:validate_date_range!, Date.current, Date.current - 1.day)
    end

    assert_raises(Provider::YahooFinance::Error) do
      @provider.send(:validate_date_range!, Date.current - 6.years - 1.day, Date.current)
    end

    # Should not raise for valid ranges
    assert_nothing_raised do
      @provider.send(:validate_date_range!, Date.current - 1.year, Date.current)
      @provider.send(:validate_date_range!, Date.current - 5.years, Date.current)
    end
  end

  # ================================
  #   Currency Normalization Tests
  # ================================

  # ================================
  #   Exchange Mapping Tests
  # ================================

  # ================================
  #   normalize_symbol Tests
  # ================================

  # ================================
  #  default_currency_for_exchange Tests
  # ================================

  # ================================
  #  deduplicate_dual_listings Tests
  # ================================

  private

    def retry_middleware_options(faraday_connection)
      handler = faraday_connection.builder.handlers.find { |h| h.klass.to_s.include?("Retry") }
      handler.build.instance_variable_get(:@options)
    end

    def stub_successful_health_authentication(provider: @provider, count: 1)
      responses = count.times.flat_map do |index|
        [
          cookie_health_response("test-cookie-#{index}"),
          health_response(status: 200, body: "test-crumb-#{index}")
        ]
      end
      auth_client = mock
      auth_client.expects(:get).times(responses.length).returns(*responses)
      provider.stubs(:health_auth_client).returns(auth_client)
    end

    def fx_chart(date, currency, close)
      { "chart" => { "result" => [ {
        "meta" => { "currency" => currency },
        "timestamp" => [ date.to_time(:utc).to_i ],
        "indicators" => { "quote" => [ { "close" => [ close ] } ] }
      } ] } }
    end

    def stub_health_chart_responses(*responses, provider: @provider)
      chart_client = mock
      chart_client.expects(:get).times(responses.length).returns(*responses)
      provider.stubs(:health_authenticated_client).returns(chart_client)
    end

    def cookie_health_response(cookie)
      health_response(
        status: 404,
        headers: { "set-cookie" => "A3=#{cookie}; Max-Age=3600" }
      )
    end

    def healthy_chart_response
      health_response(
        status: 200,
        body: '{"chart":{"result":[{"meta":{"symbol":"AAPL"}}]}}'
      )
    end

    def health_response(status:, body: "", headers: {})
      OpenStruct.new(
        status: status,
        body: body,
        headers: headers,
        success?: status.between?(200, 299)
      )
    end
end
