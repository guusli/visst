class Account::MarketDataImporter
  attr_reader :account

  def initialize(account)
    @account = account
  end

  def import_exchange_rates
    return unless needs_exchange_rates?
    return unless ExchangeRate.provider

    exchange_rate_pair_dates.each do |(source, target), start_date|
      ExchangeRate.import_provider_rates(
        from: source,
        to: target,
        start_date: start_date,
        end_date: Date.current
      )
    end
  end

  # The currency pairs this account converts through, each with the earliest
  # date a rate is needed. Empty when the account needs no rates.
  def exchange_rate_pair_dates
    pair_dates = {}
    family_currency = account.family.primary_currency_code

    # 1. ENTRY-BASED PAIRS – currencies that differ from the account currency.
    # Each is also fetched against the family currency: transfer matching derives
    # cross rates through it and does not chain entry -> account -> family rates.
    account.entries
           .where.not(currency: account.currency)
           .group(:currency)
           .minimum(:date)
           .each do |source_currency, date|
      [ account.currency, family_currency ].uniq.each do |target_currency|
        next if target_currency == source_currency

        key = [ source_currency, target_currency ]
        pair_dates[key] = [ pair_dates[key], date ].compact.min
      end
    end

    # 2. ACCOUNT-BASED PAIR – convert the account currency to the family currency (if different)
    if foreign_account?
      key = [ account.currency, family_currency ]
      pair_dates[key] = [ pair_dates[key], account.start_date ].compact.min
    end

    pair_dates
  end

  private
    def needs_exchange_rates?
      has_multi_currency_entries? || foreign_account?
    end

    def has_multi_currency_entries?
      account.entries.where.not(currency: account.currency).exists?
    end

    def foreign_account?
      return false if account.family.nil?
      account.currency != account.family.primary_currency_code
    end
end
