class Settings::HostingsController < ApplicationController
  layout "settings"

  # Minimum accepted value for each configurable numeric LLM field. Mirrors the
  # `min:` attribute on the form inputs in `_openai_settings.html.erb` and
  # `_llm_provider_selector.html.erb`, so the controller rejects what the
  # browser-side validator would reject.
  LLM_NUMERIC_MINIMUMS = {
    llm_context_window: 256,
    llm_max_response_tokens: 64,
    llm_max_items_per_call: 1,
    openai_request_timeout: Provider::Openai::MIN_REQUEST_TIMEOUT
  }.freeze

  before_action :require_self_hosted
  before_action :ensure_admin, only: [ :update, :clear_cache ]
  before_action :ensure_instance_settings_manager, only: :update
  before_action :ensure_super_admin_for_onboarding, only: :update

  def show
    @breadcrumbs = [
      [ t("breadcrumbs.home"), root_path ],
      [ t("breadcrumbs.self_hosting"), nil ]
    ]

    exchange_rate_provider = ExchangeRate.configured_provider_name
    @show_twelve_data_settings = exchange_rate_provider == "twelve_data"
    @show_yahoo_finance_settings = exchange_rate_provider == "yahoo_finance"

    # Only fetch provider data if we're showing the section
    if @show_twelve_data_settings
      twelve_data_provider = Provider::Registry.get_provider(:twelve_data)
      @twelve_data_usage = twelve_data_provider&.usage
    end

    if @show_yahoo_finance_settings
      @yahoo_finance_provider = Provider::Registry.get_provider(:yahoo_finance)
      @yahoo_finance_health_status = @yahoo_finance_provider&.health_status || :unknown
    end

    @market_data_refreshable = market_data_provider_configured?
  end

  def update
    if hosting_params.key?(:onboarding_state)
      onboarding_state = hosting_params[:onboarding_state].to_s
      Setting.onboarding_state = onboarding_state
    end

    if hosting_params.key?(:require_email_confirmation)
      Setting.require_email_confirmation = hosting_params[:require_email_confirmation]
    end

    if hosting_params.key?(:invite_only_default_family_id)
      value = hosting_params[:invite_only_default_family_id].presence
      Setting.invite_only_default_family_id = value
    end

    if hosting_params.key?(:brand_fetch_client_id)
      Setting.brand_fetch_client_id = hosting_params[:brand_fetch_client_id]
    end

    if hosting_params.key?(:brand_fetch_high_res_logos)
      Setting.brand_fetch_high_res_logos = hosting_params[:brand_fetch_high_res_logos] == "1"
    end

    update_encrypted_setting(:twelve_data_api_key)

    if hosting_params.key?(:exchange_rate_provider)
      Setting.exchange_rate_provider = hosting_params[:exchange_rate_provider]
    end

    if hosting_params.key?(:syncs_include_pending)
      Setting.syncs_include_pending = hosting_params[:syncs_include_pending] == "1"
    end

    sync_settings_changed = false

    if hosting_params.key?(:auto_sync_enabled)
      Setting.auto_sync_enabled = hosting_params[:auto_sync_enabled] == "1"
      sync_settings_changed = true
    end

    if hosting_params.key?(:auto_sync_time)
      time_value = hosting_params[:auto_sync_time]
      unless Setting.valid_auto_sync_time?(time_value)
        flash[:alert] = t(".invalid_sync_time")
        return redirect_to settings_hosting_path
      end

      Setting.auto_sync_time = time_value
      Setting.auto_sync_timezone = current_user_timezone
      sync_settings_changed = true
    end

    if sync_settings_changed
      sync_auto_sync_scheduler!
    end

    market_data_sync_settings_changed = false

    if hosting_params.key?(:market_data_sync_enabled)
      Setting.market_data_sync_enabled = hosting_params[:market_data_sync_enabled] == "1"
      market_data_sync_settings_changed = true
    end

    if hosting_params.key?(:market_data_sync_time)
      time_value = hosting_params[:market_data_sync_time]
      unless Setting.valid_auto_sync_time?(time_value)
        flash[:alert] = t(".invalid_sync_time")
        return redirect_to settings_hosting_path
      end

      Setting.market_data_sync_time = time_value
      Setting.market_data_sync_timezone = current_user_timezone
      market_data_sync_settings_changed = true
    end

    if market_data_sync_settings_changed
      sync_market_data_scheduler!
    end

    update_encrypted_setting(:openai_access_token)

    # Validate OpenAI configuration before updating
    if hosting_params.key?(:openai_uri_base) || hosting_params.key?(:openai_model)
      Setting.validate_openai_config!(
        uri_base: hosting_params[:openai_uri_base],
        model: hosting_params[:openai_model]
      )
    end

    if hosting_params.key?(:openai_uri_base)
      Setting.openai_uri_base = hosting_params[:openai_uri_base]
    end

    if hosting_params.key?(:openai_model)
      Setting.openai_model = hosting_params[:openai_model]
    end

    if hosting_params.key?(:openai_json_mode)
      Setting.openai_json_mode = hosting_params[:openai_json_mode].presence
    end

    update_encrypted_setting(:anthropic_access_token)

    if hosting_params.key?(:anthropic_base_url)
      raw_base_url = hosting_params[:anthropic_base_url].to_s.strip
      if raw_base_url.blank?
        Setting.anthropic_base_url = nil
      else
        parsed = URI.parse(raw_base_url) rescue nil
        unless parsed.is_a?(URI::HTTP)
          raise Setting::ValidationError, t(".invalid_anthropic_base_url")
        end
        # A custom Anthropic-compatible endpoint requires a model — Provider::Anthropic
        # raises without one. Validate the pair together (mirrors the OpenAI branch), using
        # the submitted model when present so a blanked model field is caught too.
        effective_model =
          if hosting_params.key?(:anthropic_model)
            hosting_params[:anthropic_model].to_s.strip
          else
            Setting.anthropic_model.to_s.strip
          end
        if effective_model.blank?
          raise Setting::ValidationError, t(".anthropic_model_required_for_base_url")
        end
        Setting.anthropic_base_url = raw_base_url
      end
    end

    if hosting_params.key?(:anthropic_model)
      Setting.anthropic_model = hosting_params[:anthropic_model].presence
    end

    if hosting_params.key?(:llm_provider)
      provider = hosting_params[:llm_provider].to_s
      if %w[openai anthropic].include?(provider)
        Setting.llm_provider = provider
      end
    end

    update_encrypted_setting(:jev_api_key)

    if hosting_params.key?(:jev_endpoint)
      raw_endpoint = hosting_params[:jev_endpoint].to_s.strip
      stored_endpoint = Setting.jev_endpoint
      if stored_endpoint.present? && raw_endpoint == Ai::Instrumentation::Redactor.url(stored_endpoint)
        # The field shows the stored endpoint redacted, and auto-submits on
        # blur, so this is the page echoing it back, not a change. Saving it
        # would strip the credentials the operator put in the URL.
      elsif raw_endpoint.blank?
        Setting.jev_endpoint = nil
      else
        # Ai::LegacyEnvConfig::Jev owns the rules, so the form, JEV_ENDPOINT and the
        # config can't drift apart; the controller only turns a rejection into a
        # message instead of a 500.
        unless Ai::LegacyEnvConfig::Jev.endpoint_allowed?(raw_endpoint)
          raise Setting::ValidationError, t(".invalid_jev_endpoint")
        end
        if Ai::LegacyEnvConfig::Jev.unsupported_reason(raw_endpoint)
          raise Setting::ValidationError, t(".unsupported_jev_endpoint")
        end
        Setting.jev_endpoint = raw_endpoint
      end
    end

    if hosting_params.key?(:jev_model)
      Setting.jev_model = hosting_params[:jev_model].presence
    end

    Setting::PAGE_CACHE_SETTINGS.each do |key, (range, _default)|
      next unless hosting_params.key?(key) && Setting.page_cache_env_value(key).nil?

      raw = hosting_params[key].to_s.strip
      value = raw.presence && (Integer(raw, 10) rescue nil)
      if raw.present? && !range.cover?(value)
        raise Setting::ValidationError, t(".invalid_#{key}", minimum: range.min, maximum: range.max)
      end
      Setting.public_send("#{key}=", value)
    end

    LLM_NUMERIC_MINIMUMS.each do |key, minimum|
      next unless hosting_params.key?(key)
      raw = hosting_params[key].to_s.strip
      if raw.blank?
        Setting.public_send("#{key}=", nil)
        next
      end
      parsed = Integer(raw, 10) rescue nil
      if parsed.nil? || parsed < minimum
        scope = key == :llm_max_items_per_call ? "llm_provider_selector" : "openai_settings"
        label = t("settings.hostings.#{scope}.#{key.to_s.delete_prefix("llm_")}_label")
        raise Setting::ValidationError, t(".invalid_llm_budget", field: label, minimum: minimum)
      end
      Setting.public_send("#{key}=", parsed)
    end

    update_categorization_provider
    update_categorization_tuning

    redirect_to settings_hosting_path, notice: t(".success")
  rescue Setting::ValidationError => error
    # Preserve user-submitted OpenAI config so the form re-renders with their
    # input intact (issue #1824). The form auto-submits on blur, so a partial
    # entry (e.g. URI base before model) hits validation and would otherwise
    # be wiped because the view reads from the unchanged Setting.* values.
    @openai_uri_base_input = hosting_params[:openai_uri_base] if hosting_params.key?(:openai_uri_base)
    @openai_model_input = hosting_params[:openai_model] if hosting_params.key?(:openai_model)
    @anthropic_base_url_input = hosting_params[:anthropic_base_url] if hosting_params.key?(:anthropic_base_url)
    @anthropic_model_input = hosting_params[:anthropic_model] if hosting_params.key?(:anthropic_model)
    @jev_endpoint_input = hosting_params[:jev_endpoint] if hosting_params.key?(:jev_endpoint)
    @jev_model_input = hosting_params[:jev_model] if hosting_params.key?(:jev_model)
    flash.now[:alert] = error.message
    render :show, status: :unprocessable_entity
  end

  def clear_cache
    DataCacheClearJob.perform_later(Current.family)
    redirect_to settings_hosting_path, notice: t(".cache_cleared")
  end

  private
    def require_self_hosted
      head :forbidden unless self_hosted?
    end

    # Strong parameters for the self-hosting settings form.
    def hosting_params
      return ActionController::Parameters.new unless params.key?(:setting)
      params.require(:setting).permit(:onboarding_state, :require_email_confirmation, :invite_only_default_family_id, :brand_fetch_client_id, :brand_fetch_high_res_logos, :twelve_data_api_key, :openai_access_token, :openai_uri_base, :openai_model, :openai_json_mode, :anthropic_access_token, :anthropic_base_url, :anthropic_model, :jev_api_key, :jev_endpoint, :jev_model, :categorization_provider, :llm_provider, :llm_context_window, :llm_max_response_tokens, :llm_max_items_per_call, :openai_request_timeout, :exchange_rate_provider, :syncs_include_pending, :auto_sync_enabled, :auto_sync_time, :market_data_sync_enabled, :market_data_sync_time, :page_cache_days, :page_cache_max_mb, :page_cache_cooldown_minutes)
    end

    # The instance's choice, for every family: `update` already requires whoever
    # manages instance settings. Guarded by the preview gate because the selector
    # that submits it is only rendered for opted-in users.
    def update_categorization_provider
      return unless hosting_params.key?(:categorization_provider)
      return if ENV["CATEGORIZATION_PROVIDER"].present?
      return unless preview_features_enabled?

      provider = hosting_params[:categorization_provider].to_s
      return unless Ai::LegacyEnvConfig::CATEGORIZATION_PROVIDERS.include?(provider)

      Setting.categorization_provider = provider
    end

    # Family-scoped: how much this family trusts a calibrated answer, and how
    # often it lets a second model see its data. Validated here rather than
    # leaning on the DB check constraint, which would surface as a 500 instead
    # of the inline error the rest of this form gives.
    def update_categorization_tuning
      return unless params[:family].present?
      return unless preview_features_enabled?

      updates = {}

      if params[:family][:categorization_confidence_threshold].present? && ENV["CATEGORIZATION_CONFIDENCE_THRESHOLD"].blank?
        updates[:categorization_confidence_threshold] = unit_interval!(
          params[:family][:categorization_confidence_threshold],
          t("settings.hostings.categorization_provider_selector.confidence_threshold_label")
        )
      end

      if params[:family][:categorization_shadow_rate].present? && ENV["CATEGORIZATION_SHADOW_RATE"].blank?
        updates[:categorization_shadow_rate] = unit_interval!(
          params[:family][:categorization_shadow_rate],
          t("settings.hostings.categorization_provider_selector.shadow_rate_label")
        )
      end

      Current.family.update!(updates) if updates.any?
    end

    def unit_interval!(raw, field_label)
      value = Float(raw.to_s.strip) rescue nil

      if value.nil? || value.negative? || value > 1
        raise Setting::ValidationError,
              t("settings.hostings.update.invalid_categorization_rate", field: field_label)
      end

      value
    end

    def ensure_admin
      redirect_to settings_hosting_path, alert: t(".not_authorized") unless Current.user.admin?
    end

    # Everything under params[:setting] is stored in the global Setting and
    # applies to every family; params[:family] only touches Current.family.
    def ensure_instance_settings_manager
      return unless params.key?(:setting)
      redirect_to settings_hosting_path, alert: t(".not_authorized") unless Current.user.manages_instance_settings?
    end

    def ensure_super_admin_for_onboarding
      onboarding_params = %i[onboarding_state invite_only_default_family_id]
      return unless onboarding_params.any? { |p| hosting_params.key?(p) }
      redirect_to settings_hosting_path, alert: t(".not_authorized") unless Current.user.super_admin?
    end

    def sync_auto_sync_scheduler!
      AutoSyncScheduler.sync!
    rescue StandardError => error
      Rails.logger.error("[AutoSyncScheduler] Failed to sync scheduler: #{error.message}")
      Rails.logger.error(error.backtrace.join("\n"))
      flash[:alert] = t(".scheduler_sync_failed")
    end

    def sync_market_data_scheduler!
      MarketDataScheduler.sync!
    rescue StandardError => error
      Rails.logger.error("[MarketDataScheduler] Failed to sync scheduler: #{error.message}")
      Rails.logger.error(error.backtrace.join("\n"))
      MarketDataScheduler.capture_sync_failure(error, source: self.class.name, user: Current.user)
      flash[:alert] = t(".scheduler_sync_failed")
    end

    def update_encrypted_setting(param_key)
      return unless hosting_params.key?(param_key)
      value = hosting_params[param_key].to_s.strip

      # "********" is the masked placeholder rendered for an existing key; it
      # means "leave the stored value untouched". A blank submission, however,
      # is an explicit request to clear the key, so persist nil in that case.
      return if value == "********"

      Setting.public_send(:"#{param_key}=", value.presence)
    end

    def current_user_timezone
      Current.family&.timezone.presence || "UTC"
    end

    # A cache clear can only reload rates when a provider is configured
    def market_data_provider_configured?
      ExchangeRate.configured_provider.present?
    end
end
