class Api::V1::DashboardController < Api::V1::BaseController
  def show
    period = requested_period
    dashboard = Dashboard.new(Current.family, period: period)
    cashflow, outflows = dashboard.cashflow, dashboard.outflows

    render json: {
      period: { key: period.key, start_date: period.start_date, end_date: period.end_date },
      currency: Current.family.currency,
      currency_symbol: dashboard.currency_symbol,
      cashflow: {
        nodes: cashflow[:nodes].map { |node| node.except(:filter_value) },
        links: cashflow[:links]
      },
      outflows: {
        total: outflows[:total],
        categories: outflows[:categories].map { |category| category.except(:id, :filter_value, :currency) }
      }
    }
  end

  private
    # Unlike the dashboard page this doesn't save the period as the user's
    # default, and refuses a bad one instead of falling back.
    def requested_period
      start_date, end_date = date_param(:start_date), date_param(:end_date)
      return Period.for_family(params[:period].presence || Current.user.default_period, Current.family) unless start_date || end_date

      raise InvalidParam, :start_date unless start_date && end_date && start_date <= end_date
      Period.custom(start_date: start_date, end_date: end_date)
    rescue Period::InvalidKeyError
      raise InvalidParam, :period
    end
end
