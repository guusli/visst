require "test_helper"

class SureConversionTest < ActiveSupport::TestCase
  include EntriesTestHelper

  setup do
    @family = families(:dylan_family)
    @investment = @family.accounts.create!(name: "Broker", balance: 500, currency: "USD", accountable: Depository.new)
    add_balance @investment, 2.months.ago.to_date.beginning_of_month, 300
    add_balance @investment, 2.months.ago.to_date.end_of_month, 350
    add_balance @investment, Date.current, 500
    sql "INSERT INTO investments (id, created_at, updated_at) VALUES ('#{@investment.accountable_id}', NOW(), NOW())"
    sql "UPDATE accounts SET accountable_type = 'Investment' WHERE id = '#{@investment.id}'"
    sql <<~SQL
      INSERT INTO entries (account_id, entryable_type, entryable_id, name, date, amount, currency, created_at, updated_at)
      VALUES ('#{@investment.id}', 'Trade', gen_random_uuid(), 'Buy', CURRENT_DATE, 100, 'USD', NOW(), NOW())
    SQL
  end

  test "a dry run reports the changes and makes none" do
    report = SureConversion.new.call

    assert_equal 1, report["Accounts turned into plain depository accounts"]
    assert_equal "Investment", accountable_type(@investment)
    assert_equal 1, trades
  end

  test "an investment account becomes a plain account with its month-end balances" do
    SureConversion.new(dry_run: false).call
    account = Account.find(@investment.id)

    assert_instance_of Depository, account.accountable
    assert_equal 0, trades
    assert_equal [ [ 2.months.ago.to_date.end_of_month, 350 ], [ Date.current, 500 ] ],
                 account.entries.where(entryable_type: "Valuation").order(:date).pluck(:date, :amount)

    Balance::Materializer.new(account, strategy: :forward).materialize_balances
    assert_equal 500, account.reload.balance
    assert_equal 350, account.balances.find_by(date: 2.months.ago.to_date.end_of_month).end_balance
  end

  test "an account of another bank connection keeps its history and can be linked again" do
    account = @family.accounts.create!(name: "Linked", balance: 900, currency: "USD", accountable: Depository.new)
    create_transaction(account: account, date: 5.days.ago.to_date, amount: 100)
    add_balance account, 10.days.ago.to_date, 1000
    add_balance account, Date.current, 900
    sql <<~SQL
      INSERT INTO account_providers (account_id, provider_type, provider_id, created_at, updated_at)
      VALUES ('#{account.id}', 'SimplefinAccount', gen_random_uuid(), NOW(), NOW())
    SQL

    SureConversion.new(dry_run: false).call
    account = Account.find(account.id)

    assert_not account.linked?
    Balance::Materializer.new(account, strategy: :forward).materialize_balances
    assert_equal 900, account.reload.balance
    assert_equal 1000, account.balances.find_by(date: 6.days.ago.to_date).end_balance
  end

  test "Enable Banking accounts and ordinary transactions are left alone" do
    links = AccountProvider.where(provider_type: "EnableBankingAccount").count
    transactions = Transaction.count

    SureConversion.new(dry_run: false).call

    assert_equal links, AccountProvider.count
    assert_equal transactions, Transaction.count
    assert_empty SureConversion.new.call
  end

  test "investment contributions become transfers" do
    entry = create_transaction(account: accounts(:depository), amount: 50)
    sql "UPDATE transactions SET kind = 'investment_contribution' WHERE id = '#{entry.entryable_id}'"

    SureConversion.new(dry_run: false).call

    assert Transaction.find(entry.entryable_id).funds_movement?
  end

  test "no unused table belongs to a model" do
    Rails.application.eager_load!
    used = ApplicationRecord.descendants.reject(&:abstract_class?).map(&:table_name)

    assert_empty SureConversion::UNUSED_TABLES & used
  end

  private
    def sql(statement) = ApplicationRecord.connection.execute(statement)

    def accountable_type(account)
      ApplicationRecord.connection.select_value("SELECT accountable_type FROM accounts WHERE id = '#{account.id}'")
    end

    def trades = Entry.where(entryable_type: "Trade").count

    def add_balance(account, date, amount)
      account.balances.create!(date: date, balance: amount, currency: account.currency, start_cash_balance: amount)
    end
end
