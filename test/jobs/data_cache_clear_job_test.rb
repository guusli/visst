require "test_helper"
require "ostruct"

class DataCacheClearJobTest < ActiveJob::TestCase
  include ProviderTestHelper

  setup do
    @provider = mock("provider")
    Provider::Registry.any_instance.stubs(:get_provider).returns(@provider)

    @family = Family.create!(name: "Cache clear", currency: "USD")
    @account = @family.accounts.create!(
      name: "Foreign savings",
      currency: "CAD",
      balance: 1000,
      accountable: Depository.new
    )
    ExchangeRate.create!(from_currency: "CAD", to_currency: "USD", date: Date.current, rate: 0.7)
  end

  test "reloads the exchange rates the family needs before its accounts sync" do
    @provider.stubs(:fetch_exchange_rates).returns(provider_success_response([
      OpenStruct.new(from: "CAD", to: "USD", date: Date.current, rate: 0.73)
    ]))

    DataCacheClearJob.perform_now(@family)

    assert_enqueued_jobs 1, only: SyncJob
    assert_equal 0.73, ExchangeRate.find_by(from_currency: "CAD", to_currency: "USD", date: Date.current)&.rate&.to_f,
      "account syncs must start with the refreshed CAD/USD rate"
  end

  test "rolls the delete back when the sync cannot be scheduled" do
    Family::MarketDataRefresher.any_instance.stubs(:refresh)
    balance = @account.balances.create!(date: 1.day.ago.to_date, balance: 1000, currency: "CAD")
    @family.stubs(:sync_later).raises(ActiveRecord::StatementInvalid, "connection lost")

    assert_raises(ActiveRecord::StatementInvalid) { DataCacheClearJob.perform_now(@family) }

    assert Balance.exists?(balance.id)
  end

  test "waits for a running sync instead of deleting the balances it writes" do
    Family::MarketDataRefresher.any_instance.expects(:refresh).never
    balance = @account.balances.create!(date: 1.day.ago.to_date, balance: 1000, currency: "CAD")
    @account.syncs.create!(status: "syncing")

    assert_enqueued_with(job: DataCacheClearJob, args: [ @family ]) do
      DataCacheClearJob.perform_now(@family)
    end

    assert Balance.exists?(balance.id)
    assert_no_enqueued_jobs only: SyncJob
  end

  test "waits when a sync starts while the market data is refreshed" do
    Family::MarketDataRefresher.any_instance.stubs(:refresh).with { @family.syncs.create!(status: "pending") }
    balance = @account.balances.create!(date: 1.day.ago.to_date, balance: 1000, currency: "CAD")

    assert_enqueued_with(job: DataCacheClearJob, args: [ @family ]) do
      DataCacheClearJob.perform_now(@family)
    end

    assert Balance.exists?(balance.id)
  end

  test "locks the family's accounts before it checks for running syncs" do
    Family::MarketDataRefresher.any_instance.stubs(:refresh)
    queries = []
    callback = ->(*, payload) { queries << payload[:sql] }

    ActiveSupport::Notifications.subscribed(callback, "sql.active_record") do
      DataCacheClearJob.perform_now(@family)
    end

    lock_index = queries.index { |sql| sql.match?(/FROM "accounts".*FOR UPDATE/m) }
    sync_check_index = queries.rindex { |sql| sql.match?(/FROM "syncs"/) && sql.include?("EXISTS") || sql.match?(/SELECT 1 AS one FROM "syncs"/) }
    assert lock_index, "accounts are not locked"
    assert lock_index < sync_check_index, "accounts are locked only after the running-sync check"
  end
end
