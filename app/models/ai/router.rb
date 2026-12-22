# The resolution path: for this feature, family and user, what may run, and if
# nothing may, why. Every feature asks it, through Ai.available? and Ai.availability, instead of
# looking for a provider itself.
#
# It reads only Ai::Config, Ai::Routes and Ai::Consent, and never looks at liveness: down
# endpoints are the caller's concern at run time, so availability doesn't flicker.
class Ai::Router
  def initialize(family:, user: nil, config: Ai::Config.current)
    @family, @user, @config = family, user, config
  end

  # @return [Ai::Plan, Ai::Availability] a plan, or an unavailable availability with its reason
  def resolve(feature)
    feature = feature.to_sym
    spec = Ai::Routes.fetch(feature)
    listed = @config.routes_for(feature)
    return Ai::Availability.unavailable(feature, :not_configured) if listed.empty?   # first: nothing to consent to

    if (reason = Ai::Consent.denial(feature, family: @family, user: @user))
      return Ai::Availability.unavailable(feature, reason)
    end

    capable = listed.select { |route| route.model_capable?(Ai::Routes.needs_for(feature)) }
    return Ai::Availability.unavailable(feature, :capability_missing) if capable.empty?

    Ai::Plan.new(feature:, lane: spec[:lane], routes: capable)
  end
end
