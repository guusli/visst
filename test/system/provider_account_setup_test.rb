require "application_system_test_case"

# After a bank is authorized, its accounts are set up in one dialog: choosing an
# account type shows that type's subtypes, and the choices create the accounts.
class ProviderAccountSetupTest < ApplicationSystemTestCase
  setup do
    @item = enable_banking_items(:one)
    @bank_account = create_enable_banking_account(item: @item, name: "Everyday")
    sign_in users(:family_admin)
  end

  test "choosing an account type shows its subtype and sets up the account with both" do
    visit accounts_path
    find("a[href='#{setup_accounts_enable_banking_item_path(@item)}']", match: :first).click

    types = "account_types[#{@bank_account.id}]"
    subtypes = "account_subtypes[#{@bank_account.id}]"
    find("select[name='#{types}'] option[value='CreditCard']").select_option
    assert_no_selector "select[name='#{subtypes}'] option[value='savings']", visible: true
    find("select[name='#{types}'] option[value='Depository']").select_option
    find("select[name='#{subtypes}'] option[value='savings']").select_option

    assert_difference -> { @item.family.accounts.count }, 1 do
      click_on I18n.t("enable_banking_items.setup_accounts.create_accounts")
      assert_current_path accounts_path
    end

    account = @bank_account.reload.account
    assert_equal "Depository", account.accountable_type
    assert_equal "savings", account.subtype
  end
end
