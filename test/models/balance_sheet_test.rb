require "test_helper"

class BalanceSheetTest < ActiveSupport::TestCase
  setup do
    @family = families(:empty)
  end

  test "calculates total liabilities" do
    assert_equal 0, total(BalanceSheet.new(@family).liabilities)

    create_account(balance: 1000, accountable: CreditCard.new)
    create_account(balance: 5000, accountable: CreditCard.new)
    create_account(balance: 10000, accountable: Depository.new) # ignored

    assert_equal 1000 + 5000, total(BalanceSheet.new(@family).liabilities)
  end

  # Counted at 1, ¥1,000,000 added $1,000,000 to the total (#3640).
  test "an account in a currency with no rate at all is left out of totals" do
    ExchangeRate.stubs(:find_or_fetch_rate).returns(nil)
    create_account(balance: 50000, accountable: Depository.new)
    create_account(balance: 1_000_000, currency: "JPY", accountable: Depository.new)

    assert_equal 50000, total(BalanceSheet.new(@family).assets)
  end

  test "an account converts at the latest stored rate however old" do
    ExchangeRate.stubs(:find_or_fetch_rate).returns(nil)
    ExchangeRate.create!(from_currency: "JPY", to_currency: "USD", date: 60.days.ago.to_date, rate: 0.007)
    create_account(balance: 50000, accountable: Depository.new)
    create_account(balance: 1_000_000, currency: "JPY", accountable: Depository.new)

    assert_equal 57000, total(BalanceSheet.new(@family).assets)
  end

  test "disabled accounts do not affect totals" do
    create_account(balance: 1000, accountable: CreditCard.new)
    create_account(balance: 10000, accountable: Depository.new)

    other_liability = create_account(balance: 5000, accountable: CreditCard.new)
    other_liability.disable!

    assert_equal 10000, total(BalanceSheet.new(@family).assets)
    assert_equal 1000, total(BalanceSheet.new(@family).liabilities)
  end

  test "excluded accounts do not affect totals" do
    create_account(balance: 1000, accountable: CreditCard.new)
    create_account(balance: 10000, accountable: Depository.new)

    excluded_asset = create_account(balance: 5000, accountable: Depository.new)
    excluded_asset.update!(exclude_from_reports: true)

    assert_equal 10000, total(BalanceSheet.new(@family).assets)
    assert_equal 1000, total(BalanceSheet.new(@family).liabilities)
  end

  test "excluded accounts still have their own balance in account groups" do
    create_account(balance: 1000, accountable: Depository.new)
    excluded_asset = create_account(balance: 5000, accountable: Depository.new)
    excluded_asset.update!(exclude_from_reports: true)

    asset_groups = BalanceSheet.new(@family).assets.account_groups
    depository_group = asset_groups.find { |ag| ag.name == Depository.display_name }

    assert_equal 1000, depository_group.total
    assert depository_group.accounts.any?(&:exclude_from_reports?)
  end

  test "group totals skip shared accounts not included in the member's finances" do
    member = users(:new_email)
    included_account = create_account(balance: 1000, accountable: Depository.new)
    excluded_account = create_account(balance: 2000, accountable: Depository.new)
    included_account.share_with!(member, include_in_finances: true)
    excluded_account.share_with!(member, include_in_finances: false)

    assets = BalanceSheet.new(@family, user: member).assets
    depository_group = assets.account_groups.find { |ag| ag.name == Depository.display_name }

    assert_includes depository_group.accounts.map(&:id), excluded_account.id
    assert_equal 1000, depository_group.total
  end

  test "calculates liability group totals" do
    create_account(balance: 1000, accountable: CreditCard.new)
    create_account(balance: 2000, accountable: CreditCard.new)
    create_account(balance: 3000, accountable: Loan.new)
    create_account(balance: 5000, accountable: Loan.new)
    create_account(balance: 10000, accountable: Depository.new) # ignored

    liability_groups = BalanceSheet.new(@family).liabilities.account_groups

    assert_equal 2, liability_groups.size
    assert_equal 1000 + 2000, liability_groups.find { |ag| ag.name == CreditCard.display_name }.total
    assert_equal 3000 + 5000, liability_groups.find { |ag| ag.name == Loan.display_name }.total
  end

  test "sorts accounts alphabetically ignoring case" do
    user = users(:empty)
    user.update!(default_account_order: "name_asc")
    create_account(name: "cherry", balance: 0, accountable: Depository.new, owner: user)
    create_account(name: "Banana", balance: 0, accountable: Depository.new, owner: user)
    create_account(name: "apple", balance: 0, accountable: Depository.new, owner: user)

    names = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:name)

    assert_equal %w[apple Banana cherry], names
  end

  # The sidebar reads names through NameSortKey, so an accented or spelled-out
  # letter sits with its letter rather than after "z".
  test "sorts an accented name with its letter" do
    user = users(:empty)
    user.update!(default_account_order: "name_asc")
    %w[Zulu écu Æble Bravo].each do |name|
      create_account(name: name, balance: 0, accountable: Depository.new, owner: user)
    end

    names = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:name)

    assert_equal %w[Æble Bravo écu Zulu], names
  end

  # The column allows NULL although the model validates presence; such a
  # balance sorts as 0 rather than failing the page.
  test "sorts an account with no balance as zero" do
    user = users(:empty)
    user.update!(default_account_order: "balance_asc")
    create_account(name: "Small", balance: 1, accountable: Depository.new, owner: user)
    create_account(name: "Empty", balance: 100, accountable: Depository.new, owner: user).update_column(:balance, nil)

    names = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:name)

    assert_equal %w[Empty Small], names
  end

  test "sorts accounts by balance converted to the family currency" do
    user = users(:empty)
    user.update!(default_account_order: "balance_desc")
    ExchangeRate.stubs(:rates_for).returns({ "EUR" => 2 })
    create_account(name: "Dollars", balance: 150, currency: "USD", accountable: Depository.new, owner: user)
    create_account(name: "Euros", balance: 100, currency: "EUR", accountable: Depository.new, owner: user)

    names = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:name)

    assert_equal %w[Euros Dollars], names
  end

  test "sorts by balance across family-currency and fractionally converted accounts" do
    user = users(:empty)
    ExchangeRate.stubs(:rates_for).returns({ "EUR" => BigDecimal("1.55") })
    create_account(name: "Low", balance: 150, currency: "USD", accountable: Depository.new, owner: user)
    create_account(name: "Euros", balance: 100, currency: "EUR", accountable: Depository.new, owner: user)
    create_account(name: "High", balance: 160, currency: "USD", accountable: Depository.new, owner: user)

    user.update!(default_account_order: "balance_asc")
    names = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:name)
    assert_equal %w[Low Euros High], names

    user.update!(default_account_order: "balance_desc")
    names = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:name)
    assert_equal %w[High Euros Low], names
  end

  test "breaks balance and name ties by id so the order stays fixed" do
    user = users(:empty)
    accounts = 3.times.map do
      create_account(name: "Same", balance: 100, accountable: Depository.new, owner: user)
    end
    expected = accounts.map(&:id).sort

    %w[name_asc balance_asc].each do |order|
      user.update!(default_account_order: order)
      ids = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:id)
      assert_equal expected, ids, "#{order} should tie-break by id"
    end

    %w[name_desc balance_desc].each do |order|
      user.update!(default_account_order: order)
      ids = BalanceSheet.new(@family, user: user).assets.account_groups.first.accounts.map(&:id)
      assert_equal expected.reverse, ids, "#{order} should tie-break by id"
    end
  end

  test "sorts accounts in the user's manual order, new accounts last alphabetically" do
    user = users(:empty)
    user.update!(default_account_order: "manual")
    checking = create_account(name: "Checking", balance: 0, accountable: Depository.new, owner: user)
    savings = create_account(name: "Savings", balance: 0, accountable: Depository.new, owner: user)
    create_account(name: "Brokerage", balance: 0, accountable: Depository.new, owner: user)
    create_account(name: "Another", balance: 0, accountable: Depository.new, owner: user)
    card = create_account(name: "Card", balance: 0, accountable: CreditCard.new, owner: user)

    user.update_manual_account_order("depository", [ savings.id, checking.id ])
    user.update_manual_account_order("credit_card", [ card.id ])

    balance_sheet = BalanceSheet.new(@family, user: user)

    assert_equal %w[Savings Checking Another Brokerage], balance_sheet.assets.account_groups.first.accounts.map(&:name)
    assert_equal %w[Card], balance_sheet.liabilities.account_groups.first.accounts.map(&:name)
  end

  private
    def total(classification_group)
      classification_group.account_groups.sum(&:total)
    end

    def create_account(attributes = {})
      account = @family.accounts.create! name: "Test", currency: "USD", **attributes
      account
    end
end
