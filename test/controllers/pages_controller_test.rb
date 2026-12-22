require "test_helper"

class PagesControllerTest < ActionDispatch::IntegrationTest
  include EntriesTestHelper
  include SqlQueryCapture

  setup do
    sign_in @user = users(:family_admin)
    @intro_user = users(:intro_user)
    @family = @user.family
  end

  test "dashboard" do
    get root_path
    assert_response :ok
  end

  test "inactive user's existing session is revoked" do
    session_record = @user.sessions.order(:created_at).last
    @user.update_column(:active, false)

    get root_path

    assert_redirected_to new_session_path
    assert_not Session.exists?(session_record.id)
  end

  test "update_preferences persists dashboard section width" do
    patch "/dashboard/preferences", params: {
      preferences: { dashboard_section_layout: { cashflow_sankey: { col_span: "single" } } }
    }, as: :json

    assert_response :ok
    assert_equal "single", @user.reload.dashboard_section_width("cashflow_sankey")
  end

  test "the Customize button is an icon named for screen readers" do
    get root_path

    assert_select "a[href='#{root_path(customize: true)}']", count: 2 do |links|
      links.each do |link|
        assert_equal I18n.t("pages.dashboard.customize.start"), link["aria-label"]
        assert_empty link.text.strip
      end
    end
  end

  test "dashboard leaves hidden sections out" do
    @user.update_dashboard_section_hidden("outflows_donut", true)

    get root_path

    assert_response :ok
    assert_select "section[data-section-key='outflows_donut']", count: 0
    assert_select "section[data-section-key='cashflow_sankey']"
    assert_select "form[action='#{dashboard_section_hidden_path("cashflow_sankey")}']", count: 0
  end

  test "customize mode offers hiding shown sections and re-adding hidden ones" do
    @user.update_dashboard_section_hidden("outflows_donut", true)

    get root_path(customize: true)

    assert_response :ok
    assert_select "section[data-section-key='cashflow_sankey'] form[action='#{dashboard_section_hidden_path("cashflow_sankey")}'] input[name='hidden'][value='true']"
    assert_select "form[action='#{dashboard_section_hidden_path("outflows_donut")}'] input[name='hidden'][value='false']"
    assert_select "button", text: I18n.t("pages.dashboard.outflows_donut.title")
  end

  test "update_preferences keeps a hidden widget's place when the saved order never listed it" do
    @user.update!(preferences: { "section_order" => %w[cashflow_sankey] })
    @user.update_dashboard_section_hidden("outflows_donut", true)

    patch "/dashboard/preferences", params: { preferences: { section_order: %w[cashflow_sankey] } }, as: :json

    assert_response :ok
    assert_equal %w[cashflow_sankey outflows_donut], @user.reload.dashboard_section_order
  end

  test "update_section_hidden hides and re-adds a section" do
    patch dashboard_section_hidden_path("outflows_donut"), params: { hidden: true }

    assert_redirected_to root_path(customize: true, hidden_section: "outflows_donut")
    assert_equal %w[outflows_donut], @user.reload.dashboard_hidden_sections

    patch dashboard_section_hidden_path("outflows_donut"), params: { hidden: false }

    assert_redirected_to root_path(customize: true, shown_section: "outflows_donut")

    assert_equal [], @user.reload.dashboard_hidden_sections
  end

  test "update_section_hidden keeps the dashboard's view params and focuses the changed widget" do
    view_params = { start_date: "2026-08-01", end_date: "2026-08-31" }

    patch dashboard_section_hidden_path("outflows_donut"), params: view_params.merge(hidden: true)

    assert_redirected_to root_path(view_params.merge(customize: true, hidden_section: "outflows_donut"))
  end

  test "customize mode carries the dashboard's view params through its links and buttons" do
    get root_path(customize: true, start_date: "2026-08-01", end_date: "2026-08-31")

    assert_select "a[href='#{root_path(start_date: "2026-08-01", end_date: "2026-08-31")}']", text: I18n.t("pages.dashboard.customize.done")
    assert_select "form[action='#{dashboard_section_hidden_path("cashflow_sankey")}'] input[name='start_date'][value='2026-08-01']"
  end

  test "customize mode focuses the widget that was just added back, or its re-add button once hidden" do
    @user.update_dashboard_section_hidden("outflows_donut", true)

    get root_path(customize: true, hidden_section: "outflows_donut")
    assert_select "form[action='#{dashboard_section_hidden_path("outflows_donut")}'] button[autofocus]"

    get root_path(customize: true, shown_section: "cashflow_sankey")
    assert_select "section[data-section-key='cashflow_sankey'][autofocus]"
  end

  test "dashboard points to Customize when every widget is hidden" do
    PagesController::DASHBOARD_SECTION_LAYOUTS.each_key { |key| @user.update_dashboard_section_hidden(key, true) }

    get root_path

    assert_response :ok
    assert_select "section[data-section-key]", count: 0
    assert_select "p", text: I18n.t("pages.dashboard.customize.all_hidden_title")
  end

  test "dashboard skips the data queries of hidden widgets" do
    %w[cashflow_sankey outflows_donut].each { |key| @user.update_dashboard_section_hidden(key, true) }
    IncomeStatement.any_instance.expects(:income_totals).never
    IncomeStatement.any_instance.expects(:expense_totals).never
    IncomeStatement.any_instance.expects(:net_category_totals).never

    get root_path

    assert_response :ok
  end

  test "update_section_hidden rejects unknown sections" do
    patch dashboard_section_hidden_path("not_a_widget"), params: { hidden: true }

    assert_response :not_found
    assert_equal [], @user.reload.dashboard_hidden_sections
  end

  test "update_preferences ignores malformed dashboard_section_layout without erroring" do
    assert_no_changes -> { @user.reload.dashboard_section_width("cashflow_sankey") } do
      patch "/dashboard/preferences", params: {
        preferences: { dashboard_section_layout: "not-a-hash" }
      }, as: :json
    end

    assert_response :ok
  end

  test "dashboard memoizes income statement period totals while rendering" do
    income_statement = IncomeStatement.new(@family)
    IncomeStatement.stubs(:new).returns(income_statement)

    fake_expense_period_total = IncomeStatement::PeriodTotal.new(
      classification: "expense",
      total: 0,
      currency: @family.currency,
      category_totals: []
    )

    fake_income_period_total = IncomeStatement::PeriodTotal.new(
      classification: "income",
      total: 0,
      currency: @family.currency,
      category_totals: []
    )

    income_statement.expects(:build_period_total)
      .with(classification: "expense", period: kind_of(Period))
      .once
      .returns(fake_expense_period_total)

    income_statement.expects(:build_period_total)
      .with(classification: "income", period: kind_of(Period))
      .once
      .returns(fake_income_period_total)

    get root_path

    assert_response :ok
  end

  test "dashboard renders sankey chart with subcategories" do
    # Create parent category with subcategory
    parent_category = @family.categories.create!(name: "Shopping", color: "#FF5733")
    subcategory = @family.categories.create!(name: "Groceries", parent: parent_category, color: "#33FF57")

    # Create transactions using helper
    create_transaction(account: @family.accounts.first, name: "General shopping", amount: 100, category: parent_category)
    create_transaction(account: @family.accounts.first, name: "Grocery store", amount: 50, category: subcategory)

    get root_path
    assert_response :ok
    assert_select "[data-controller='sankey-chart']"
  end

  test "dashboard renders sankey chart zoom controls and stable node ids" do
    parent_category = @family.categories.create!(name: "Shopping", color: "#FF5733")
    subcategory = @family.categories.create!(name: "Groceries", parent: parent_category, color: "#33FF57")

    create_transaction(account: @family.accounts.first, name: "General shopping", amount: 100, category: parent_category)
    create_transaction(account: @family.accounts.first, name: "Grocery store", amount: 50, category: subcategory)

    get root_path

    assert_response :ok
    assert_select "[data-sankey-chart-target='zoomOutButton'][hidden]", count: 2

    chart = css_select("[data-controller='sankey-chart']").first
    sankey_data = JSON.parse(chart["data-sankey-chart-data-value"])

    assert_includes sankey_data.fetch("nodes").map { |node| node.fetch("id") }, "cash_flow_node"
    assert sankey_data.fetch("nodes").any? { |node| node.fetch("id").start_with?("expense_") }
  end

  test "dashboard donut separates a letter currency symbol from the amount" do
    @family.update!(currency: "RON")
    account = @family.accounts.create!(name: "RON account", balance: 0, currency: "RON", accountable: Depository.new)
    category = @family.categories.create!(name: "Shopping", color: "#FF5733")
    create_transaction(account: account, name: "Shopping trip", amount: 1234.56, currency: "RON", category: category)

    get root_path

    assert_response :ok
    assert_select "#segment_#{category.id} [data-donut-chart-target='amount']", text: "Lei\u00A01,234.56"
  end

  test "dashboard sankey nodes carry a stable filter_value, including opposite-direction subcategories" do
    parent_category = @family.categories.create!(name: "Shopping", color: "#FF5733")
    subcategory = @family.categories.create!(name: "Rebate Program", parent: parent_category, color: "#33FF57")

    # Parent nets as an expense; the subcategory nets as income (more refunded than spent),
    # which routes it into the "opposite_subs" branch as its own standalone node.
    create_transaction(account: @family.accounts.first, name: "Shopping trip", amount: 100, category: parent_category)
    create_transaction(account: @family.accounts.first, name: "Rebate refund", amount: -30, category: subcategory)

    get root_path
    assert_response :ok

    chart = css_select("[data-controller='sankey-chart']").first
    sankey_data = JSON.parse(chart["data-sankey-chart-data-value"])
    nodes = sankey_data.fetch("nodes")

    opposite_node = nodes.find { |node| node.fetch("id").start_with?("income_sub_") }
    assert_not_nil opposite_node, "expected an opposite-direction subcategory node"
    assert_equal subcategory.name, opposite_node["filter_value"]

    parent_node = nodes.find { |node| node.fetch("id") == "expense_#{parent_category.id}" }
    assert_equal parent_category.name, parent_node["filter_value"]
  end

  test "dashboard says which currencies are left out of its totals" do
    @family.accounts.create!(name: "KRW Savings", balance: 1_000_000, currency: "KRW", accountable: Depository.new)

    get root_path
    assert_response :ok

    assert_select "[data-testid='missing-exchange-rates']", text: /No exchange rate from KRW to USD is stored yet, so some totals may leave out amounts in KRW/
  end

  test "dashboard does not name the currency of an account the member cannot see" do
    @family.accounts.create!(name: "Admin KRW", owner: users(:family_admin), balance: 1_000_000, currency: "KRW", accountable: Depository.new)
    sign_in users(:family_member)

    get root_path
    assert_response :ok

    assert_select "[data-testid='missing-exchange-rates']", count: 0
  end

  test "dashboard shows no exchange rate notes when every rate is current" do
    @family.accounts.create!(name: "EUR Savings", balance: 100, currency: "EUR", accountable: Depository.new)
    ExchangeRate.create!(from_currency: "EUR", to_currency: @family.currency, date: Date.current, rate: 1.1)

    get root_path
    assert_response :ok

    assert_select "[data-testid='missing-exchange-rates']", count: 0
    assert_select "[data-testid='stale-exchange-rates']", count: 0
  end

  test "dashboard says when today's totals use an out-of-date rate" do
    rate_date = 30.days.ago.to_date
    @family.accounts.create!(name: "JPY Savings", balance: 1_000_000, currency: "JPY", accountable: Depository.new)
    ExchangeRate.create!(from_currency: "JPY", to_currency: "USD", date: rate_date, rate: 0.0067)

    get root_path
    assert_response :ok

    assert_select "[data-testid='stale-exchange-rates']", text: /JPY from #{Regexp.escape(I18n.l(rate_date, format: :long))}/
    assert_select "[data-testid='missing-exchange-rates']", count: 0
  end

  test "a repeat dashboard load reads the exchange rate note currencies from the cache" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    @family.accounts.create!(name: "KRW Savings", balance: 1_000_000, currency: "KRW", accountable: Depository.new)
    currency_lists = /SELECT DISTINCT "(accounts|entries|trades|holdings)"."currency"/

    first, second = 2.times.map do
      ActiveRecord::Base.connection.clear_query_cache
      queries = capture_sql_queries { get root_path }
      assert_select "[data-testid='missing-exchange-rates']", text: /KRW/
      queries
    end

    assert_operator first.grep(currency_lists).size, :>, 0
    assert_empty second.grep(currency_lists)
    assert_operator second.size, :<, first.size
  end
end
