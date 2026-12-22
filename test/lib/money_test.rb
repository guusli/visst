require "test_helper"
require "ostruct"

class MoneyTest < ActiveSupport::TestCase
  test "can create with default currency" do
    value = Money.new(1000)
    assert_equal 1000, value.amount
  end

  test "can create with custom currency" do
    value1 = Money.new(1000, :EUR)
    value2 = Money.new(1000, :eur)
    value3 = Money.new(1000, "eur")
    value4 = Money.new(1000, "EUR")

    assert_equal value1.currency.iso_code, value2.currency.iso_code
    assert_equal value2.currency.iso_code, value3.currency.iso_code
    assert_equal value3.currency.iso_code, value4.currency.iso_code
  end

  test "equality tests amount and currency" do
    assert_equal Money.new(1000), Money.new(1000)
    assert_not_equal Money.new(1000), Money.new(1001)
    assert_not_equal Money.new(1000, :usd), Money.new(1000, :eur)
  end

  test "can compare with zero Numeric" do
    assert_equal Money.new(0), 0
    assert_raises(TypeError) { Money.new(1) == 1 }
  end

  test "can negate" do
    assert_equal (-Money.new(1000)), Money.new(-1000)
  end

  test "can use comparison operators" do
    assert_operator Money.new(1000), :>, Money.new(999)
    assert_operator Money.new(1000), :>=, Money.new(1000)
    assert_operator Money.new(1000), :<, Money.new(1001)
    assert_operator Money.new(1000), :<=, Money.new(1000)
  end

  test "can add and subtract" do
    assert_equal Money.new(1000) + Money.new(1000), Money.new(2000)
    assert_equal Money.new(1000) + 1000, Money.new(2000)
    assert_equal Money.new(1000) - Money.new(1000), Money.new(0)
    assert_equal Money.new(1000) - 1000, Money.new(0)
  end

  test "can multiply" do
    assert_equal Money.new(1000) * 2, Money.new(2000)
    assert_raises(TypeError) { Money.new(1000) * Money.new(2) }
  end

  test "can divide" do
    assert_equal Money.new(1000) / 2, Money.new(500)
    assert_equal Money.new(1000) / Money.new(500), 2
    assert_raise(TypeError) { 1000 / Money.new(2) }
  end

  test "mixing currencies raises in strict mode" do
    usd = Money.new(200, :usd)
    eur = Money.new(180, :eur)

    assert Money.strict_currency?, "development and test run in strict mode"

    %i[+ - / <=> > < >= <=].each do |operator|
      error = assert_raises(Money::CurrencyMismatchError, "#{operator} must not mix currencies") { usd.public_send(operator, eur) }
      assert_equal "USD", error.left_currency
      assert_equal "EUR", error.right_currency
    end
  end

  test "amounts in different currencies are not equal, without raising" do
    assert_not_equal Money.new(100, :usd), Money.new(100, :eur)
    assert_not Money.new(100, :usd) == Money.new(100, :eur)
  end

  test "same currency and Numeric operands are unaffected by strict mode" do
    assert_equal Money.new(380, :eur), Money.new(200, :eur) + Money.new(180, :eur)
    assert_equal Money.new(20, :eur), Money.new(200, :eur) - 180
    assert_operator Money.new(1, :eur), :>, 0
  end

  test "outside strict mode a mismatch is reported once per call site and keeps the legacy result" do
    strict = Money.strict_currency?
    Money.strict_currency = false
    Money.reset_reported_mismatches!

    results = []
    reports = capture_error_reports(Money::CurrencyMismatchError) do
      3.times { results << Money.new(200, :usd) - Money.new(180, :eur) }
    end

    assert_equal [ Money.new(20, :usd) ] * 3, results
    assert_equal 1, reports.size
  ensure
    Money.strict_currency = strict
    Money.reset_reported_mismatches!
  end

  test "mismatch reports keep coming once the per-process memory is full" do
    Money.reset_reported_mismatches!
    Money::REPORTED_MISMATCHES_LIMIT.times { |i| assert Money.first_mismatch_report?([ :-, "USD", "EUR", "site #{i}" ]) }

    assert Money.first_mismatch_report?([ :-, "USD", "EUR", "a new call site" ]), "a new call site must still be reported"
    assert_not Money.first_mismatch_report?([ :-, "USD", "EUR", "a new call site" ])
  ensure
    Money.reset_reported_mismatches!
  end

  test "operator order does not matter" do
    assert_equal Money.new(1000) + 1000, 1000 + Money.new(1000)
    assert_equal Money.new(1000) - 1000, 1000 - Money.new(1000)
    assert_equal Money.new(1000) * 2, 2 * Money.new(1000)
  end

  test "can get absolute value" do
    assert_equal Money.new(1000).abs, Money.new(1000)
    assert_equal Money.new(-1000).abs, Money.new(1000)
  end

  test "can test if zero" do
    assert Money.new(0).zero?
    assert_not Money.new(1000).zero?
  end

  test "can test if negative" do
    assert Money.new(-1000).negative?
    assert_not Money.new(1000).negative?
  end

  test "can test if positive" do
    assert Money.new(1000).positive?
    assert_not Money.new(-1000).positive?
  end

  test "rounds for display using currency precision" do
    assert_equal Money.new(1000.9, :usd), Money.new(1000.899, :usd).for_display
    assert_equal Money.new(1001, :jpy), Money.new(1000.6, :jpy).for_display
  end

  test "formats INR amounts with the Indian numbering system" do
    assert_equal "₹0.00", Money.new(0, :inr).format
    assert_equal "₹50.00", Money.new(50, :inr).format
    assert_equal "₹999.00", Money.new(999, :inr).format
    assert_equal "₹1,000.00", Money.new(1000, :inr).format
    assert_equal "₹10,000.00", Money.new(10_000, :inr).format
    assert_equal "₹1,00,000.00", Money.new(100_000, :inr).format
    assert_equal "₹1,00,000", Money.new(100_000, :inr).format(precision: 0)
    assert_equal "₹12,34,567.89", Money.new(1_234_567.89, :inr).format
    assert_equal "-₹12,34,567.89", Money.new(-1_234_567.89, :inr).format
    assert_equal "₹1,00,00,000.00", Money.new(10_000_000, :inr).format
    assert_equal "₹12,34,56,789.50", Money.new(123_456_789.5, :inr).format
  end

  test "allows opting into Indian grouping for other currencies" do
    assert_equal "$1,00,000.00", Money.new(100_000, :usd).format(indian_grouping: true)
  end

  test "explicit unit overrides keep Indian grouping" do
    assert_equal "&#x20b9;1,00,000.00", Money.new(100_000, :inr).format(unit: "&#x20b9;")
  end

  test "converts currency when rate available" do
    ExchangeRate.expects(:find_or_fetch_rate).returns(OpenStruct.new(rate: 1.2))

    assert_equal Money.new(1000).exchange_to(:eur), Money.new(1000 * 1.2, :eur)
  end

  test "raises when no conversion rate available and no fallback provided" do
    ExchangeRate.expects(:find_or_fetch_rate).returns(nil)

    assert_raises(Money::ConversionError) do
      Money.new(1000).exchange_to(:jpy)
    end
  end

  test "conversion error names the currency pair and date it failed on" do
    error = Money::ConversionError.new(from_currency: "EUR", to_currency: "UAH", date: Date.new(2026, 9, 10))

    assert_equal "Couldn't find exchange rate from EUR to UAH on 2026-09-10", error.message
    assert_equal "EUR", error.from_currency
    assert_equal "UAH", error.to_currency
    assert_equal Date.new(2026, 9, 10), error.date
  end

  test "conversion error raised by exchange_to carries a descriptive message" do
    ExchangeRate.expects(:find_or_fetch_rate).returns(nil)

    error = assert_raises(Money::ConversionError) do
      Money.new(1000, :usd).exchange_to(:jpy, date: Date.new(2026, 9, 10))
    end

    assert_equal "Couldn't find exchange rate from USD to JPY on 2026-09-10", error.message
  end

  test "uses custom rate when provided" do
    ExchangeRate.expects(:find_or_fetch_rate).never

    assert_equal Money.new(1250, :jpy), Money.new(1000, :usd).exchange_to(:jpy, custom_rate: 1.25)
  end

  test "raises error when custom rate is invalid" do
  assert_raises(Money::ConversionError) do
    Money.new(1000).exchange_to(:jpy, custom_rate: 0)
  end

  assert_raises(Money::ConversionError) do
    Money.new(1000).exchange_to(:jpy, custom_rate: -1)
  end
end
end
