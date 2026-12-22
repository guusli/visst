require "test_helper"

class Account::ReconciliationIndicatorTest < ActiveSupport::TestCase
  setup do
    @account = families(:empty).accounts.create!(
      name: "Reconciliation account",
      balance: 0,
      currency: "USD",
      accountable: Depository.new
    )
  end

  test "is matched when every transaction is reconciled" do
    entry = @account.entries.create!(
      name: "Reconciled transaction",
      amount: 25,
      currency: @account.currency,
      date: Date.current,
      entryable: Transaction.new
    )
    entry.update!(reconciled_status: "reconciled")

    assert_equal :matched, Account::ReconciliationIndicator.for_accounts([ @account ])[@account.id]
  end

  test "needs attention when a transaction is unreconciled" do
    @account.entries.create!(
      name: "Unreconciled transaction",
      amount: 25,
      currency: @account.currency,
      date: Date.current,
      entryable: Transaction.new
    )

    assert_equal :needs_attention, Account::ReconciliationIndicator.for_accounts([ @account ])[@account.id]
  end

  test "has no indicator without statements or transactions" do
    account = families(:empty).accounts.create!(
      name: "Empty account",
      balance: 0,
      currency: "USD",
      accountable: Depository.new
    )

    assert_nil Account::ReconciliationIndicator.for_accounts([ account ])[account.id]
  end
end
