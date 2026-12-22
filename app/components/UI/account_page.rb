class UI::AccountPage < ApplicationComponent
  attr_reader :account, :chart_period, :reconciliation_indicator

  renders_one :activity_feed, ->(feed_data:, pagy:, search:, q: {}) { UI::Account::ActivityFeed.new(feed_data: feed_data, pagy: pagy, search: search, q: q) }

  def initialize(account:, chart_period: nil, reconciliation_indicator: nil)
    @account = account
    @chart_period = chart_period
    @reconciliation_indicator = reconciliation_indicator
  end

  def id
    dom_id(account, :container)
  end

  def broadcast_channel
    account
  end

  def broadcast_refresh!
    Turbo::StreamsChannel.broadcast_replace_to(broadcast_channel, target: id, renderable: self, layout: false)
  end

  def title
    account.name
  end

  def fx_coverage_start_date
    return @fx_coverage_start_date if defined?(@fx_coverage_start_date)

    result = nil
    if account.family.present? && account.currency != account.family.currency
      pair = ExchangeRatePair.for_pair(from: account.currency, to: account.family.currency)
      if pair.first_provider_rate_on.present?
        oldest_entry = account.entries.minimum(:date)
        if oldest_entry.present? && oldest_entry < pair.first_provider_rate_on
          result = pair.first_provider_rate_on
        end
      end
    end

    @fx_coverage_start_date = result
  end

  # The activity feed's filters. The feed follows a range dragged on the
  # chart, so the chart needs them to carry through a period pick.
  def activity_filters
    activity_feed? ? activity_feed.q : {}
  end
end
