# Settings of the whole server, as opposed to one family's.
class Api::V1::ServerSettingsController < Api::V1::BaseController
  BOOLEANS = %i[auto_sync_enabled market_data_sync_enabled brand_fetch_high_res_logos].freeze
  TIMES = %i[auto_sync_time market_data_sync_time].freeze
  TEXTS = %i[openai_access_token openai_uri_base openai_model brand_fetch_client_id].freeze
  MINIMUMS = { llm_max_items_per_call: 1, openai_request_timeout: Provider::Openai::MIN_REQUEST_TIMEOUT }.freeze
  SIGN_UP = %i[onboarding_state require_email_confirmation].freeze

  # A setting whose environment variable is set can't be changed here.
  ENVIRONMENT = {
    openai_access_token: "OPENAI_ACCESS_TOKEN",
    openai_uri_base: "OPENAI_URI_BASE",
    openai_model: "OPENAI_MODEL",
    openai_json_mode: "LLM_JSON_MODE",
    llm_max_items_per_call: "LLM_MAX_ITEMS_PER_CALL",
    openai_request_timeout: "OPENAI_REQUEST_TIMEOUT",
    brand_fetch_client_id: "BRAND_FETCH_CLIENT_ID",
    brand_fetch_high_res_logos: "BRAND_FETCH_HIGH_RES_LOGOS"
  }.freeze

  before_action :require_server_manager

  rescue_from(Setting::ValidationError) { |error| render_error :unprocessable_entity, error.message }

  def show
    render json: settings_json
  end

  def update
    return require_server_manager(super_admin: true) if SIGN_UP.any? { |field| params.key?(field) } && !Current.user.super_admin?

    # All of them are checked before the first one is saved.
    changes = requested_changes
    changes.each { |field, value| Setting.public_send("#{field}=", value) }

    return render_error(:unprocessable_entity, t("settings.hostings.update.scheduler_sync_failed")) unless reschedule(changes)
    render json: settings_json
  end

  private
    def require_server_manager(super_admin: false)
      return if !super_admin && self_hosted? && Current.user.manages_instance_settings?

      render_error :forbidden, t("settings.hostings.not_authorized")
    end

    def requested_changes
      locked = locked_fields.find { |field| params.key?(field) }
      raise InvalidParam, locked if locked

      changes = {}
      (BOOLEANS + %i[require_email_confirmation]).each { |field| changes[field] = boolean_param(field) if params.key?(field) }
      TIMES.each { |field| changes.merge!(time_changes(field)) if params.key?(field) }
      TEXTS.each { |field| changes[field] = params[field].nil? ? nil : text_param(field).strip.presence if params.key?(field) }
      MINIMUMS.each { |field, minimum| changes[field] = number_param(field, minimum) if params.key?(field) }
      changes[:openai_json_mode] = choice_param(:openai_json_mode, [ nil, *Provider::Openai::JSON_MODES ]) if params.key?(:openai_json_mode)
      changes[:onboarding_state] = choice_param(:onboarding_state, Setting::ONBOARDING_STATES) if params.key?(:onboarding_state)
      check_openai(changes)
      changes
    end

    def time_changes(field)
      raise Setting::ValidationError, t("settings.hostings.update.invalid_sync_time") unless Setting.valid_auto_sync_time?(params[field])

      { field => params[field].strip, field.to_s.sub("_time", "_timezone") => Current.family.timezone.presence || "UTC" }
    end

    def number_param(field, minimum)
      value = params[field]
      raise InvalidParam, field unless value.nil? || (value.is_a?(Integer) && value.between?(minimum, 1_000_000))
      value
    end

    def choice_param(field, choices)
      raise InvalidParam, field unless params[field].in?(choices)
      params[field]
    end

    def check_openai(changes)
      return unless changes.key?(:openai_uri_base) || changes.key?(:openai_model)

      Setting.validate_openai_config!(
        uri_base: changes.fetch(:openai_uri_base) { current(:openai_uri_base) }.to_s,
        model: changes.fetch(:openai_model) { current(:openai_model) }.to_s
      )
    end

    def reschedule(changes)
      AutoSyncScheduler.sync! if changes.keys.any? { |field| field.start_with?("auto_sync") }
      MarketDataScheduler.sync! if changes.keys.any? { |field| field.start_with?("market_data_sync") }
      true
    rescue StandardError => error
      Rails.logger.error("[ServerSettings] Failed to update the schedule: #{error.full_message(highlight: false)}")
      false
    end

    def locked_fields
      ENVIRONMENT.select { |_field, name| ENV[name].present? }.keys
    end

    # What is in effect: the environment goes before what is saved.
    def current(field)
      ENV[ENVIRONMENT[field]].presence || Setting.public_send(field).presence
    end

    def settings_json
      {
        locked: locked_fields,
        **(TIMES + %i[auto_sync_timezone market_data_sync_timezone auto_sync_enabled market_data_sync_enabled]).index_with { |field| Setting.public_send(field) },
        openai_access_token_set: current(:openai_access_token).present?,
        openai_uri_base: current(:openai_uri_base),
        openai_model: current(:openai_model),
        openai_json_mode: Provider::Openai.json_mode,
        llm_max_items_per_call: current(:llm_max_items_per_call)&.to_i,
        openai_request_timeout: current(:openai_request_timeout)&.to_i,
        brand_fetch_client_id: current(:brand_fetch_client_id),
        brand_fetch_high_res_logos: current(:brand_fetch_high_res_logos).in?([ true, "true" ]),
        onboarding_state: Setting.onboarding_state,
        require_email_confirmation: Setting.require_email_confirmation
      }
    end
end
