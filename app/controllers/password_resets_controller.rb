class PasswordResetsController < ApplicationController
  skip_authentication

  layout "auth"

  before_action :set_user_by_token, only: %i[edit update]

  def new
  end

  def create
    if (user = User.find_by_email_with_legacy_fallback(params[:email]))
      PasswordMailer.with(
        user: user,
        token: user.generate_token_for(:password_reset)
      ).password_reset.deliver_later
    end

    # Always redirect to pending step to prevent email enumeration
    redirect_to new_password_reset_path(step: "pending")
  end

  def edit
    @user = User.new
  end

  def update
    if update_password_and_log_change
      redirect_to new_session_path, notice: t(".success")
    else
      render :edit, status: :unprocessable_entity
    end
  rescue ActiveRecord::ActiveRecordError
    render :edit, status: :unprocessable_entity
  end

  private

    def update_password_and_log_change
      # has_secure_password ignores a blank password, so update would succeed without a change.
      if password_params[:password].blank?
        @user.errors.add(:password, :blank)
        return false
      end

      ActiveRecord::Base.transaction do
        next false unless @user.update(password_params)

        SecurityAuditLog.log_password_changed!(user: @user, request: request)
        # The user is signed out on this path, so every session goes (CWE-613).
        @user.sessions.destroy_all

        true
      end
    end

    def set_user_by_token
      @user = User.find_by_token_for(:password_reset, params[:token])
      redirect_to new_password_reset_path, alert: t("password_resets.update.invalid_token") unless @user.present?
    end

    def password_params
      params.require(:user).permit(:password, :password_confirmation)
    end
end
