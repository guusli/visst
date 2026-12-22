class Provider::Openai < Provider
  # Subclass so errors caught in this provider are raised as Provider::Openai::Error
  Error = Class.new(Provider::Error)

  DEFAULT_MODEL = "gpt-4.1".freeze
  DEFAULT_REQUEST_TIMEOUT = 60
  MIN_REQUEST_TIMEOUT = 1
  SUPPORTED_MODELS = %w[gpt-4 gpt-5 gpt-6 o1 o3].freeze
  # Models that read images, which Ai::LegacyEnvConfig reads for `vision`.
  VISION_CAPABLE_MODEL_PREFIXES = %w[gpt-4o gpt-4-turbo gpt-4.1 gpt-5 gpt-6 o1 o3].freeze
  # api.openai.com and its regional hosts (us.api.openai.com), which some keys must use
  HOSTED_API_HOST = /\A(?:[a-z0-9-]+\.)?api\.openai\.com\z/

  # Whether a base URL points at OpenAI's own API rather than an
  # OpenAI-compatible provider, so OpenAI-only features stay enabled.
  # @param uri_base [String, nil] the configured base URL
  # @return [Boolean]
  def self.hosted_endpoint?(uri_base)
    uri = URI.parse(uri_base.to_s)
    normalized_path = uri.path.to_s.sub(%r{/+\z}, "")

    uri.scheme == "https" && uri.host.to_s.downcase.match?(HOSTED_API_HOST) &&
      uri.port == 443 && normalized_path.in?([ "", "/v1" ])
  rescue URI::InvalidURIError
    false
  end

  # Whether a base URL points at an OpenAI-compatible provider other than
  # OpenAI. A blank base URL means OpenAI's default endpoint.
  # @param uri_base [String, nil] the configured base URL
  # @return [Boolean]
  def self.custom_endpoint?(uri_base)
    uri_base.present? && !hosted_endpoint?(uri_base)
  end

  # Returns the effective model that would be used by the provider.
  # Priority: explicit ENV > Setting > DEFAULT_MODEL. A blank ENV value is
  # treated as unset and falls through to the Setting.
  def self.effective_model
    configured_model = ENV["OPENAI_MODEL"].presence || Setting.openai_model
    configured_model.presence || DEFAULT_MODEL
  end

  def self.configured?
    ENV["OPENAI_ACCESS_TOKEN"].present? || Setting.openai_access_token.present?
  end

  # Effective per-request HTTP timeout for OpenAI-compatible calls.
  # Precedence matches other self-hosting settings: ENV > Setting > default.
  #
  # @return [Integer] timeout in seconds, at least MIN_REQUEST_TIMEOUT
  def self.request_timeout
    configured = ENV["OPENAI_REQUEST_TIMEOUT"].to_s.strip.to_i
    configured = Setting.openai_request_timeout.to_i unless configured.positive?
    return DEFAULT_REQUEST_TIMEOUT unless configured.positive?

    [ configured, MIN_REQUEST_TIMEOUT ].max
  end

  # Extra HTTP headers for OpenAI-compatible requests, parsed from the
  # OPENAI_EXTRA_HEADERS env var (a JSON object). ENV-only: no Setting
  # fallback. Keys and values are stringified for Faraday; blank values are
  # dropped. Nested JSON values are Ruby-inspect-stringified, not
  # JSON-serialized. Fail-closed: any parse problem yields {} plus an error
  # log (raw value never logged) so AI calls never break from bad config.
  #
  # @return [Hash<String, String>] parsed headers, {} when unset or invalid
  def self.extra_headers
    raw = ENV["OPENAI_EXTRA_HEADERS"].presence
    return {} unless raw

    parsed = JSON.parse(raw)
    unless parsed.is_a?(Hash)
      Rails.logger.error("OPENAI_EXTRA_HEADERS must be a JSON object; ignoring")
      return {}
    end
    parsed.transform_keys(&:to_s).transform_values(&:to_s).compact_blank
  rescue JSON::ParserError, TypeError
    Rails.logger.error("OPENAI_EXTRA_HEADERS is not valid JSON; ignoring")
    {}
  end

  # The model a call uses when it doesn't name one.
  attr_reader :default_model

  # Builds a client that uses the effective request timeout for every OpenAI call.
  # Static extra headers from OPENAI_EXTRA_HEADERS are attached at construction;
  # session-valued headers are withheld for per-request resolution.
  #
  # @param access_token [String] API token for the OpenAI-compatible endpoint
  # @param uri_base [String, nil] custom endpoint base URL (OpenAI when nil)
  # @param model [String, nil] default model; required when uri_base is set
  # @return [void]
  # extra_headers: OPENAI_EXTRA_HEADERS unless the caller scopes them to another server.
  def initialize(access_token, uri_base: nil, model: nil, extra_headers: self.class.extra_headers)
    client_options = { access_token: access_token }
    llm_uri_base = uri_base.presence
    llm_model = model.presence
    client_options[:uri_base] = llm_uri_base if llm_uri_base.present?
    client_options[:request_timeout] = self.class.request_timeout
    @session_extra_headers = extra_headers.select { |_, value| value.include?("{session_id}") }
    static_headers = extra_headers.except(*@session_extra_headers.keys)
    client_options[:extra_headers] = static_headers if static_headers.present?

    # The proxy and TLS settings come from Ai::Transport::Http, the one resolver every AI client
    # uses (loopback never proxied, HTTPS_PROXY then HTTP_PROXY, NO_PROXY with CIDR blocks).
    @client = ::OpenAI::Client.new(**client_options, &Ai::Transport::Http.faraday_options(llm_uri_base || Ai::Transport::Http::OPENAI_BASE))
    @uri_base = llm_uri_base
    if custom_provider? && llm_model.blank?
      raise Error, "Model is required when using a custom OpenAI‑compatible provider"
    end
    @default_model = llm_model.presence || self.class.effective_model
  end

  def supports_model?(model)
    # If using custom uri_base, support any model
    return true if custom_provider?

    # Otherwise, check if model starts with any supported OpenAI prefix
    SUPPORTED_MODELS.any? { |prefix| model.start_with?(prefix) }
  end

  def supports_responses_endpoint?
    return @supports_responses_endpoint if defined?(@supports_responses_endpoint)

    env_override = ENV["OPENAI_SUPPORTS_RESPONSES_ENDPOINT"]
    if env_override.to_s.present?
      return @supports_responses_endpoint = ActiveModel::Type::Boolean.new.cast(env_override)
    end

    @supports_responses_endpoint = !custom_provider?
  end

  def provider_name
    custom_provider? ? "Custom OpenAI-compatible (#{@uri_base})" : "OpenAI"
  end

  def supported_models_description
    if custom_provider?
      @default_model.present? ? "configured model: #{@default_model}" : "any model"
    else
      "models starting with: #{SUPPORTED_MODELS.join(", ")}"
    end
  end

  def custom_provider?
    self.class.custom_endpoint?(@uri_base)
  end
end
