class Settings::ProvidersController < ApplicationController
  layout "settings"

  # Panels ApplicationController#render_provider_panel can re-render in place.
  FAMILY_PANELS_BY_KEY = Provider::Factory.panel_declarations.index_by { |panel| panel[:key] }.freeze

  before_action :ensure_admin
  before_action :set_encryption_warning_context

  def show
    @breadcrumbs = [
      [ t("breadcrumbs.home"), root_path ],
      [ t("breadcrumbs.bank_sync"), nil ]
    ]
    @enable_banking_items = Current.family.enable_banking_items.where.not(client_certificate: nil).ordered.to_a
  rescue ActiveRecord::Encryption::Errors::Configuration => e
    Rails.logger.error("Active Record Encryption not configured: #{e.message}")
    @encryption_error = true
  end

  private
    def ensure_admin
      return if Current.user.admin?

      redirect_to root_path, alert: t("settings.providers.not_authorized")
    end

    def set_encryption_warning_context
      self_hosted = Rails.configuration.app_mode.self_hosted?
      @provider_setup_encryption_warning = self_hosted && !ActiveRecordEncryptionConfig.ready?
      @provider_setup_compromised_secret_warning = self_hosted && !@provider_setup_encryption_warning &&
        !ActiveRecordEncryptionConfig.explicitly_configured? &&
        ActiveRecordEncryptionConfig.using_known_compromised_secret_key_base?
    end
end
