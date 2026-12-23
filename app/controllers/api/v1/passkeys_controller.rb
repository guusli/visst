class Api::V1::PasskeysController < Api::V1::BaseController
  include WebauthnRelyingParty

  # Adding a passkey takes the password; keep a stolen session from guessing it.
  # Both steps check it, so each has its own counter.
  { options: "password-check", create: "password-confirm" }.each do |action, name|
    rate_limit to: 10, within: 1.minute, by: -> { Current.user.id }, only: action, name: name,
      with: -> { render_error :too_many_requests, t("webauthn_credentials.rate_limited") }
  end

  before_action :confirm_password, only: %i[options create]

  def index
    render json: { passkeys: passkeys_json }
  end

  # What the browser needs to make a passkey. Only one that is discoverable and
  # verifies the user can be used to sign in.
  def options
    Current.user.ensure_webauthn_id!
    options = webauthn_relying_party.options_for_registration(
      user: { id: Current.user.webauthn_id, name: Current.user.email, display_name: Current.user.display_name },
      exclude: Current.user.webauthn_credentials.pluck(:credential_id),
      authenticator_selection: { resident_key: "required", user_verification: "required" },
      attestation: "none"
    )
    session[:webauthn_registration_challenge] = options.challenge

    render json: { options: options }
  end

  def create
    challenge = session.delete(:webauthn_registration_challenge)
    return render_failure if challenge.blank?

    credential = webauthn_relying_party.verify_registration(webauthn_credential_payload, challenge, user_presence: true, user_verification: true)
    Current.user.transaction do
      passkey = Current.user.webauthn_credentials.create!(
        nickname: params[:name].to_s,
        credential_id: credential.id,
        public_key: credential.public_key,
        sign_count: credential.sign_count,
        transports: Array(params.dig(:credential, :response, :transports)).grep(String).compact_blank
      )
      SecurityAuditLog.log_webauthn_credential_added!(user: Current.user, credential: passkey, request: request, actor: Current.user)
    end

    render json: { passkeys: passkeys_json }, status: :created
  rescue WebAuthn::Error, ActiveRecord::ActiveRecordError, ActionController::BadRequest, NoMethodError, TypeError => error
    Rails.logger.warn("[Passkeys] Registration failed: #{error.class}")
    render_failure
  end

  def destroy
    passkey = Current.user.webauthn_credentials.find(params[:id])
    passkey.destroy!
    log_removal(passkey)

    head :no_content
  end

  private
    def confirm_password
      return if Current.user.authenticate(params[:password].to_s)

      render_error :unprocessable_entity, t("webauthn_credentials.invalid_password")
    end

    def render_failure
      render_error :unprocessable_entity, t("webauthn_credentials.failure")
    end

    # A failed log entry must not keep a stolen passkey in place.
    def log_removal(passkey)
      SecurityAuditLog.log_webauthn_credential_removed!(user: Current.user, credential: passkey, request: request, actor: Current.user)
    rescue ActiveRecord::ActiveRecordError => error
      Rails.logger.error("[Passkeys] Failed to write audit log for removed passkey #{passkey.id}: #{error.message}")
    end

    def passkeys_json
      Current.user.webauthn_credentials.order(:created_at).map do |passkey|
        { id: passkey.id, name: passkey.nickname, created_at: passkey.created_at, last_used_at: passkey.last_used_at }
      end
    end
end
