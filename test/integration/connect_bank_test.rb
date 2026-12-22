require "test_helper"

# The path the app is for: a new user connects a bank through Enable Banking,
# and its transactions are listed, categorized by AI and shown on the dashboard.
class ConnectBankTest < ActionDispatch::IntegrationTest
  AUTHORIZATION_URL = "https://auth.enablebanking.com/start"

  setup do
    @bank = mock("Enable Banking")
    @bank.stubs(:get_aspsps).returns(aspsps: [ { name: "Swedbank", country: "SE", auth_methods: [ { name: "bankid", approach: "REDIRECT" } ] } ])
    @bank.stubs(:start_authorization).with { |**request| @state = request[:state] }.returns(url: AUTHORIZATION_URL, authorization_id: "authorization")
    @bank.stubs(:create_session).returns(session_id: "session", accounts: [ bank_account ], access: { valid_until: 90.days.from_now.iso8601 })
    @bank.stubs(:get_session).returns(accounts: [ "account-uid" ], status: "AUTHORIZED")
    @bank.stubs(:get_account_balances).returns(balances: [ { balance_type: "CLBD", balance_amount: { amount: "9750.00", currency: "SEK" }, credit_debit_indicator: "CRDT" } ])
    @bank.stubs(:get_account_transactions).returns(transactions: [ card_payment ])
    Provider::EnableBanking.stubs(:new).returns(@bank)
  end

  test "a new user connects a bank and sees its transactions categorized on the dashboard" do
    post registration_url, params: { user: { email: "new@example.com", password: "Password1!" } }
    user = User.find_by!(email: "new@example.com")
    patch user_url(user), params: { user: { first_name: "Kim", redirect_to: "onboarding_preferences", family_attributes: { id: user.family_id, name: "Home", country: "SE" } } }
    patch user_url(user), params: { user: { onboarded_at: Time.current, ai_enabled: true, redirect_to: "home", family_attributes: { id: user.family_id, currency: "SEK" } } }
    assert_redirected_to root_url

    post enable_banking_items_url, params: { enable_banking_item: { country_code: "SE", application_id: "app", client_certificate: OpenSSL::PKey::RSA.new(2048).to_pem } }
    connection = user.family.enable_banking_items.sole
    post authorize_enable_banking_item_url(connection), params: { aspsp_name: "Swedbank", country_code: "SE" }
    assert_redirected_to AUTHORIZATION_URL

    answer_ai_with "Groceries"
    perform_enqueued_jobs { get callback_enable_banking_items_url(code: "code", state: @state) }
    assert_redirected_to accounts_url

    bank_account = connection.enable_banking_accounts.sole
    perform_enqueued_jobs do
      post complete_account_setup_enable_banking_item_url(connection), params: { account_types: { bank_account.id => "Depository" }, account_subtypes: { bank_account.id => "checking" } }
    end
    account = user.family.accounts.sole
    assert_equal 9750, account.balance
    assert_equal "SEK", account.currency

    transaction = account.transactions.sole
    get transactions_url
    assert_select "##{dom_id(transaction.entry)}", text: /ICA Maxi/

    assert_equal "Groceries", transaction.category&.name, "the sync didn't have AI categorize what it brought in"

    get root_url
    assert_response :success
    assert_match "Groceries", response.body
    assert_match account.balance_money.format, CGI.unescapeHTML(response.body)
  end

  private
    def bank_account
      { uid: "account-uid", name: "Lönekonto", currency: "SEK", cash_account_type: "CACC", account_id: { iban: "SE4550000000058398257466" } } # pipelock:ignore IBAN
    end

    def card_payment
      {
        transaction_id: "t1", entry_reference: "r1", status: "BOOK", credit_debit_indicator: "DBIT",
        booking_date: Date.current.iso8601, transaction_amount: { amount: "250.00", currency: "SEK" },
        creditor: { name: "ICA Maxi" }, remittance_information: [ "ICA Maxi" ]
      }
    end

    # Puts every transaction it's asked about in the category.
    AnsweringAi = Struct.new(:category_name) do
      def model = "test"

      def complete_json(input:, **)
        { "categorizations" => JSON.parse(input)["transactions"].map { { "transaction_id" => _1["transaction_id"], "category_name" => category_name } } }
      end
    end

    def answer_ai_with(category_name)
      Provider::Openai.stubs(:configured?).returns(true)
      Provider::Openai.stubs(:from_settings).returns(AnsweringAi.new(category_name))
    end
end
