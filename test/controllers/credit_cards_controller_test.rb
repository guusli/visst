require "test_helper"

class CreditCardsControllerTest < ActionDispatch::IntegrationTest
  include AccountableResourceInterfaceTest

  setup do
    sign_in @user = users(:family_admin)
    @account = accounts(:credit_card)
  end

  test "updates enable banking balance interpretation flag when linked" do
    enable_banking_account = create_linked_enable_banking_account

    get edit_credit_card_path(@account)
    assert_response :success
    assert_match "treat_balance_as_available_credit", response.body
    assert_match I18n.t("credit_cards.form.treat_balance_as_available_credit_label"), response.body

    patch credit_card_path(@account), params: {
      account: {
        name: @account.name,
        accountable_type: "CreditCard",
        enable_banking: { treat_balance_as_available_credit: "1" }
      }
    }

    assert_redirected_to @account
    assert enable_banking_account.reload.treat_balance_as_available_credit?
  end

  test "an edit saved through Turbo still applies the provider settings" do
    enable_banking_account = create_linked_enable_banking_account

    patch credit_card_path(@account),
      params: { account: { name: @account.name, accountable_type: "CreditCard", enable_banking: { treat_balance_as_available_credit: "1" } } },
      headers: { "Accept" => "text/vnd.turbo-stream.html" }, as: :turbo_stream

    assert_match %(action="redirect"), response.body
    assert enable_banking_account.reload.treat_balance_as_available_credit?
  end

  test "clears enable banking balance interpretation flag when toggled off" do
    enable_banking_account = create_linked_enable_banking_account
    enable_banking_account.update!(treat_balance_as_available_credit: true)

    patch credit_card_path(@account), params: {
      account: {
        name: @account.name,
        accountable_type: "CreditCard",
        enable_banking: { treat_balance_as_available_credit: "0" }
      }
    }

    assert_redirected_to @account
    assert_not enable_banking_account.reload.treat_balance_as_available_credit?
  end

  test "does not persist enable banking flag when the account update fails" do
    enable_banking_account = create_linked_enable_banking_account

    patch credit_card_path(@account), params: {
      account: {
        name: "",
        accountable_type: "CreditCard",
        enable_banking: { treat_balance_as_available_credit: "1" }
      }
    }

    assert_response :unprocessable_entity
    assert_not enable_banking_account.reload.treat_balance_as_available_credit?
  end

  test "handles malformed enable banking params without error" do
    create_linked_enable_banking_account

    patch credit_card_path(@account), params: {
      account: {
        name: @account.name,
        accountable_type: "CreditCard",
        enable_banking: "bogus"
      }
    }

    assert_redirected_to @account
  end

  test "ignores enable banking params for accounts without an enable banking link" do
    patch credit_card_path(@account), params: {
      account: {
        name: "Still works",
        accountable_type: "CreditCard",
        enable_banking: { treat_balance_as_available_credit: "1" }
      }
    }

    assert_redirected_to @account
    assert_equal "Still works", @account.reload.name
  end

  test "hides the lunch flow toggle for accounts without a lunch flow link" do
    get edit_credit_card_path(@account)

    assert_response :success
    assert_select "input[name='account[lunchflow][treat_balance_as_available_credit]']", count: 0
  end

  test "hides the Sophtron balance sign select for accounts without a Sophtron link" do
    get edit_credit_card_path(@account)

    assert_response :success
    assert_select "select[name='account[sophtron][balance_sign_override]']", count: 0
  end

  private
    def create_linked_enable_banking_account
      enable_banking_item = EnableBankingItem.create!(
        family: @account.family,
        name: "Test EB",
        country_code: "FR",
        application_id: "app_id",
        client_certificate: "cert"
      )
      enable_banking_account = EnableBankingAccount.create!(
        enable_banking_item: enable_banking_item,
        name: "Linked card",
        uid: "hash_cc",
        currency: "EUR",
        current_balance: 900.00,
        credit_limit: 1000.00
      )
      AccountProvider.create!(account: @account, provider: enable_banking_account)
      enable_banking_account
    end

    def create_linked_lunchflow_account
      lunchflow_item = LunchflowItem.new(family: @account.family, name: "Test Lunch Flow", api_key: "test_key")
      lunchflow_item.save!(validate: false)
      lunchflow_account = lunchflow_item.lunchflow_accounts.create!(
        name: "Linked card",
        account_id: "lf_linked_card",
        currency: "GBP",
        current_balance: 4983.83
      )
      AccountProvider.create!(account: @account, provider: lunchflow_account)
      lunchflow_account
    end

    def create_linked_simplefin_account
      simplefin_item = SimplefinItem.create!(
        family: @account.family,
        name: "Test SimpleFIN",
        access_url: "https://example.com/token"
      )
      simplefin_account = SimplefinAccount.create!(
        simplefin_item: simplefin_item,
        name: "Linked card",
        account_id: "simplefin-linked-card",
        currency: "USD",
        account_type: "credit",
        current_balance: -25
      )
      AccountProvider.create!(account: @account, provider: simplefin_account)
      simplefin_account
    end

    def create_linked_sophtron_account
      sophtron_item = @account.family.sophtron_items.create!(
        name: "Test Sophtron",
        user_id: "developer-user",
        access_key: Base64.strict_encode64("secret-key")
      )
      sophtron_account = sophtron_item.sophtron_accounts.create!(
        name: "Linked card",
        account_id: "sophtron-linked-card",
        currency: "USD",
        balance: -25
      )
      AccountProvider.create!(account: @account, provider: sophtron_account)
      sophtron_account
    end
end
