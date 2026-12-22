class SessionsController < ApplicationController
  extend SslConfigurable

  before_action :set_session, only: :destroy
  skip_authentication only: %i[index new create openid_connect failure post_logout]

  layout "auth"

  # Handle GET /sessions (usually from browser back button)
  def index
    redirect_to new_session_path
  end

  def new
    begin
      demo = Rails.application.config_for(:demo)
      @prefill_demo_credentials = demo_host_match?(demo)
      if @prefill_demo_credentials
        @email = params[:email].presence || demo["email"]
        @password = params[:password].presence || demo["password"]
      else
        @email = params[:email]
        @password = params[:password]
      end
    rescue RuntimeError, Errno::ENOENT, Psych::SyntaxError
      # Demo config file missing or malformed - disable demo credential prefilling
      @prefill_demo_credentials = false
      @email = params[:email]
      @password = params[:password]
    end
  end

  def create
    user = nil

    if AuthConfig.local_login_enabled?
      user = User.authenticate_by_email(email: params[:email], password: params[:password])
    else
      # Local login is disabled. Only allow attempts when an emergency super-admin
      # override is enabled and the email belongs to a super-admin.
      if AuthConfig.local_admin_override_enabled?
        candidate = User.find_by_email_with_legacy_fallback(params[:email])
        unless candidate&.super_admin?
          redirect_to new_session_path, alert: t("sessions.create.local_login_disabled")
          return
        end

        user = User.authenticate_by_email(email: params[:email], password: params[:password])
      else
        redirect_to new_session_path, alert: t("sessions.create.local_login_disabled")
        return
      end
    end

    if user
      # Check before starting the MFA challenge, not just after — otherwise a
      # deactivated user's correct password still sets session[:mfa_user_id],
      # and completing MFA later (e.g. after being reactivated) would finish
      # a login whose first factor was accepted while inactive.
      unless user.active?
        flash.now[:alert] = t(".account_deactivated")
        render :new, status: :unprocessable_entity
        return
      end

      if user.otp_required?
        log_super_admin_override_login(user)
        begin_mfa_handoff(user, password_fingerprint: user.password_fingerprint)
        redirect_to verify_mfa_path
      else
        log_super_admin_override_login(user)
        @session = create_session_for(user, password_fingerprint: user.password_fingerprint)

        if @session
          redirect_to root_path
        else
          redirect_to new_session_path, alert: t("sessions.create.account_deactivated")
        end
      end
    else
      flash.now[:alert] = t(".invalid_credentials")
      render :new, status: :unprocessable_entity
    end
  end

  def destroy
    user = Current.user
    id_token = session[:id_token_hint]
    login_provider = session[:sso_login_provider]

    # Find the identity for the provider used during login, with fallback to first if session data lost
    oidc_identity = if login_provider.present?
      user.oidc_identities.find_by(provider: login_provider)
    else
      user.oidc_identities.first
    end

    # Destroy local session
    @session.destroy
    session.delete(:id_token_hint)
    session.delete(:sso_login_provider)

    # Check if we should redirect to IdP for federated logout
    if oidc_identity && id_token.present?
      idp_logout_url = build_idp_logout_url(oidc_identity, id_token)

      if idp_logout_url
        SsoAuditLog.log_logout_idp!(user: user, provider: oidc_identity.provider, request: request)
        redirect_to idp_logout_url, allow_other_host: true
        return
      end
    end

    # Standard local logout
    SsoAuditLog.log_logout!(user: user, request: request)
    redirect_to new_session_path, notice: t(".logout_successful")
  end

  # Handle redirect back from IdP after federated logout
  def post_logout
    redirect_to new_session_path, notice: t(".logout_successful")
  end

  # Validate live provider and issuer settings before completing login.
  def openid_connect
    auth = request.env["omniauth.auth"]

    # Nil safety: ensure auth and required fields are present
    unless auth&.provider && auth&.uid
      redirect_to new_session_path, alert: t("sessions.openid_connect.failed")
      return
    end

    if SsoIdentityBlock.blocked?(provider: auth.provider, uid: auth.uid)
      reject_sso_login(auth.provider, reason: "removed_identity")
      return
    end

    provider_config = OidcIdentity.provider_config_for(auth.provider)
    unless provider_config
      reject_sso_login(auth.provider, reason: "provider_not_configured")
      return
    end

    begin
      verified_issuer = OidcIdentity.verified_issuer_for!(auth, provider_config)
    rescue OidcIdentity::IssuerMismatch
      reject_sso_login(auth.provider, reason: "issuer_mismatch")
      return
    end

    # Security fix: Look up by provider + uid, not just email
    oidc_identity = OidcIdentity.find_by(provider: auth.provider, uid: auth.uid)

    if oidc_identity
      if OidcIdentity.oidc_provider_config?(provider_config, auth.provider) && oidc_identity.issuer.blank?
        require_legacy_oidc_relink(auth, verified_issuer)
        return
      end

      unless oidc_identity.issuer_matches_config?(provider_config)
        reject_sso_login(auth.provider, reason: "issuer_mismatch")
        return
      end

      # Existing OIDC identity found - authenticate the user
      user = oidc_identity.user

      # Check before recording authentication/audit success — a deactivated
      # user's credentials being valid shouldn't show up in the audit trail
      # as a successful login when access is actually being denied.
      unless user.active?
        Rails.logger.warn("[AUTH] Rejected OIDC login for deactivated user_id=#{user.id}")

        redirect_to new_session_path, alert: t("sessions.create.account_deactivated")
        return
      end

      oidc_identity.record_authentication!
      oidc_identity.sync_user_attributes!(auth)

      # Log successful SSO login
      SsoAuditLog.log_login!(user: user, provider: auth.provider, request: request)

      # Store id_token and provider for RP-initiated logout. The two move
      # together: a callback that returns no id_token has to clear the
      # previous one. Updating the provider while keeping a stale hint makes
      # #destroy send the token minted by an earlier provider to this
      # provider's end-session endpoint (CWE-200).
      id_token = auth.credentials&.id_token
      session[:id_token_hint] = id_token.presence
      session[:sso_login_provider] = auth.provider

      # MFA check: If user has MFA enabled, require verification
      if user.otp_required?
        begin_mfa_handoff(user, from_oidc: true)
        redirect_to verify_mfa_path
      else
        @session = create_session_for(user, preserve_oidc_handoff: true)
        unless @session
          redirect_to new_session_path, alert: t("sessions.openid_connect.failed")
          return
        end
        redirect_to root_path
      end
    else
      # No existing OIDC identity - need to link to account.
      # Preserve the verified issuer across the local-password step.
      session[:pending_oidc_auth] = pending_oidc_auth(auth, verified_issuer)
      session.delete(:pending_oidc_legacy_relink)
      redirect_to link_oidc_account_path
    end
  end

  # Normalize provider failures and return to the login page.
  def failure
    # Sanitize reason to known values only
    known_reasons = %w[sso_provider_unavailable sso_invalid_response sso_failed]
    sanitized_reason = known_reasons.include?(params[:message]) ? params[:message] : "sso_failed"

    # Log failed SSO attempt
    SsoAuditLog.log_login_failed!(
      provider: params[:strategy],
      request: request,
      reason: sanitized_reason
    )

    message = case sanitized_reason
    when "sso_provider_unavailable"
      t("sessions.failure.sso_provider_unavailable")
    when "sso_invalid_response"
      t("sessions.failure.sso_invalid_response")
    else
      t("sessions.failure.sso_failed")
    end

    redirect_to new_session_path, alert: message
  end

  private
    # Store the provider identity and trusted issuer for deferred account linking.
    def pending_oidc_auth(auth, issuer)
      {
        "provider" => auth.provider,
        "uid" => auth.uid,
        "email" => auth.info&.email,
        "name" => auth.info&.name,
        "first_name" => auth.info&.first_name,
        "last_name" => auth.info&.last_name,
        "issuer" => issuer
      }
    end

    # Require explicit relinking when a legacy identity has no trusted issuer.
    def require_legacy_oidc_relink(auth, issuer)
      SsoAuditLog.log_login_failed!(
        provider: auth.provider,
        request: request,
        reason: "issuer_unverified"
      )

      session[:pending_oidc_auth] = pending_oidc_auth(auth, issuer)
      session[:pending_oidc_legacy_relink] = true
      redirect_to link_oidc_account_path, alert: t("sessions.openid_connect.legacy_issuer_relink_required")
    end

    # Reject the login and record its provider-specific diagnostic reason.
    def reject_sso_login(provider, reason:)
      SsoAuditLog.log_login_failed!(
        provider: provider,
        request: request,
        reason: reason
      )

      redirect_to new_session_path, alert: t("sessions.openid_connect.failed")
    end

    # Scope session management to the currently authenticated user.
    def set_session
      @session = Current.user.sessions.find(params[:id])
    end

    # Record use of the emergency local-login override for a super administrator.
    def log_super_admin_override_login(user)
      # Only log when local login is globally disabled but an emergency
      # super-admin override is enabled.
      return if AuthConfig.local_login_enabled?
      return unless AuthConfig.local_admin_override_enabled?
      return unless user&.super_admin?

      Rails.logger.info("[AUTH] Super admin override login: user_id=#{user.id} email=#{user.email}")
    end

    def demo_host_match?(demo)
      return false unless demo.present? && demo["hosts"].present?

      demo["hosts"].include?(request.host)
    end

    # Resolve the linked provider logout endpoint and build its logout redirect.
    def build_idp_logout_url(oidc_identity, id_token)
      # Find the provider configuration using unified loader (supports both YAML and DB providers)
      provider_config = ProviderLoader.load_providers.find do |p|
        p[:name] == oidc_identity.provider
      end

      return nil unless provider_config

      # For OIDC providers, fetch end_session_endpoint from discovery
      if provider_config[:strategy] == "openid_connect" && provider_config[:issuer].present?
        begin
          discovery_url = discovery_url_for(provider_config[:issuer])
          response = Faraday.new(ssl: self.class.faraday_ssl_options).get(discovery_url) do |req|
            req.options.timeout = 5
            req.options.open_timeout = 3
          end

          return nil unless response.success?

          discovery = JSON.parse(response.body)
          end_session_endpoint = discovery["end_session_endpoint"]

          return nil unless end_session_endpoint.present?

          # The endpoint comes out of the provider's discovery document, so the
          # app does not choose it. Forwarding the ID token to a cleartext
          # endpoint would put the user's claims in a plain URL (CWE-319), so
          # fall back to a local logout instead.
          endpoint_uri = begin
            URI.parse(end_session_endpoint)
          rescue URI::InvalidURIError
            nil
          end

          unless endpoint_uri&.scheme == "https" && endpoint_uri.host.present?
            Rails.logger.warn("[SSO] Ignoring non-HTTPS end_session_endpoint for #{oidc_identity.provider}")
            return nil
          end

          # Build the logout URL with post_logout_redirect_uri
          post_logout_redirect = "#{request.base_url}/auth/logout/callback"
          params = {
            id_token_hint: id_token,
            post_logout_redirect_uri: post_logout_redirect
          }

          "#{end_session_endpoint}?#{params.to_query}"
        rescue Faraday::Error, JSON::ParserError, StandardError => e
          Rails.logger.warn("[SSO] Failed to fetch OIDC discovery for logout: #{e.message}")
          nil
        end
      else
        nil
      end
    end

    # Build the standard discovery URL while preserving an issuer trailing slash.
    def discovery_url_for(issuer)
      if issuer.end_with?("/")
        "#{issuer}.well-known/openid-configuration"
      else
        "#{issuer}/.well-known/openid-configuration"
      end
    end
end
