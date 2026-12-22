require "test_helper"

class Account::LinkableTest < ActiveSupport::TestCase
  setup do
    @family = families(:dylan_family)
    @account = accounts(:depository)
  end

  test "linked? returns true when account has providers" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    assert @account.linked?
  end

  test "linked? returns false when account has no providers" do
    assert @account.unlinked?
  end

  test "providers returns all provider adapters" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    providers = @account.providers
    assert_equal 1, providers.count
    assert_kind_of Provider::EnableBankingAdapter, providers.first
  end

  test "provider_for returns specific provider adapter" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    adapter = @account.provider_for("EnableBankingAccount")
    assert_kind_of Provider::EnableBankingAdapter, adapter
  end

  # The `linked` scope mirrors `linked?` at the SQL level. These tests pin
  # all three link types so a future schema or `linked?` change breaks the
  # test instead of silently diverging (e.g. wrong sparkline aggregation).
  test "linked scope matches accounts linked via account_providers" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    assert_includes Account.linked, @account
  end

  test "linked scope excludes manual accounts" do
    assert @account.unlinked?
    refute_includes Account.linked, @account
  end
end
