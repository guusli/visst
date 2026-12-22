require "test_helper"

class IncomeStatementTest < ActiveSupport::TestCase
  include EntriesTestHelper

  setup do
    @family = families(:empty)

    @income_category = @family.categories.create! name: "Income"
    @food_category = @family.categories.create! name: "Food"
    @groceries_category = @family.categories.create! name: "Groceries", parent: @food_category

    @checking_account = @family.accounts.create! name: "Checking", currency: @family.currency, balance: 5000, accountable: Depository.new
    @credit_card_account = @family.accounts.create! name: "Credit Card", currency: @family.currency, balance: 1000, accountable: CreditCard.new
    @loan_account = @family.accounts.create! name: "Mortgage", currency: @family.currency, balance: 50000, accountable: Loan.new

    create_transaction(account: @checking_account, amount: -1000, category: @income_category)
    create_transaction(account: @checking_account, amount: 200, category: @groceries_category)
    create_transaction(account: @credit_card_account, amount: 300, category: @groceries_category)
    create_transaction(account: @credit_card_account, amount: 400, category: @groceries_category)
  end

  test "totals are served from the cache until an entry changes or a new day starts" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    period = Period.last_30_days
    IncomeStatement::Totals.expects(:new).times(3).returns(stub(call: []))

    2.times { IncomeStatement.new(@family).expense_totals(period: period) }
    create_transaction(account: @checking_account, amount: 10, category: @food_category)
    2.times { IncomeStatement.new(@family).expense_totals(period: period) }
    # Scheduled entries are excluded as of "today", so yesterday's result must
    # not be served once one of them has arrived.
    travel_to(Date.current + 1.day) { IncomeStatement.new(@family).expense_totals(period: period) }
  end

  test "cache freshness key changes through account deletion lifecycle and does not revert" do
    empty_account = @family.accounts.create!(
      name: "Empty Account",
      currency: @family.currency,
      balance: 0,
      accountable: Depository.new
    )

    @checking_account.touch
    k0 = IncomeStatement.new(@family.reload).send(:cache_freshness_key)

    empty_account.mark_for_deletion!
    k1 = IncomeStatement.new(@family.reload).send(:cache_freshness_key)

    empty_account.destroy!
    k2 = IncomeStatement.new(@family.reload).send(:cache_freshness_key)

    assert_not_equal k0, k1
    assert_not_equal k1, k2
    # Regression assertion for #4200: ensure key does not revert to pre-deletion state (k0)
    assert_not_equal k0, k2
  end

  test "calculates expenses for a period" do
    income_statement = IncomeStatement.new(@family)
    expense_totals = income_statement.expense_totals(period: Period.last_30_days)

    expected_total_expense = 200 + 300 + 400

    assert_equal expected_total_expense, expense_totals.total
    assert_equal expected_total_expense, expense_totals.category_totals.find { |ct| ct.category.id == @groceries_category.id }.total
    assert_equal expected_total_expense, expense_totals.category_totals.find { |ct| ct.category.id == @food_category.id }.total
  end

  test "totals exclude scheduled entries until their date arrives" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    Entry.joins(:account).where(accounts: { family_id: @family.id }).destroy_all

    travel_to Date.current.beginning_of_month + 14.days do
      create_transaction(account: @checking_account, amount: 100, date: Date.current)
      create_transaction(account: @checking_account, amount: 250, date: Date.tomorrow)
      period = Period.custom(start_date: Date.current.beginning_of_month, end_date: Date.current.end_of_month)
      statement = IncomeStatement.new(@family)

      assert_equal 100, statement.expense_totals(period: period).total
    end
  end

  test "totals refresh when the family currency changes" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    ExchangeRate.create!(from_currency: "USD", to_currency: "EUR", date: Date.current, rate: 0.9)
    period = Period.current_month

    assert_equal 900, IncomeStatement.new(@family).expense_totals(period: period).total
    @family.update!(currency: "EUR")
    assert_equal 810, IncomeStatement.new(@family).expense_totals(period: period).total
  end

  test "totals refresh when an exchange rate changes" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    @family.update!(currency: "EUR")
    rate = ExchangeRate.create!(from_currency: "USD", to_currency: "EUR", date: Date.current, rate: 0.9)
    period = Period.current_month

    assert_equal 810, IncomeStatement.new(@family).expense_totals(period: period).total
    travel 1.second do
      rate.update!(rate: 0.8)
      assert_equal 720, IncomeStatement.new(@family).expense_totals(period: period).total
    end
  end

  test "orphaned categories still count as root category totals" do
    orphan_category = @family.categories.create! name: "Orphaned Category"
    orphan_category.update_column(:parent_id, SecureRandom.uuid)
    create_transaction(account: @checking_account, amount: 123, category: orphan_category)

    expense_totals = IncomeStatement.new(@family).expense_totals(period: Period.last_30_days)

    assert_equal 200 + 300 + 400 + 123, expense_totals.total
    assert_equal 123, expense_totals.category_totals.find { |ct| ct.category.id == orphan_category.id }.total
  end

  test "memoizes expense and income period totals across repeated calculations" do
    income_statement = IncomeStatement.new(@family)
    period = Period.last_30_days

    expense_period_total = IncomeStatement::PeriodTotal.new("expense", 900, @family.currency, [])
    income_period_total = IncomeStatement::PeriodTotal.new("income", 1000, @family.currency, [])

    income_statement.expects(:build_period_total).with(classification: "expense", period: period).once.returns(expense_period_total)
    income_statement.expects(:build_period_total).with(classification: "income", period: period).once.returns(income_period_total)

    income_statement.net_category_totals(period: period)
    income_statement.expense_totals(period: period)
    income_statement.income_totals(period: period)
    income_statement.net_category_totals(period: period)
  end

  test "calculates income for a period" do
    income_statement = IncomeStatement.new(@family)
    income_totals = income_statement.income_totals(period: Period.last_30_days)

    expected_total_income = 1000

    assert_equal expected_total_income, income_totals.total
    assert_equal expected_total_income, income_totals.category_totals.find { |ct| ct.category.id == @income_category.id }.total
  end

  test "excludes regular transfers from income statement calculations" do
    # Create a regular transfer between accounts
    create_transaction(account: @checking_account, amount: 500, kind: "funds_movement")
    create_transaction(account: @credit_card_account, amount: -500, kind: "funds_movement")

    income_statement = IncomeStatement.new(@family)

    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 900, income_statement.expense_totals(period: Period.last_30_days).total
  end

  test "includes loan payments as expenses in income statement" do
    # Create a loan payment transaction
    create_transaction(account: @checking_account, amount: 1000, category: nil, kind: "loan_payment")

    income_statement = IncomeStatement.new(@family)

    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 1900, income_statement.expense_totals(period: Period.last_30_days).total # 900 + 1000
  end

  test "excludes one-time transactions from income statement calculations" do
    # Create a one-time transaction
    create_transaction(account: @checking_account, amount: 250, category: @groceries_category, kind: "one_time")

    income_statement = IncomeStatement.new(@family)

    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 900, income_statement.expense_totals(period: Period.last_30_days).total
  end

  test "excludes payment transactions from income statement calculations" do
    # Create a payment transaction (credit card payment)
    create_transaction(account: @checking_account, amount: 300, category: nil, kind: "cc_payment")

    income_statement = IncomeStatement.new(@family)

    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 900, income_statement.expense_totals(period: Period.last_30_days).total
  end

  test "excludes excluded transactions from income statement calculations" do
    # Create an excluded transaction
    excluded_transaction_entry = create_transaction(account: @checking_account, amount: 250, category: @groceries_category)
    excluded_transaction_entry.update!(excluded: true)

    income_statement = IncomeStatement.new(@family)

    # Should exclude excluded transactions
    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 900, income_statement.expense_totals(period: Period.last_30_days).total
  end

  # A flag PostgreSQL cannot cast to boolean used to raise
  # PG::InvalidTextRepresentation and take the whole statement down.
  test "a pending flag PostgreSQL cannot cast neither raises nor counts" do
    assert_statement_leaves_out_flagged_expense("maybe")
  end

  # Transaction#pending? (and so the Pending badge) calls "no" pending;
  # PostgreSQL's ::boolean called it posted and counted it.
  test "a \"no\" pending flag is pending, as Transaction#pending? says" do
    assert_statement_leaves_out_flagged_expense("no")
  end

  test "handles transactions without categories" do
    # Create transaction without category
    create_transaction(account: @checking_account, amount: 150, category: nil)

    income_statement = IncomeStatement.new(@family)

    # Should still include uncategorized transaction in totals
    assert_equal 1050, income_statement.expense_totals(period: Period.last_30_days).total # 900 + 150
  end

  # Exclude-from-reports tests
  test "excludes transactions from accounts with exclude_from_reports set" do
    excluded_account = @family.accounts.create!(
      name: "Excluded Checking",
      currency: @family.currency,
      balance: 3000,
      accountable: Depository.new,
      exclude_from_reports: true
    )

    create_transaction(account: excluded_account, amount: 500, category: @groceries_category)
    create_transaction(account: excluded_account, amount: -300, category: @income_category)

    income_statement = IncomeStatement.new(@family)

    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 900, income_statement.expense_totals(period: Period.last_30_days).total
  end

  test "includes transactions from accounts without exclude_from_reports" do
    included_account = @family.accounts.create!(
      name: "Included Checking",
      currency: @family.currency,
      balance: 3000,
      accountable: Depository.new,
      exclude_from_reports: false
    )

    create_transaction(account: included_account, amount: 100, category: @groceries_category)

    income_statement = IncomeStatement.new(@family)

    assert_equal 1000, income_statement.income_totals(period: Period.last_30_days).total
    assert_equal 1000, income_statement.expense_totals(period: Period.last_30_days).total
  end

  # net_category_totals tests
  test "net_category_totals nets expense and refund in the same category" do
    Entry.joins(:account).where(accounts: { family_id: @family.id }).destroy_all

    # $200 expense and $50 refund both on Food
    create_transaction(account: @checking_account, amount: 200, category: @food_category)
    create_transaction(account: @checking_account, amount: -50, category: @food_category)

    net = IncomeStatement.new(@family).net_category_totals(period: Period.last_30_days)

    assert_equal 150, net.total_net_expense
    assert_equal 0, net.total_net_income

    food_net = net.net_expense_categories.find { |ct| ct.category.id == @food_category.id }
    assert_not_nil food_net
    assert_equal 150, food_net.total
    assert_in_delta 100.0, food_net.weight, 0.1
  end

  test "net_category_totals places category on income side when refunds exceed expenses" do
    Entry.joins(:account).where(accounts: { family_id: @family.id }).destroy_all

    # $100 expense but $250 refund on Food => net income of 150
    create_transaction(account: @checking_account, amount: 100, category: @food_category)
    create_transaction(account: @checking_account, amount: -250, category: @food_category)

    net = IncomeStatement.new(@family).net_category_totals(period: Period.last_30_days)

    assert_equal 0, net.total_net_expense
    assert_equal 150, net.total_net_income

    food_net = net.net_income_categories.find { |ct| ct.category.id == @food_category.id }
    assert_not_nil food_net
    assert_equal 150, food_net.total

    # Should not appear on expense side
    assert_nil net.net_expense_categories.find { |ct| ct.category.id == @food_category.id }
  end

  test "reuses totals_query for income and expense in the same period" do
    income_statement = IncomeStatement.new(@family)
    period = Period.last_30_days

    totals_query_calls = 0
    income_statement.singleton_class.prepend(Module.new do
      define_method(:totals_query) do |**kwargs|
        totals_query_calls += 1
        super(**kwargs)
      end
    end)

    income_statement.income_totals(period: period)
    income_statement.expense_totals(period: period)

    assert_equal 1, totals_query_calls
  end

  private
    def assert_statement_leaves_out_flagged_expense(flag)
      flagged = create_transaction(account: @checking_account, amount: 250, category: @groceries_category)
      flagged.entryable.update!(extra: { "enable_banking" => { "pending" => flag } })
      assert flagged.entryable.pending?, "pending? should call #{flag.inspect} pending"

      assert_equal 900, IncomeStatement.new(@family).expense_totals(period: Period.last_30_days).total
    end
end
