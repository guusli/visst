# frozen_string_literal: true

class Rack::Attack
  # Enable Rack::Attack only in production and staging (disable in test/development to avoid rate-limit flakiness)
  enabled = Rails.env.production? || Rails.env.staging?
  self.enabled = enabled

  # Throttle unauthenticated WebAuthn ceremonies similarly to sign-in
  # endpoints; registration remains behind normal application authentication.
  throttle("passkey/ip", limit: 10, period: 1.minute) do |request|
    request.ip if request.post? && request.path == "/sessions/passkey"
  end

  # The passwordless challenge endpoint gets its own, looser budget: browsers
  # that support conditional mediation call it automatically on every login
  # page load, so sharing the limit above would let ordinary page views lock a
  # shared NAT out of passkey sign-in. Minting a challenge touches no credential and
  # reveals nothing, and the assertion it produces is still verified under the
  # stricter limit.
  throttle("passkey/options", limit: 30, period: 1.minute) do |request|
    request.ip if request.post? && request.path == "/sessions/passkey_options"
  end

  # --- Credential-guessing surfaces (security audit #1087, finding H4) ---
  # Every endpoint that checks a password against a stored value is throttled
  # by BOTH ip and email (or user), so an attacker can't bypass by rotating IPs
  # against one target, nor by spraying many emails from one IP — either
  # throttle firing blocks the request.
  credential_guess_email = ->(request) {
    request.params["email"].to_s.downcase.strip.presence
  }

  # None of the routes below are declared `format: false`, so Rails' default
  # `(.:format)` segment means e.g. "/sessions.json" still reaches
  # SessionsController#create even though request.path for that request is
  # "/sessions.json". Exact string equality would silently skip every
  # throttle in this section for a scripted attacker who appends any
  # extension, while User.authenticate_by (etc.) still runs unthrottled.
  # Match the optional format suffix explicitly instead.
  credential_guess_path = ->(request, path) { request.path.match?(/\A#{Regexp.escape(path)}(?:\.[^.\/?]+)?\z/) }

  throttle("logins/ip", limit: 10, period: 1.minute) do |request|
    request.ip if request.post? && credential_guess_path.call(request, "/sessions")
  end

  throttle("logins/email", limit: 10, period: 1.minute) do |request|
    credential_guess_email.call(request) if request.post? && credential_guess_path.call(request, "/sessions")
  end

  throttle("password_resets/ip", limit: 10, period: 1.minute) do |request|
    request.ip if request.post? && credential_guess_path.call(request, "/password_reset")
  end

  throttle("password_resets/email", limit: 10, period: 1.minute) do |request|
    credential_guess_email.call(request) if request.post? && credential_guess_path.call(request, "/password_reset")
  end

  # Self-service password change checks the current password
  # (password_challenge) for a signed-in user, so there's no email param. The
  # signed session cookie leads to the user whose password is being checked so neither rotating IPs nor holding several sessions buys
  # more guesses. Only PATCH/PUT /password pays for the lookup, and it is
  # memoized on the request so both throttles share it.
  password_change_user = ->(request) do
    request.env.fetch("sure.password_change_user") do
      request.env["sure.password_change_user"] = begin
        session_id = ActionDispatch::Request.new(request.env).cookie_jar.signed[:session_token]
        # Same check as Authentication#find_session_by_cookie: a session whose
        # owner was deactivated is rejected there, so it isn't counted here.
        if session_id.present?
          user_id = Session.joins(:user).where(id: session_id, users: { active: true })
            .pick(:user_id)
        end
        "user:#{user_id}" if user_id
      end
    end
  end

  # Rack::MethodOverride runs earlier in the stack, so the form's
  # `_method=patch` already shows up as PATCH here.
  password_change_request = ->(request) do
    (request.patch? || request.put?) && credential_guess_path.call(request, "/password")
  end

  # Requests without a valid session never reach the password check (they're
  # redirected to sign in), so they don't spend the shared per-IP budget.
  throttle("password_change/ip", limit: 10, period: 1.minute) do |request|
    request.ip if password_change_request.call(request) && password_change_user.call(request)
  end

  throttle("password_change/user", limit: 10, period: 1.minute) do |request|
    password_change_user.call(request) if password_change_request.call(request)
  end

  # Block requests that appear to be malicious
  blocklist("block malicious requests") do |request|
    # Block requests with suspicious user agents
    suspicious_user_agents = [
      /sqlmap/i,
      /nmap/i,
      /nikto/i,
      /masscan/i
    ]

    user_agent = request.user_agent
    suspicious_user_agents.any? { |pattern| user_agent =~ pattern } if user_agent
  end

  # Configure response for throttled requests
  self.throttled_responder = lambda do |request|
    [
      429, # status
      {
        "Content-Type" => "application/json",
        "Retry-After" => "60"
      },
      [ { error: "Rate limit exceeded. Try again later." }.to_json ]
    ]
  end

  # Configure response for blocked requests
  self.blocklisted_responder = lambda do |request|
    [
      403, # status
      { "Content-Type" => "application/json" },
      [ { error: "Request blocked." }.to_json ]
    ]
  end
end
