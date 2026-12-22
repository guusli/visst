class Balance::ChartSeriesBuilder
  def initialize(account_ids:, currency:, period: Period.last_30_days, interval: nil,
                 favorable_direction: "up", account_active_until_dates: {}, strict_currency_conversion: false)
    @strict_currency_conversion = strict_currency_conversion
    @account_ids = account_ids
    @currency = currency
    @period = period
    @interval = interval
    @favorable_direction = favorable_direction
    @account_active_until_dates = account_active_until_dates.compact
      .transform_keys(&:to_s)
      .transform_values { |date| date.to_date.iso8601 }
  end

  def balance_series(require_valued_balance: false)
    data = query_data
    data = [] if require_valued_balance && data.none? { |row| row[:has_valued_balance] }
    build_series(data)
  rescue => e
    Rails.logger.error "Balance series error: #{e.message} for accounts #{@account_ids}"
    raise
  end

  # Currencies the balance series leaves out of at least one of its days: an
  # account holds a balance then and there is no usable rate to convert it.
  def missing_currencies
    query_data.flat_map { |row| row[:missing_currencies] || [] }.uniq.sort
  end

  private
    attr_reader :account_ids, :currency, :period, :favorable_direction, :account_active_until_dates

    def interval
      @interval || period.interval
    end

    def build_series(data)
      values = data.map do |datum|
        if @strict_currency_conversion && datum[:missing_currencies].present?
          raise Money::ConversionError.new(from_currency: datum[:missing_currencies].min, to_currency: currency, date: datum.date)
        end
        Series::Value.new(
          date: datum.date,
          date_formatted: Series.format_date(datum.date),
          value: Money.new(datum.end_balance, currency),
          trend: Trend.new(
            current: Money.new(datum.end_balance, currency),
            previous: Money.new(datum.start_balance, currency),
            favorable_direction: favorable_direction
          )
        )
      end

      Series.new(
        start_date: period.start_date,
        end_date: period.end_date,
        interval: interval,
        values: values,
        favorable_direction: favorable_direction
      )
    end

    def query_data
      @query_data ||= Balance.find_by_sql([
        query,
        {
          account_ids: account_ids,
          target_currency: currency,
          start_date: period.start_date,
          end_date: period.end_date,
          interval: interval,
          sign_multiplier: sign_multiplier,
          account_active_until_dates_json: account_active_until_dates.to_json
        }
      ])
    rescue => e
      Rails.logger.error "Query data error: #{e.message} for accounts #{account_ids}, period #{period.start_date} to #{period.end_date}"
      raise
    end

    # Since the query aggregates the *net* of assets - liabilities, this means that if we're looking at
    # a single liability account, we'll get a negative set of values.  This is not what the user expects
    # to see.  When favorable direction is "down" (i.e. liability, decrease is "good"), we need to invert
    # the values by multiplying by -1.
    def sign_multiplier
      favorable_direction == "down" ? -1 : 1
    end

    # 1 for an account already in the target currency, else the rate the
    # lateral join below found. NULL when the currency has no usable rate, so
    # the account drops out of the day's sum rather than counting at 1.
    # Strict conversion raises on that same gap instead (see missing_currencies).
    def balance_rate_sql
      "CASE WHEN accounts.currency = :target_currency THEN 1 WHEN er.rate > 0 THEN er.rate END"
    end

    def query
      <<~SQL
        WITH dates AS (
          SELECT generate_series(DATE :start_date, DATE :end_date, :interval::interval)::date AS date
          UNION DISTINCT
          SELECT :end_date::date  -- Ensure end date is included
        ),
        account_windows AS (
          SELECT
            account_window.account_id::uuid AS account_id,
            account_window.active_until_date::date AS active_until_date
          FROM jsonb_each_text(CAST(:account_active_until_dates_json AS jsonb))
            AS account_window(account_id, active_until_date)
        ),
        selected_accounts AS (
          SELECT accounts.*, account_windows.active_until_date
          FROM accounts
          LEFT JOIN account_windows ON account_windows.account_id = accounts.id
          WHERE accounts.id = ANY(array[:account_ids]::uuid[])
        )
        SELECT
          d.date,
          BOOL_OR(last_bal.end_balance IS NOT NULL AND (#{balance_rate_sql}) IS NOT NULL) AS has_valued_balance,
          ARRAY_AGG(DISTINCT accounts.currency) FILTER (
            WHERE accounts.currency <> :target_currency
              AND last_bal.end_balance <> 0 AND (er.rate IS NULL OR er.rate <= 0)
          ) AS missing_currencies,
          -- Use flows_factor: already handles asset (+1) vs liability (-1)
          COALESCE(SUM(last_bal.end_balance * last_bal.flows_factor * #{balance_rate_sql} * :sign_multiplier::integer), 0) AS end_balance,
          -- Previous balances: the level at the start of the date. A row dated
          -- on the date gives its start columns. A row carried forward from an
          -- earlier day is a level already reached, so its end columns are the
          -- opening level; its start columns describe that earlier day.
          COALESCE(SUM(
            CASE WHEN last_bal.date = d.date THEN last_bal.start_balance ELSE last_bal.end_balance END
              * last_bal.flows_factor * #{balance_rate_sql} * :sign_multiplier::integer
          ), 0) AS start_balance
        FROM dates d
        LEFT JOIN selected_accounts accounts
          ON accounts.active_until_date IS NULL OR d.date <= accounts.active_until_date
        LEFT JOIN LATERAL (
          SELECT b.date,
                 b.end_balance,
                 b.start_balance,
                 b.flows_factor
          FROM balances b
          WHERE b.account_id = accounts.id
            AND b.currency = accounts.currency
            AND b.date <= d.date
          ORDER BY b.date DESC
          LIMIT 1
        ) last_bal ON TRUE
        LEFT JOIN LATERAL (
          SELECT COALESCE(
            (SELECT er.rate
             FROM exchange_rates er
             WHERE er.from_currency = accounts.currency
               AND er.to_currency = :target_currency
               AND er.date <= d.date
               AND er.rate > 0
             ORDER BY er.date DESC
             LIMIT 1),
            (SELECT er.rate
             FROM exchange_rates er
             WHERE er.from_currency = accounts.currency
               AND er.to_currency = :target_currency
               AND er.date > d.date
               AND er.rate > 0
             ORDER BY er.date ASC
             LIMIT 1)
          ) AS rate
        ) er ON TRUE
        GROUP BY d.date
        ORDER BY d.date
      SQL
    end
end
