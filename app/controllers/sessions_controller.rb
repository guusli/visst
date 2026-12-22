class SessionsController < ApplicationController
  before_action :set_session, only: :destroy
  skip_authentication only: %i[index new create]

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
    user = User.authenticate_by_email(email: params[:email], password: params[:password])

    unless user
      flash.now[:alert] = t(".invalid_credentials")
      return render :new, status: :unprocessable_entity
    end

    unless user.active?
      flash.now[:alert] = t(".account_deactivated")
      return render :new, status: :unprocessable_entity
    end

    @session = create_session_for(user, password_fingerprint: user.password_fingerprint)

    if @session
      redirect_to root_path
    else
      redirect_to new_session_path, alert: t(".account_deactivated")
    end
  end

  def destroy
    @session.destroy
    redirect_to new_session_path, notice: t(".logout_successful")
  end

  private
    # Scope session management to the currently authenticated user.
    def set_session
      @session = Current.user.sessions.find(params[:id])
    end

    def demo_host_match?(demo)
      return false unless demo.present? && demo["hosts"].present?

      demo["hosts"].include?(request.host)
    end
end
