class Settings::WebauthnCredentialsController < ApplicationController
  include WebauthnRelyingParty

  layout "settings"

  # Adding a passkey is confirmed with the password; keep a stolen session from
  # guessing it. Both steps check it, so each gets its own counter: guessing
  # through either one alone stays at 10 a minute.
  rate_limit to: 10, within: 1.minute, by: -> { Current.user.id }, only: :options, name: "password-check",
    with: -> { render json: { error: t("webauthn_credentials.rate_limited") }, status: :too_many_requests }
  rate_limit to: 10, within: 1.minute, by: -> { Current.user.id }, only: :create, name: "password-confirm",
    with: -> { render json: { error: t("webauthn_credentials.rate_limited") }, status: :too_many_requests }

  def options
    # Refuse a bad password before the browser runs its ceremony; otherwise the
    # authenticator keeps a discoverable passkey the server never saves.
    return render_invalid_password unless password_confirmed?

    Current.user.ensure_webauthn_id!

    registration_options = webauthn_relying_party.options_for_registration(
      user: {
        id: Current.user.webauthn_id,
        name: Current.user.email,
        display_name: Current.user.display_name
      },
      exclude: Current.user.webauthn_credentials.pluck(:credential_id),
      # A key is only useful here as a passwordless sign-in, so it must be
      # discoverable and able to verify the user, as PasskeySessionsController
      # requires at sign-in.
      authenticator_selection: { resident_key: "required", user_verification: "required" },
      attestation: "none"
    )

    session[:webauthn_registration_challenge] = registration_options.challenge

    render json: registration_options
  end

  def create
    return render_invalid_password unless password_confirmed?

    challenge = session.delete(:webauthn_registration_challenge)

    unless challenge.present?
      return render json: { error: t("webauthn_credentials.failure") }, status: :unprocessable_entity
    end

    credential = webauthn_relying_party.verify_registration(
      webauthn_credential_payload,
      challenge,
      user_presence: true,
      user_verification: true
    )

    Current.user.transaction do
      stored_credential = Current.user.webauthn_credentials.create!(
        nickname: webauthn_credential_name,
        credential_id: credential.id,
        public_key: credential.public_key,
        sign_count: credential.sign_count,
        transports: webauthn_credential_transports
      )

      SecurityAuditLog.log_webauthn_credential_added!(user: Current.user, credential: stored_credential, request: request, actor: Current.user)
    end

    render json: { redirect_url: settings_security_path }
  rescue WebAuthn::Error, ActiveRecord::RecordInvalid, ActiveRecord::RecordNotUnique, ActiveRecord::ActiveRecordError, ActionController::BadRequest, ActionController::ParameterMissing
    render json: { error: t("webauthn_credentials.failure") }, status: :unprocessable_entity
  end

  def destroy
    credential = Current.user.webauthn_credentials.find(params[:id])
    credential.destroy!

    # Log-and-continue, not transactional: a failed audit write shouldn't
    # block removing a security key the user believes is compromised.
    begin
      SecurityAuditLog.log_webauthn_credential_removed!(user: Current.user, credential: credential, request: request, actor: Current.user)
    rescue ActiveRecord::ActiveRecordError => e
      Rails.logger.error("[Settings::WebauthnCredentials] Failed to write audit log for removed credential #{credential.id}: #{e.message}")
    end

    redirect_to settings_security_path, notice: t("webauthn_credentials.success")
  rescue ActiveRecord::RecordInvalid, ActiveRecord::RecordNotDestroyed
    redirect_to settings_security_path, alert: t("webauthn_credentials.failure")
  end

  private
    # A passkey is a lasting way to sign in, so adding one must prove more than
    # the session cookie.
    def password_confirmed?
      Current.user.authenticate(webauthn_credential_params[:password].to_s).present?
    end

    def webauthn_credential_name
      webauthn_credential_params[:nickname]
    end

    def webauthn_credential_transports
      Array(credential_response_params.dig(:response, :transports)).compact_blank
    end

    def render_invalid_password
      render json: { error: t("webauthn_credentials.invalid_password") }, status: :unprocessable_entity
    end

    def webauthn_credential_params
      params.fetch(:webauthn_credential, ActionController::Parameters.new).permit(:nickname, :password)
    end

    def credential_response_params
      params.fetch(:credential, ActionController::Parameters.new).permit(response: [ transports: [] ])
    end
end
