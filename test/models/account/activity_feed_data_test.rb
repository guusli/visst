require "test_helper"

class Account::ActivityFeedDataTest < ActiveSupport::TestCase
  include EntriesTestHelper

  setup do
    @family = families(:empty)
    @checking = @family.accounts.create!(name: "Test Checking", accountable: Depository.new, currency: "USD", balance: 0)
    @savings = @family.accounts.create!(name: "Test Savings", accountable: Depository.new, currency: "USD", balance: 0)
    @other = @family.accounts.create!(name: "Test Euro receipts", accountable: Depository.new, currency: "USD", balance: 0)

    @test_period_start = Date.current - 4.days

    setup_test_data
  end

  test "returns balance for date with complete balance history" do
    entries = @checking.entries.includes(:entryable).to_a
    feed_data = Account::ActivityFeedData.new(@checking, entries)

    activities = feed_data.entries_by_date
    day2_activity = find_activity_for_date(activities, @test_period_start + 1.day)

    assert_not_nil day2_activity
    assert_not_nil day2_activity.balance
    assert_equal 1100, day2_activity.balance.end_balance  # End of day 2
  end

  test "returns balance for first day" do
    entries = @checking.entries.includes(:entryable).to_a
    feed_data = Account::ActivityFeedData.new(@checking, entries)

    activities = feed_data.entries_by_date
    day1_activity = find_activity_for_date(activities, @test_period_start)

    assert_not_nil day1_activity
    assert_not_nil day1_activity.balance
    assert_equal 1000, day1_activity.balance.end_balance  # End of first day
  end

  test "returns nil balance when no balance exists for date" do
    @checking.balances.destroy_all

    entries = @checking.entries.includes(:entryable).to_a
    feed_data = Account::ActivityFeedData.new(@checking, entries)

    activities = feed_data.entries_by_date
    day1_activity = find_activity_for_date(activities, @test_period_start)

    assert_not_nil day1_activity
    assert_nil day1_activity.balance
    assert_nil day1_activity.projected_balance_money
  end

  test "projects a balance for a scheduled (future-dated) entry with no Balance row" do
    scheduled_date = Date.current + 5.days
    create_transaction(account: @checking, date: scheduled_date, amount: 150, name: "Scheduled bill")

    entries = @checking.entries.includes(:entryable).to_a
    feed_data = Account::ActivityFeedData.new(@checking, entries)

    activities = feed_data.entries_by_date
    scheduled_activity = find_activity_for_date(activities, scheduled_date)

    assert_not_nil scheduled_activity
    assert_nil scheduled_activity.balance
    assert_equal @checking.balance_money - Money.new(150, "USD"), scheduled_activity.projected_balance_money
  end

  test "identifies transfers for a specific date" do
    entries = @checking.entries.includes(:entryable).to_a
    feed_data = Account::ActivityFeedData.new(@checking, entries)

    activities = feed_data.entries_by_date

    # Day 2 has the transfer
    day2_activity = find_activity_for_date(activities, @test_period_start + 1.day)
    assert_not_nil day2_activity
    assert_equal 1, day2_activity.transfers.size
    assert_equal @transfer, day2_activity.transfers.first

    # Other days have no transfers
    day1_activity = find_activity_for_date(activities, @test_period_start)
    assert_not_nil day1_activity
    assert_empty day1_activity.transfers
  end

  test "returns complete ActivityDateData objects with all required fields" do
    entries = @other.entries.includes(:entryable).to_a
    feed_data = Account::ActivityFeedData.new(@other, entries)

    activities = feed_data.entries_by_date

    # Check that we get ActivityDateData objects
    assert activities.all? { |a| a.is_a?(Account::ActivityFeedData::ActivityDateData) }

    # Check that each ActivityDate has the required fields
    activities.each do |activity|
      assert_respond_to activity, :date
      assert_respond_to activity, :entries
      assert_respond_to activity, :balance
      assert_respond_to activity, :transfers
    end
  end

  private
    def find_activity_for_date(activities, date)
      activities.find { |a| a.date == date }
    end

    def setup_test_data
      # Create daily balances for checking account with new schema
      5.times do |i|
        date = @test_period_start + i.days
        prev_balance = i > 0 ? 1000 + ((i - 1) * 100) : 0

        @checking.balances.create!(
          date: date,
          balance: 1000 + (i * 100),  # Keep old field for now
          cash_balance: 1000 + (i * 100),  # Keep old field for now
          start_balance: prev_balance,
          start_cash_balance: prev_balance,
          start_non_cash_balance: 0,
          cash_inflows: i == 0 ? 1000 : 100,
          cash_outflows: 0,
          non_cash_inflows: 0,
          non_cash_outflows: 0,
          cash_adjustments: 0,
          non_cash_adjustments: 0,
          currency: "USD"
        )
      end

      # Create daily balances for investment account with cash_balance
      @other.balances.create!(
        date: @test_period_start,
        balance: 500,  # Keep old field for now
        cash_balance: 500,  # Keep old field for now
        start_balance: 0,
        start_cash_balance: 0,
        start_non_cash_balance: 0,
        cash_inflows: 500,
        cash_outflows: 0,
        non_cash_inflows: 0,
        non_cash_outflows: 0,
        cash_adjustments: 0,
        non_cash_adjustments: 0,
        currency: "USD"
      )
      @other.balances.create!(
        date: @test_period_start + 1.day,
        balance: 500,  # Keep old field for now
        cash_balance: 500,  # Keep old field for now
        start_balance: 500,
        start_cash_balance: 500,
        start_non_cash_balance: 0,
        cash_inflows: 0,
        cash_outflows: 0,
        non_cash_inflows: 0,
        non_cash_outflows: 0,
        cash_adjustments: 0,
        non_cash_adjustments: 0,
        currency: "USD"
      )
      @other.balances.create!(
        date: @test_period_start + 2.days,
        balance: 1900,  # Keep old field for now
        cash_balance: 400,  # Keep old field for now
        start_balance: 500,
        start_cash_balance: 500,
        start_non_cash_balance: 0,
        cash_inflows: 0,
        cash_outflows: 100,
        non_cash_inflows: 1500,
        non_cash_outflows: 0,
        cash_adjustments: 0,
        non_cash_adjustments: 0,
        currency: "USD"
      )

      # Day 1: Regular transaction
      create_transaction(
        account: @checking,
        date: @test_period_start,
        amount: -50,
        name: "Grocery Store"
      )

      # Day 2: Transfer between accounts
      @transfer = create_transfer(
        from_account: @checking,
        to_account: @savings,
        amount: 200,
        date: @test_period_start + 1.day
      )

      # Day 3: Foreign currency transaction
      create_transaction(
        account: @other,
        date: @test_period_start + 2.days,
        amount: -100,
        currency: "EUR",
        name: "International Wire"
      )

      # Create exchange rate for foreign currency
      ExchangeRate.create!(
        date: @test_period_start + 2.days,
        from_currency: "EUR",
        to_currency: "USD",
        rate: 1.1
      )

      # Day 4: Valuation
      create_valuation(
        account: @other,
        date: @test_period_start + 3.days,
        amount: 25
      )
    end
end
