require "test_helper"

class AccountProviderTest < ActiveSupport::TestCase
  setup do
    @account = accounts(:depository)
    @family = families(:dylan_family)

    # Create provider items
    @bank_item = create_enable_banking_item(family: @family)

    # Create provider accounts
    @bank_account = create_enable_banking_account(item: @bank_item, name: "Checking", currency: "USD", current_balance: 1000)
  end

  test "prevents duplicate provider type for same account" do
    # Create first EnableBankingAccount link
    AccountProvider.create!(
      account: @account,
      provider: @bank_account
    )

    # Create another EnableBankingAccount
    another_bank_account = create_enable_banking_account(item: @bank_item, name: "Another account", currency: "USD", current_balance: 5000)

    # Should not be able to link another EnableBankingAccount to same account
    duplicate_provider = AccountProvider.new(
      account: @account,
      provider: another_bank_account
    )

    assert_not duplicate_provider.valid?
    assert_includes duplicate_provider.errors[:account_id], "has already been taken"
  end

  test "adapter method returns correct adapter" do
    provider = AccountProvider.create!(
      account: @account,
      provider: @bank_account
    )

    adapter = provider.adapter

    assert_kind_of Provider::EnableBankingAdapter, adapter
    assert_equal "enable_banking", adapter.provider_name
    assert_equal @account, adapter.account
  end

  test "destroying account_provider does not destroy the bank account" do
    provider = AccountProvider.create!(
      account: @account,
      provider: @bank_account
    )

    bank_account_id = @bank_account.id

    assert EnableBankingAccount.exists?(bank_account_id)

    provider.destroy!

    # It should remain (can enter "needs setup" state)
    assert EnableBankingAccount.exists?(bank_account_id)
  end
end
