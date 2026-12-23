class Api::V1::DashboardController < Api::V1::BaseController
  def show
    period = requested_period
    dashboard = Dashboard.new(Current.family, period: period)
    cashflow, outflows = dashboard.cashflow, dashboard.outflows

    render json: {
      period: period_json(period),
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
end
