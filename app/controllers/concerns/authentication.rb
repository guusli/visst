module Authentication
  extend ActiveSupport::Concern

  included do
    before_action :set_request_details
    before_action :authenticate_user!
    before_action :set_sentry_user
  end

  class_methods do
    def skip_authentication(**options)
      skip_before_action :authenticate_user!, **options
      skip_before_action :set_sentry_user, **options
    end
  end

  private
    def authenticate_user!
      if session_record = find_session_by_cookie
        Current.session = session_record
      else
        if self_hosted_first_login?
          redirect_to new_registration_url
        else
          redirect_to new_session_url
        end
      end
    end

    def find_session_by_cookie
      session_record = Session.find_active_by_cookie(cookies.signed[:session_token])
      return session_record if session_record

      cookies.delete(:session_token)
      nil
    end

    # Every sign-in path (password, passkey) mints its session here, so this is
    # where the pre-auth Rails session is rotated to prevent fixation
    # (CWE-384). A path that checked the password passes the
    # #password_fingerprint it saw, so a password change since that check ends
    # the sign-in.
    def create_session_for(user, password_fingerprint: nil)
      return false unless user&.persisted?

      # with_active_lock! has already refused an inactive user by the time the
      # block runs, so a rejected sign-in never rotates the session.
      user.with_active_lock!(password_fingerprint: password_fingerprint) do
        reset_session
        session = user.sessions.create!
        cookies.signed.permanent[:session_token] = { value: session.id, httponly: true }
        session
      end
    rescue User::InactiveError, User::StaleCredentialsError
      false
    end

    def self_hosted_first_login?
      Rails.application.config.app_mode.self_hosted? && User.count.zero?
    end

    def set_request_details
      Current.user_agent = request.user_agent
      Current.ip_address = request.ip
    end

    def set_sentry_user
      return unless defined?(Sentry) && ENV["SENTRY_DSN"].present?

      if Current.user
        Sentry.set_user(
          id: Current.user.id,
          email: Current.user.email,
          username: Current.user.display_name,
          ip_address: Current.ip_address
        )
      end
    end
end
