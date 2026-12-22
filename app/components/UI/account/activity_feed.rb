class UI::Account::ActivityFeed < ApplicationComponent
  include UI::Account::HiddenParamFields

  attr_reader :feed_data, :pagy, :search, :q

  def initialize(feed_data:, pagy:, search: nil, q: {})
    @feed_data = feed_data
    @pagy = pagy
    @search = search
    @q = q || {}
  end

  # The amount operator select always submits a value ("equal" by default),
  # even when the user never touched the filters — so on its own it must not
  # count as an active filter, only as a modifier of an amount value.
  def filtered?
    self.class.filtered?(q)
  end

  def self.filtered?(query)
    filters = query.to_h.with_indifferent_access
    filters.any? do |key, value|
      next false if key.to_s == "amount_operator" && filters["amount"].blank?

      value.present? && (value.is_a?(Array) ? value.any?(&:present?) : true)
    end
  end

  def id
    dom_id(account, :activity_feed)
  end

  def broadcast_channel
    account
  end

  def broadcast_refresh!
    Turbo::StreamsChannel.broadcast_replace_to(
      broadcast_channel,
      target: id,
      renderable: self,
      layout: false
    )
  end

  def activity_dates
    feed_data.entries_by_date
  end

  # Hidden copies of the active filters while the Filter menu is not loaded,
  # so a search typed before opening it keeps them. The loaded menu replaces
  # them with its own inputs.
  def active_filter_fields
    flatten_params({ q: q.to_h.except("search") })
  end

  private
    def account
      feed_data.account
    end
end
