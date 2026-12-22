class UI::Account::Chart < ApplicationComponent
  include UI::Account::HiddenParamFields

  attr_reader :account

  # `activity_filters` are the activity feed's `q` params: the feed follows a
  # range dragged on this chart, and a period picked here keeps its filters.
  def initialize(account:, period: nil, activity_filters: nil)
    @account = account
    @period = period
    @activity_filters = activity_filters.to_h.stringify_keys
  end

  # The activity feed's own date params, which a range dragged on the chart
  # sets alongside the chart's, and the page param a new range drops.
  ACTIVITY_RANGE_PARAMS = [ %w[q[start_date] q[end_date]] ].freeze
  ACTIVITY_RESET_PARAMS = %w[page].freeze

  def period
    @effective_period ||= begin
      p = @period || Period.last_30_days
      acc_start = account.history_start_date if p.key == "all_time"
      if acc_start.present? && acc_start > p.start_date
        Period.new(key: "all_time", start_date: acc_start, end_date: p.end_date)
      else
        p
      end
    end
  end

  # Formatted main indicator.
  def view_balance_display
    account.balance_money.format
  end

  # Formatted family-currency amount for foreign-currency accounts. Nil when no conversion applies.
  def converted_balance_display
    converted_balance_money&.format
  end

  # Label displayed above the main indicator, based on account type.
  def title
    case account.accountable_type
    when "CreditCard"
      I18n.t("UI.account.chart.title.debt_balance")
    when "Loan"
      I18n.t("UI.account.chart.title.remaining_principal_balance")
    else
      I18n.t("UI.account.chart.title.balance")
    end
  end

  def foreign_currency?
    account.currency != account.family.currency
  end

  # Main indicator converted to the family currency for foreign-currency accounts,
  # or nil when no conversion applies (same currency or missing exchange rate).
  def converted_balance_money
    return nil unless foreign_currency?

    begin
      account.balance_money.exchange_to(account.family.currency)
    rescue Money::ConversionError
      nil
    end
  end

  # Read by the trend, its comparison label and the chart mount; built once.
  def series
    @series ||= account.balance_series(period: period)
  end

  def chart_data_json
    series.to_json
  end

  # The period links keep the activity feed's filters, except a date filter a
  # drag set: a preset replaces the dragged range, so activity dates equal to
  # that range's bounds go with it. Activity dates set to anything else were
  # set by hand and stay.
  def period_picker_extra_params
    with_activity_filters(activity_filters_outliving_range)
  end

  # The custom row re-applies the range already shown, so it keeps every
  # activity filter.
  def period_picker_custom_extra_params
    with_activity_filters(@activity_filters)
  end

  def trend
    series.trend
  end

  def comparison_label
    start_date = series.start_date
    return period.comparison_label if start_date.blank?

    if start_date > period.start_date
      I18n.t("UI.account.chart.vs_available_history")
    else
      period.comparison_label
    end
  end

  private
    def with_activity_filters(filters)
      filters.present? ? { q: filters } : {}
    end

    def activity_filters_outliving_range
      return @activity_filters if period.key.present?

      @activity_filters.reject do |key, value|
        (key == "start_date" && value == period.start_date.iso8601) ||
          (key == "end_date" && value == period.end_date.iso8601)
      end
    end
end
