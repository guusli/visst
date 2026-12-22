require "test_helper"
require "ostruct"

class MarketDataImporterTest < ActiveSupport::TestCase
  include ProviderTestHelper

  EXCHANGE_RATE_BUFFER      = 5.days

  setup do
    travel_to Time.current
    ExchangeRate.delete_all

    @provider = capable_provider("provider")
    Provider::Registry.any_instance
                      .stubs(:get_provider)
                      .with(:twelve_data)
                      .returns(@provider)
  end

  test "syncs required exchange rates" do
    family = Family.create!(name: "Smith", currency: "USD")
    family.accounts.create!(name: "Chequing",
                            currency: "CAD",
                            balance: 100,
                            accountable: Depository.new)

    # Seed stale rate so only the next missing day is fetched
    ExchangeRate.create!(from_currency: "CAD",
                         to_currency: "USD",
                         date: snapshot_start_date,
                         rate: 2.0)

    ExchangeRate.create!(from_currency: "USD",
                         to_currency: "CAD",
                         date: snapshot_start_date,
                         rate: 0.5)

    expected_start_date = (snapshot_start_date + 1.day) - EXCHANGE_RATE_BUFFER
    end_date            = Date.current.in_time_zone("America/New_York").to_date

    # Only the forward pair (CAD→USD) should be fetched; inverse (USD→CAD) is computed automatically
    @provider.expects(:fetch_exchange_rates)
             .with(from: "CAD",
                   to: "USD",
                   start_date: expected_start_date,
                   end_date: end_date)
             .returns(provider_success_response([
               OpenStruct.new(from: "CAD", to: "USD", date: snapshot_start_date, rate: 1.5)
             ]))

    before = ExchangeRate.count
    MarketDataImporter.new(mode: :snapshot).import_exchange_rates
    after  = ExchangeRate.count

    assert_operator after, :>, before + 1, "Should insert at least two new exchange-rate rows (forward + computed inverse)"
  end

  test "syncs account exchange rates into the primary currency when the family currency is blank or NULL" do
    blank_family = Family.create!(name: "Blank", currency: "USD")
    blank_family.update_column(:currency, "")
    null_family = Family.create!(name: "Null", currency: "USD")
    null_family.update_column(:currency, nil)

    [ blank_family, null_family ].each do |family|
      family.accounts.create!(name: "Chequing", currency: "CAD", balance: 100, accountable: Depository.new)
      family.accounts.create!(name: "Savings", currency: "USD", balance: 100, accountable: Depository.new)
    end

    # One CAD→USD fetch covers both families; the USD accounts already match the
    # USD fallback and need no rates.
    @provider.expects(:fetch_exchange_rates)
             .with(from: "CAD", to: "USD", start_date: anything, end_date: anything)
             .once
             .returns(provider_success_response([]))

    MarketDataImporter.new(mode: :snapshot).import_exchange_rates
  end

  test "syncs foreign entry currencies against the family currency as well as the account currency" do
    family = Family.create!(name: "Smith", currency: "USD")
    account = family.accounts.create!(name: "Chequing", currency: "CAD", balance: 100, accountable: Depository.new)
    account.entries.create!(date: 10.days.ago.to_date, amount: 10, currency: "GBP", name: "Card payment", entryable: Transaction.new)

    # GBP/CAD comes back empty, so GBP/USD is fetched again as its first USD leg.
    { %w[GBP CAD] => 1, %w[GBP USD] => 2, %w[CAD USD] => 1 }.each do |(from, to), calls|
      @provider.expects(:fetch_exchange_rates)
               .with(from: from, to: to, start_date: anything, end_date: anything)
               .times(calls)
               .returns(provider_success_response([]))
    end

    MarketDataImporter.new(mode: :snapshot).import_exchange_rates
  end

  private
    def snapshot_start_date
      MarketDataImporter::SNAPSHOT_DAYS.days.ago.to_date
    end
end
