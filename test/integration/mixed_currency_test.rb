require "test_helper"

# Every other fixture is USD, so the suite never combines two currencies and
# Money's currency guard would find nothing. This family mixes three: EUR
# family currency, and a EUR and a GBP account next to USD ones. Each path below must convert before it adds, subtracts or
# compares.
#
# Strict mode is off here on purpose: syncs rescue
# errors broadly, which would swallow a raised mismatch. In report mode every
# mismatch reaches Rails.error, so the tests assert that none was reported.
class MixedCurrencyTest < ActionDispatch::IntegrationTest
  setup do
    @strict_currency = Money.strict_currency?
    Money.strict_currency = false
    Money.reset_reported_mismatches!

    @user = users(:family_admin)
    @family = @user.family
    @user.update!(preferences: (@user.preferences || {}).merge("preview_features_enabled" => true))

    @family.update!(currency: "EUR")
    switch_currency(accounts(:depository), "EUR")
    switch_currency(accounts(:credit_card), "GBP")

    rates = { %w[USD EUR] => 0.9, %w[EUR USD] => 1.1, %w[GBP EUR] => 1.2, %w[EUR GBP] => 0.83, %w[USD GBP] => 0.75, %w[GBP USD] => 1.3 }
    rows = ((Date.current - 2.years)..Date.current).flat_map do |date|
      rates.map { |(from, to), rate| { from_currency: from, to_currency: to, date: date, rate: rate } }
    end
    ExchangeRate.upsert_all(rows, unique_by: %i[from_currency to_currency date])
  end

  teardown do
    Money.strict_currency = @strict_currency
    Money.reset_reported_mismatches!
  end

  test "syncs and transfer matching convert before combining amounts" do
    assert_no_currency_mismatch do
      @family.accounts.each do |account|
        syncer = Account::Syncer.new(account)
        syncer.perform_sync(Sync.create!(syncable: account))
        syncer.perform_post_sync
      end
      @family.auto_match_transfers!
    end
  end

  test "the dashboard, transactions and account pages convert before combining amounts" do
    sign_in @user

    assert_no_currency_mismatch do
      [ root_path, transactions_path, accounts_path, account_path(accounts(:credit_card)) ].each do |path|
        get path
        assert_response :success, "GET #{path}"
      end
    end
  end

  test "the probe sees a mismatch in report mode" do
    reports = capture_error_reports(Money::CurrencyMismatchError) { Money.new(200, :usd) - Money.new(180, :eur) }

    assert_equal 1, reports.size, "the probe must be able to see a mismatch, or the tests above prove nothing"
  end

  private
    def switch_currency(account, currency)
      account.update_columns(currency: currency)
      account.entries.update_all(currency: currency)
      account.balances.update_all(currency: currency)
    end

    def assert_no_currency_mismatch(&block)
      reports = capture_error_reports(Money::CurrencyMismatchError, &block)
      assert_empty reports.map { |report| "#{report.error.message} at #{report.context[:call_site]}" }
    end
end
