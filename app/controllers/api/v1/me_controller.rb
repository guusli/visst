class Api::V1::MeController < Api::V1::BaseController
  rate_limit to: 10, within: 1.minute, by: -> { Current.user.id }, only: :update_password,
    with: -> { render_error :too_many_requests, t("webauthn_credentials.rate_limited") }

  def show
    render json: me_json
  end

  def update
    changes = requested_changes
    email = email_param if params.key?(:email)

    Current.user.update!(changes)
    if email && email != Current.user.email && !Current.user.initiate_email_change(email)
      raise ActiveRecord::RecordInvalid, Current.user
    end
    render json: me_json
  end

  def destroy
    return render_error(:unprocessable_entity, Current.user.errors.full_messages.to_sentence) unless Current.user.deactivate

    sign_out
  end

  def update_password
    password, current_password = text_param(:password), text_param(:current_password)
    # has_secure_password ignores a blank one, which would look like a change.
    raise InvalidParam, :password if password.blank?

    ActiveRecord::Base.transaction do
      Current.user.update!(password: password, password_challenge: current_password)
      SecurityAuditLog.log_password_changed!(user: Current.user, request: request, actor: Current.user)
      # A stolen cookie must not outlive a password change.
      Current.user.sessions.where.not(id: Current.session.id).destroy_all
    end
    head :no_content
  end

  def update_picture
    raise InvalidParam, :picture unless params[:picture].is_a?(ActionDispatch::Http::UploadedFile)

    Current.user.update!(profile_image: params[:picture])
    render json: me_json
  end

  def destroy_picture
    Current.user.profile_image.purge
    render json: me_json
  end

  def destroy_session
    sign_out
  end

  private
    def sign_out
      Current.session.destroy
      cookies.delete(:session_token)
      head :no_content
    end

    def requested_changes
      changes = {}
      %i[first_name last_name default_period].each { |field| changes[field] = text_param(field) if params.key?(field) }
      changes[:ai_enabled] = boolean_param(:ai_enabled) if params.key?(:ai_enabled)
      changes[:theme] = theme_param if params.key?(:theme)
      changes
    end

    def theme_param
      raise InvalidParam, :theme unless params[:theme].in?(%w[light dark system])
      params[:theme]
    end

    def email_param
      email = text_param(:email).strip.downcase
      raise InvalidParam, :email unless email.match?(URI::MailTo::EMAIL_REGEXP)
      email
    end

    def me_json
      user = Current.user
      {
        id: user.id,
        name: user.display_name,
        first_name: user.first_name,
        last_name: user.last_name,
        email: user.email,
        unconfirmed_email: user.unconfirmed_email.presence,
        picture_url: picture_url(user),
        role: user.role,
        default_period: user.default_period,
        theme: user.theme || "system",
        ai_enabled: user.ai_enabled,
        manages_server: self_hosted? && user.manages_instance_settings?,
        family: Current.family.slice(:id, :name, :currency),
        csrf_token: form_authenticity_token
      }
    end
end
