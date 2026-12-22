require "test_helper"

class Balance::MaterializerTest < ActiveSupport::TestCase
  include EntriesTestHelper
  include BalanceTestHelper

  setup do
    @account = families(:empty).accounts.create!(
      name: "Test",
      balance: 20000,
      cash_balance: 20000,
      currency: "USD",
      accountable: Depository.new
    )
  end

  # Regression: account.balance must never surface a future-dated balance row,
  # even if one exists in the table (e.g. left behind by a race between
  # overlapping syncs). purge_stale_balances is the primary defense, but
  # update_account_info must not rely on it exclusively -- see Entry#scheduled?.
  test "update_account_info ignores future-dated balance rows even if one exists" do
    create_balance(account: @account, date: Date.current, balance: 20000)
    create_balance(account: @account, date: 3.days.from_now.to_date, balance: 99000)

    Balance::Materializer.new(@account, strategy: :forward).send(:update_account_info)

    assert_equal 20000, @account.reload.balance
  end

  private

    def assert_balance_fields_persisted(expected_balances)
      expected_balances.each do |expected|
        persisted = @account.balances.find_by(date: expected.date)
        assert_not_nil persisted, "Balance for #{expected.date} should be persisted"

        # Check all balance component fields
        assert_equal expected.balance, persisted.balance
        assert_equal expected.cash_balance, persisted.cash_balance
        assert_equal expected.start_cash_balance, persisted.start_cash_balance
        assert_equal expected.start_non_cash_balance, persisted.start_non_cash_balance
        assert_equal expected.cash_inflows, persisted.cash_inflows
        assert_equal expected.cash_outflows, persisted.cash_outflows
        assert_equal expected.non_cash_inflows, persisted.non_cash_inflows
        assert_equal expected.non_cash_outflows, persisted.non_cash_outflows
        assert_equal expected.cash_adjustments, persisted.cash_adjustments
        assert_equal expected.non_cash_adjustments, persisted.non_cash_adjustments
        assert_equal expected.flows_factor, persisted.flows_factor
      end
    end

    def linked_investment_account
      account = families(:empty).accounts.create!(
        name: "Linked brokerage", balance: 10_000, cash_balance: 10_000, currency: "USD", accountable: Depository.new
      )
      item = create_enable_banking_item(family: account.family)
      account.account_providers.create!(provider: create_enable_banking_account(item: item, name: "Provider", currency: "USD"))
      account
    end
end
