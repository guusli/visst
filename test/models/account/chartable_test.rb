require "test_helper"

class Account::ChartableTest < ActiveSupport::TestCase
  test "batched sparkline versions match each account's own" do
    AccountProvider.create!(account: accounts(:depository), provider: create_enable_banking_account(item: enable_banking_items(:one)))
    accounts(:depository).balances.create!(date: 400.days.ago.to_date, balance: 1, currency: "USD")
    Sync.create!(syncable: accounts(:depository), status: "completed", completed_at: 1.hour.ago)
    all = Account.all.to_a

    assert_equal all.to_h { [ _1.id, Account.find(_1.id).sparkline_version ] }, Account.sparkline_versions(all)
  end

  test "balance_series charts this account over the requested period" do
    account = accounts(:depository)
    series = mock
    builder = mock(balance_series: series)

    Balance::ChartSeriesBuilder.expects(:new).with(
      account_ids: [ account.id ],
      currency: account.currency,
      period: Period.last_90_days,
      favorable_direction: account.favorable_direction,
      interval: nil
    ).returns(builder)

    assert_equal series, account.balance_series(period: Period.last_90_days)
  end

  test "does not normalize balance series for unlinked accounts" do
    account = accounts(:depository) # Unlinked account

    raw_series = Series.new(
      start_date: 5.years.ago.to_date,
      end_date: Date.current,
      interval: "1 month",
      values: [
        Series::Value.new(date: 5.years.ago.to_date, date_formatted: "", value: Money.new(0, "USD")),
        Series::Value.new(date: Date.current, date_formatted: "", value: Money.new(100, "USD"))
      ],
      favorable_direction: account.favorable_direction
    )

    builder = mock
    Balance::ChartSeriesBuilder.expects(:new).returns(builder)
    builder.expects(:balance_series).returns(raw_series)

    series = account.balance_series(period: Period.from_key("last_5_years"))
    assert_same raw_series, series
  end
end
