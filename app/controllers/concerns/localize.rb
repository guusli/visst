module Localize
  extend ActiveSupport::Concern

  included do
    around_action :switch_timezone
  end

  private
    def switch_timezone(&action)
      Time.use_zone(resolved_timezone, &action)
    end

    # `Time.use_zone` raises ArgumentError on anything it doesn't recognize,
    # which would otherwise take down every request/render for the affected
    # family -- including the login page, since this runs on every request.
    # Family#resolved_time_zone validates and falls back to the app default
    # instead of crashing; it's also what Sync#perform uses in the background,
    # so a scheduled entry's arrival date agrees with the family's clock in
    # both places.
    def resolved_timezone
      Current.family&.resolved_time_zone || Time.zone
    end
end
