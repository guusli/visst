# Deprecated: reads the AI ENV and `Setting` fields as an AI configuration, so installs
# configured either way keep working.
#
# Each value resolves the way the provider code resolves it. Wherever that code has a resolver
# (Provider::Registry and the providers it builds, Ai::LegacyEnvConfig::Jev), this calls it.
#
# It's built in every process. The release that stops reading the old variables deletes this file.
class Ai::LegacyEnvConfig
  class << self
    attr_accessor :unreachably_warned
  end

  LLM_FEATURES = %i[detect_merchants enhance_merchants].freeze
  # Each generation feature's prompt folder: OpenAI's detailed prompt on native OpenAI, the
  # simplified one on custom servers, and Anthropic's own.
  PROMPTS = {
    categorize: "categorize_transactions", detect_merchants: "detect_merchants",
    enhance_merchants: "enhance_merchants"
  }.freeze
  SIMPLE_PROMPTS = %i[categorize detect_merchants enhance_merchants].freeze
  JSON_MODES = Ai::Config::Endpoint::JSON_MODES.map(&:to_s).freeze
  ANTHROPIC_MAX_TOKENS = 4096
  DEFAULT_CONTEXT_WINDOW = 2048

  # The inputs a snapshot depends on, so Ai::Config rebuilds when one changes.
  ENV_PREFIXES = %w[OPENAI_ ANTHROPIC_ LLM_ JEV_ CATEGORIZATION_PROVIDER].freeze
  SETTING_FIELDS = %i[
    openai_access_token openai_uri_base openai_model openai_request_timeout anthropic_access_token anthropic_model
    anthropic_base_url llm_provider jev_api_key jev_endpoint jev_model openai_json_mode llm_context_window llm_max_response_tokens
    llm_max_items_per_call categorization_provider
  ].freeze
  CATEGORIZATION_PROVIDERS = %w[llm jev].freeze

  def self.build = new.build

  # Which model categorizes every family's transactions: CATEGORIZATION_PROVIDER, then the
  # instance's setting, else the LLM.
  def self.categorization_provider
    [ ENV["CATEGORIZATION_PROVIDER"].presence, Setting.categorization_provider.presence ]
      .find { CATEGORIZATION_PROVIDERS.include?(_1) } || "llm"
  end

  # The prompt variant the providers send for `feature` to this kind of endpoint: Anthropic's own,
  # the simplified one on a custom OpenAI-compatible server, otherwise OpenAI's detailed one.
  def self.prompt_for(feature, endpoint)
    source = Ai::Routes.source_of(feature)   # a shadow runs its primary's variant
    base = PROMPTS[source]
    return unless base && endpoint.protocol != :jev

    if endpoint.protocol == :anthropic then "#{base}_anthropic"
    elsif endpoint.protocol == :compatible && SIMPLE_PROMPTS.include?(source) &&
          Provider::Openai.custom_endpoint?(endpoint.base_url) then "#{base}_simple"
    else base
    end
  end

  # The OpenAI endpoint's URL, set or not its token: OPENAI_URI_BASE, then the saved setting.
  def self.openai_uri_base = ENV["OPENAI_URI_BASE"].presence || Setting.openai_uri_base.presence

  # OPENAI_EXTRA_HEADERS without the session-valued ones ({session_id}).
  def self.static_openai_headers = Provider::Openai.extra_headers.reject { |_, value| value.include?("{session_id}") }

  # The OpenAI endpoint's JSON mode: LLM_JSON_MODE, then the saved setting, then auto.
  def self.openai_json_mode
    [ ENV["LLM_JSON_MODE"].presence, Setting.openai_json_mode.presence ].find { JSON_MODES.include?(_1) } || "auto"
  end

  # Items sent per LLM call: LLM_MAX_ITEMS_PER_CALL, then the saved setting, then the default.
  def self.batch_size
    [ ENV["LLM_MAX_ITEMS_PER_CALL"], Setting.llm_max_items_per_call ].map(&:to_i).find(&:positive?) || Ai::Config::Model::DEFAULT_BATCH_SIZE
  end

  def self.fingerprint
    [ ENV.to_h.select { |name, _| name.start_with?(*ENV_PREFIXES) }.sort, SETTING_FIELDS.map { Setting.public_send(_1) } ].hash
  end

  def build
    @unbuildable = []
    llm = { openai: openai, anthropic: anthropic }.compact
    jev_model = jev

    # Walks the LLM order and stops at a provider that can't be built. Generations list only the provider it picks, so failover never
    # sends a family's data to a provider the install doesn't use.
    reached = reachable_llm_models(llm)
    preferred = [ reached.first ].compact
    routes = LLM_FEATURES.index_with { |feature| route_list(feature, preferred) }
    # Jev or the LLM, never both, so a Jev outage doesn't send a batch to the LLM; the shadow
    # route runs the other one.
    jev_first = jev_model && self.class.categorization_provider == "jev"
    routes[:categorize] = route_list(:categorize, jev_first ? [ jev_model ] : preferred)
    routes[:shadow_categorize] = route_list(:shadow_categorize, jev_first ? preferred : [ jev_model ].compact)

    endpoints = (llm.values.map(&:first) + [ jev_model&.endpoint ].compact).uniq
    models = (reached + [ jev_model ]).compact.uniq

    Ai::Config.new(endpoints:, models:, routes: routes.reject { |_, list| list.empty? })
  end

  private
    # [endpoint, model or nil]. A custom URL without a model gets an endpoint and no model, as
    # Provider::Registry builds no client for it (Setting.validate_openai_config!, #4408).
    def openai
      token = env("OPENAI_ACCESS_TOKEN") || Setting.openai_access_token.presence
      return unless token

      uri_base = openai_uri_base
      # A regional OpenAI host (us.api.openai.com) is native OpenAI, not a custom server (#4836).
      custom = Provider::Openai.custom_endpoint?(uri_base)
      provider = Provider::Registry.get_provider(:openai)
      endpoint = Ai::Config::Endpoint.new(
        name: custom ? "openai_compatible" : "openai", protocol: :compatible, preset: (:openai unless custom),
        base_url: uri_base, api_key: token, extra_headers: self.class.static_openai_headers, location: Ai::Config::Endpoint.location_for(uri_base),
        timeout_seconds: Provider::Openai.request_timeout, responses_api: provider&.supports_responses_endpoint? || false,
        json_mode: self.class.openai_json_mode
      )
      name = Provider::Openai.effective_model
      flag = ENV["OPENAI_SUPPORTS_PDF_PROCESSING"]   # raw: set but empty was an opt-out, and stays one
      vision = (flag.nil? || flag.downcase.in?(%w[true 1 yes])) &&
               (custom || Provider::Openai::VISION_CAPABLE_MODEL_PREFIXES.any? { name.start_with?(_1) })
      model = provider && llm_model(endpoint, provider, name, context_window: custom ? context_window : explicit_context_window,
                                    max_output_tokens: positive(env("LLM_MAX_RESPONSE_TOKENS"), Setting.llm_max_response_tokens),
                                    vision:, documents: vision && !custom)
      [ endpoint, model ]
    end

    def anthropic
      token = env("ANTHROPIC_ACCESS_TOKEN") || env("ANTHROPIC_API_KEY") || Setting.anthropic_access_token.presence
      return unless token

      base_url = env("ANTHROPIC_BASE_URL") || Setting.anthropic_base_url.presence
      provider = buildable(:anthropic) { Provider::Registry.get_provider(:anthropic) }
      endpoint = Ai::Config::Endpoint.new(
        name: "anthropic", protocol: :anthropic, preset: (:anthropic if anthropic_native?(base_url)), base_url:, api_key: token,
        location: Ai::Config::Endpoint.location_for(base_url), timeout_seconds: ENV.fetch("ANTHROPIC_REQUEST_TIMEOUT", 600).to_i
      )
      name = Provider::Anthropic.effective_model
      vision = base_url.present? || Provider::Anthropic::VISION_CAPABLE_MODEL_PREFIXES.any? { name.to_s.start_with?(_1) }
      model = provider && llm_model(endpoint, provider, name,
                                    context_window: explicit_context_window,
                                    max_output_tokens: positive(env("ANTHROPIC_MAX_TOKENS")) || ANTHROPIC_MAX_TOKENS,
                                    vision:, documents: vision && anthropic_native?(base_url))
      [ endpoint, model ]
    end

    # What the providers accept: chat's prefix allow-list decides `tools` and `streaming`, and PDF
    # support decides `vision` (a custom server is trusted with images unless
    # OPENAI_SUPPORTS_PDF_PROCESSING is off, which also keeps it out of PDF import). `documents`, a
    # PDF sent as a file, only where the provider reads one natively: Anthropic and OpenAI's own
    # API. llama.cpp and Gemini's compatible API refuse RubyLLM's file part, and OpenRouter bills
    # parsing it. Every LLM model does structured output.
    def llm_model(endpoint, provider, name, context_window:, max_output_tokens:, vision:, documents:)
      capabilities = %i[structured_output]
      capabilities += %i[tools streaming] if provider.supports_model?(name)
      capabilities << :vision if vision
      capabilities << :documents if documents
      Ai::Config::Model.new(endpoint:, name:, capabilities:, context_window:, max_output_tokens:, batch_size:)
    end

    # The deprecated budgets: on a custom server, LLM_CONTEXT_WINDOW (2048 by default,
    # a guard for small local models); the response cap only when someone set one; and
    # LLM_MAX_ITEMS_PER_CALL items per call.
    def context_window = explicit_context_window || DEFAULT_CONTEXT_WINDOW

    # A cloud model's real window is far larger than the 2048 guard, which would split its batches
    # into several calls, so native OpenAI and Anthropic are token-sliced only when one is set.
    def explicit_context_window = positive(env("LLM_CONTEXT_WINDOW"), Setting.llm_context_window)

    def batch_size = self.class.batch_size

    def positive(*values) = values.map(&:to_i).find(&:positive?)

    # Jev, when RubyLLM can reach it (Jev.unreachable_reason). An endpoint it can't reach is left
    # out with a warning, so `categorize` uses the LLM. The config is rebuilt on every request, so
    # each endpoint and reason is logged for support once per process.
    def jev
      return unless Jev.configured?

      url = Jev.effective_endpoint
      if (reason = Jev.unreachable_reason(url))
        key = "#{Ai::Instrumentation::Redactor.url(url)}|#{reason}"
        unless (self.class.unreachably_warned ||= Set.new).include?(key)
          recorded = DebugLogEntry.capture(
            category: "ai_configuration", level: "error",
            message: "Jev endpoint is not supported and was ignored; categorize falls back to the LLM provider",
            source: "Ai::LegacyEnvConfig", provider_key: "jev",
            metadata: { endpoint: Jev.endpoint_origin(url), reason:, detail: Jev::UNSUPPORTED.fetch(reason) }
          )
          self.class.unreachably_warned << key if recorded   # a failed write is tried again on the next build
        end
        Rails.logger.warn("[Ai::LegacyEnvConfig] Jev left out: #{Jev.endpoint_origin(url)}: #{Jev::UNSUPPORTED.fetch(reason)}")
        return
      end

      endpoint = Jev.endpoint(url, api_key: Jev.api_key, timeout_seconds: ENV.fetch("JEV_REQUEST_TIMEOUT", 30).to_i,
                                   parallel_requests: positive(env("JEV_CONCURRENCY")))
      Ai::Config::Model.new(endpoint:, name: Jev.effective_model, capabilities: Jev.capabilities(endpoint, model: Jev.effective_model))
    end

    # Anthropic's own API, written out or not: it keeps the preset, and with it the PDF limits.
    def anthropic_native?(url)
      url.blank? || URI.parse(url.to_s).host.to_s.casecmp?("api.anthropic.com")
    rescue URI::InvalidURIError
      false
    end

    def route_list(feature, models)
      models.map do |model|
        Ai::Route.new(feature:, model:, prompt: self.class.prompt_for(feature, model.endpoint))
      end
    end

    def openai_uri_base = self.class.openai_uri_base

    def reachable_llm_models(llm)
      Provider::Registry.llm_provider_order.each_with_object([]) do |name, models|
        break models if @unbuildable.include?(name)

        models << llm[name].last if llm[name]&.last
      end
    end

    def buildable(name)
      yield
    rescue Provider::Error
      @unbuildable << name
      nil
    end

    def env(name) = ENV[name].presence
end
