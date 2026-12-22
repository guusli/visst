require "test_helper"

class UI::Account::ChartTest < ViewComponent::TestCase
  include BalanceTestHelper

  setup do
    @account = accounts(:savings)
  end

  # jjmata on we-promise/sure#3474: the trend, its comparison label and the
  # chart mount all read the series. It is built once per render, not once per
  # reader.
  test "the card builds its balance series once per render" do
    loan_account = accounts(:loan)
    series = loan_account.balance_series(period: Period.last_30_days)
    loan_account.expects(:balance_series).once.returns(series)

    render_inline(UI::Account::Chart.new(account: loan_account))
  end

  test "scopes all_time period to account history_start_date when history postdates family oldest entry date" do
    account_opening = 60.days.ago.to_date
    @account.stubs(:history_start_date).returns(account_opening)

    family_oldest = 5.years.ago.to_date
    all_time_period = Period.new(key: "all_time", start_date: family_oldest, end_date: Date.current)

    component = UI::Account::Chart.new(account: @account, period: all_time_period)

    assert_equal "all_time", component.period.key
    assert_equal account_opening, component.period.start_date
    assert_equal Date.current, component.period.end_date
    assert_equal "1 day", component.period.interval
  end

  test "does not clamp non-all_time periods even if account opening postdates period start" do
    account_opening = 10.days.ago.to_date
    @account.stubs(:history_start_date).returns(account_opening)

    last_30_days = Period.from_key("last_30_days")
    component = UI::Account::Chart.new(account: @account, period: last_30_days)

    assert_equal "last_30_days", component.period.key
    assert_equal 30.days.ago.to_date, component.period.start_date
  end

  test "unlinked account with a transaction 2 years ago clamps all_time to 2 years with 1 week interval" do
    two_years_ago = 2.years.ago.to_date
    @account.stubs(:history_start_date).returns(two_years_ago)

    family_oldest = 10.years.ago.to_date
    all_time_period = Period.new(key: "all_time", start_date: family_oldest, end_date: Date.current)

    component = UI::Account::Chart.new(account: @account, period: all_time_period)

    assert_equal "all_time", component.period.key
    assert_equal two_years_ago, component.period.start_date
    assert_equal "1 week", component.period.interval
  end

  test "unlinked account with a transaction 10 years ago clamps all_time to 10 years with 1 month interval" do
    ten_years_ago = 10.years.ago.to_date
    @account.stubs(:history_start_date).returns(ten_years_ago)

    family_oldest = 15.years.ago.to_date
    all_time_period = Period.new(key: "all_time", start_date: family_oldest, end_date: Date.current)

    component = UI::Account::Chart.new(account: @account, period: all_time_period)

    assert_equal "all_time", component.period.key
    assert_equal ten_years_ago, component.period.start_date
    assert_equal "1 month", component.period.interval
  end

  test "unlinked account on 5Y period does not clamp period and shows full timeframe comparison" do
    two_years_ago = 2.years.ago.to_date
    @account.stubs(:history_start_date).returns(two_years_ago)

    last_5_years = Period.from_key("last_5_years")
    component = UI::Account::Chart.new(account: @account, period: last_5_years)

    assert_equal "last_5_years", component.period.key
    assert_equal 5.years.ago.to_date, component.period.start_date
    assert_equal "1 week", component.period.interval

    last_10_years = Period.from_key("last_10_years")
    ten_year_component = UI::Account::Chart.new(account: @account, period: last_10_years)
    assert_equal "last_10_years", ten_year_component.period.key
    assert_equal 10.years.ago.to_date, ten_year_component.period.start_date
    assert_equal "1 month", ten_year_component.period.interval

    # When series covers full period (unlinked account showing 0 baseline)
    mock_series = Series.new(
      start_date: 5.years.ago.to_date,
      end_date: Date.current,
      interval: "1 month",
      values: [
        Series::Value.new(date: 5.years.ago.to_date, date_formatted: "", value: Money.new(0, "USD")),
        Series::Value.new(date: Date.current, date_formatted: "", value: Money.new(100, "USD"))
      ],
      favorable_direction: @account.favorable_direction
    )
    component.stubs(:series).returns(mock_series)
    assert_equal "vs. 5 years ago", component.comparison_label
  end

  test "linked account on 5Y period with trimmed history shows vs available history comparison" do
    two_years_ago = 2.years.ago.to_date
    @account.stubs(:history_start_date).returns(two_years_ago)

    last_5_years = Period.from_key("last_5_years")
    component = UI::Account::Chart.new(account: @account, period: last_5_years)

    # Series normalized to 2 years ago (trimmed from 5 years ago)
    mock_series = Series.new(
      start_date: two_years_ago,
      end_date: Date.current,
      interval: "1 month",
      values: [
        Series::Value.new(date: two_years_ago, date_formatted: "", value: Money.new(0, "USD")),
        Series::Value.new(date: Date.current, date_formatted: "", value: Money.new(100, "USD"))
      ],
      favorable_direction: @account.favorable_direction
    )
    component.stubs(:series).returns(mock_series)
    assert_equal I18n.t("UI.account.chart.vs_available_history"), component.comparison_label
  end

  test "empty account with nil history_start_date leaves all_time period unchanged" do
    @account.stubs(:history_start_date).returns(nil)

    family_oldest = 5.years.ago.to_date
    all_time_period = Period.new(key: "all_time", start_date: family_oldest, end_date: Date.current)

    component = UI::Account::Chart.new(account: @account, period: all_time_period)

    assert_equal "all_time", component.period.key
    assert_equal family_oldest, component.period.start_date
  end

  test "a range dragged on the chart also sets the activity feed's dates and drops its page" do
    render_inline(UI::Account::Chart.new(account: accounts(:depository)))

    chart = page.find("#lineChart")
    assert_equal [ %w[q[start_date] q[end_date]] ], JSON.parse(chart["data-time-series-chart-linked-range-params-value"])
    assert_equal %w[page], JSON.parse(chart["data-time-series-chart-reset-params-value"])
  end

  test "preset links drop activity dates a drag set and keep the other activity filters" do
    range = Period.custom(start_date: Date.new(2026, 1, 5), end_date: Date.new(2026, 2, 10))

    links = period_links(range, "start_date" => "2026-01-05", "end_date" => "2026-02-10", "search" => "coffee")

    links[:presets].each do |q|
      assert_equal({ "search" => "coffee" }, q)
    end
    assert_equal({ "start_date" => "2026-01-05", "end_date" => "2026-02-10", "search" => "coffee" }, links[:custom])
  end

  test "preset links keep activity dates set to something other than the dragged range" do
    range = Period.custom(start_date: Date.new(2026, 1, 5), end_date: Date.new(2026, 2, 10))

    links = period_links(range, "start_date" => "2026-01-05", "end_date" => "2026-01-31")

    links[:presets].each do |q|
      assert_equal({ "end_date" => "2026-01-31" }, q)
    end
  end

  test "period links keep array activity filters from the permitted params" do
    range = Period.custom(start_date: Date.new(2026, 1, 5), end_date: Date.new(2026, 2, 10))
    filters = ActionController::Parameters.new(start_date: "2026-01-05", end_date: "2026-02-10", categories: %w[Food Rent])
      .permit(:start_date, :end_date, categories: [])

    links = period_links(range, filters)

    links[:presets].each do |q|
      assert_equal({ "categories" => %w[Food Rent] }, q)
    end
    assert_equal %w[Food Rent], links[:custom]["categories"]
  end

  test "preset links keep activity dates while a preset is shown" do
    links = period_links(Period.last_30_days, "start_date" => 30.days.ago.to_date.iso8601, "end_date" => Date.current.iso8601)

    assert_nil links[:custom]
    links[:presets].each do |q|
      assert_equal({ "start_date" => 30.days.ago.to_date.iso8601, "end_date" => Date.current.iso8601 }, q)
    end
  end

  private
    # A card chart whose balance series plots `amounts`, one a day up to today.
    def card_chart_plotting(account, *amounts)
      dates = amounts.each_index.map { |i| Date.current - (amounts.size - 1 - i) }
      component = UI::Account::Chart.new(account: account)
      component.stubs(:series).returns(Series.new(
        start_date: dates.first, end_date: dates.last, interval: "1 day",
        values: amounts.zip(dates).map { |amount, date| Series::Value.new(date: date, date_formatted: "", value: Money.new(amount, account.currency)) }
      ))
      component
    end

    def with_card_limit_alert_share(share)
      previous_share = UI::Account::Chart::CARD_LIMIT_ALERT_SHARE
      UI::Account::Chart.send(:remove_const, :CARD_LIMIT_ALERT_SHARE)
      UI::Account::Chart.const_set(:CARD_LIMIT_ALERT_SHARE, share)

      yield
    ensure
      UI::Account::Chart.send(:remove_const, :CARD_LIMIT_ALERT_SHARE)
      UI::Account::Chart.const_set(:CARD_LIMIT_ALERT_SHARE, previous_share)
    end

    def mounted_chart_data
      JSON.parse(page.find("[data-controller='time-series-chart']")["data-time-series-chart-data-value"])
    end

    # The activity `q` each period link carries: one per preset, and the
    # custom row's when a custom range is shown.
    def period_links(period, activity_filters)
      account = accounts(:depository)
      render_inline(UI::Account::Chart.new(account: account, period: period, activity_filters: activity_filters))

      queries = page.all("a[role='menuitemradio']").map do |link|
        Rack::Utils.parse_nested_query(URI.parse(link[:href]).query)
      end
      custom = queries.find { |query| query.key?("start_date") }
      { presets: (queries - [ custom ]).map { |query| query["q"] || {} }, custom: custom&.dig("q") }
    end

    # 10 shares at $100 market price; gain = 1000 - cost_basis * 10
    def create_holding(cost_basis:)
      Holding.create!(
        account: @account,
        security: securities(:aapl),
        date: Date.current,
        qty: 10,
        price: 100,
        amount: 1000,
        currency: @account.currency,
        cost_basis: cost_basis
      )
    end
end
