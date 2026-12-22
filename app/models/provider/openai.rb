# The one AI client: any server that speaks OpenAI's chat completions API (OpenAI, OpenRouter,
# LiteLLM, Ollama, llama.cpp, vLLM, LM Studio). Environment variables win over the settings page.
class Provider::Openai < Provider
  Error = Class.new(Provider::Error)
  # Passes on its own: a timeout, a rate limit or an outage.
  RetryableError = Class.new(Error)
  # The server refused the request's JSON mode, or its answer wasn't JSON.
  JsonError = Class.new(Error)

  DEFAULT_MODEL = "gpt-4.1".freeze
  DEFAULT_REQUEST_TIMEOUT = 60
  MIN_REQUEST_TIMEOUT = 1
  DEFAULT_ITEMS_PER_CALL = 25
  # api.openai.com and its regional hosts (us.api.openai.com), which some keys must use
  HOSTED_API_HOST = /\A(?:[a-z0-9-]+\.)?api\.openai\.com\z/

  # How the server is asked for JSON. Without a choice, each is tried in turn until one works.
  JSON_MODES = %w[strict json_object none].freeze

  class << self
    def configured?
      access_token.present? && (effective_model.present? && !model_missing?)
    end

    def from_settings
      new(access_token, uri_base: uri_base, model: configured_model) if configured?
    end

    # Whether a base URL points at an OpenAI-compatible provider other than OpenAI.
    # A blank base URL means OpenAI's default endpoint.
    def custom_endpoint?(uri_base)
      uri_base.present? && !hosted_endpoint?(uri_base)
    end

    def hosted_endpoint?(uri_base)
      uri = URI.parse(uri_base.to_s)
      path = uri.path.to_s.sub(%r{/+\z}, "")

      uri.scheme == "https" && uri.host.to_s.downcase.match?(HOSTED_API_HOST) && uri.port == 443 && path.in?([ "", "/v1" ])
    rescue URI::InvalidURIError
      false
    end

    def effective_model
      configured_model || DEFAULT_MODEL
    end

    # Seconds one request may take.
    def request_timeout
      configured = positive_integer(ENV["OPENAI_REQUEST_TIMEOUT"]) || positive_integer(Setting.openai_request_timeout)
      [ configured || DEFAULT_REQUEST_TIMEOUT, MIN_REQUEST_TIMEOUT ].max
    end

    # How many transactions one request may ask about.
    def items_per_call
      positive_integer(ENV["LLM_MAX_ITEMS_PER_CALL"]) || positive_integer(Setting.llm_max_items_per_call) || DEFAULT_ITEMS_PER_CALL
    end

    # The JSON mode chosen for this server, or nil to try each ("auto"). An
    # unknown ENV value is ignored in favor of the stored setting.
    def json_mode
      return if ENV["LLM_JSON_MODE"] == "auto"

      [ ENV["LLM_JSON_MODE"], Setting.openai_json_mode ].find { |mode| JSON_MODES.include?(mode) }
    end

    # Extra HTTP headers from OPENAI_EXTRA_HEADERS, a JSON object. A value that doesn't parse is
    # logged without its content and ignored, so AI calls never break from it.
    def extra_headers
      raw = ENV["OPENAI_EXTRA_HEADERS"].presence
      return {} unless raw

      JSON.parse(raw).to_h.transform_keys(&:to_s).transform_values(&:to_s).compact_blank
    rescue JSON::ParserError, TypeError, NoMethodError
      Rails.logger.error("OPENAI_EXTRA_HEADERS must be a JSON object; ignoring")
      {}
    end

    private
      def access_token = ENV["OPENAI_ACCESS_TOKEN"].presence || Setting.openai_access_token.presence

      def uri_base = ENV["OPENAI_URI_BASE"].presence || Setting.openai_uri_base.presence

      def configured_model = ENV["OPENAI_MODEL"].presence || Setting.openai_model.presence

      # Only OpenAI itself has a model to fall back to.
      def model_missing? = custom_endpoint?(uri_base) && configured_model.nil?

      def positive_integer(value)
        number = Integer(value.to_s.strip, 10, exception: false)
        number if number&.positive?
      end
  end

  attr_reader :model

  def initialize(access_token, uri_base: nil, model: nil, json_mode: self.class.json_mode)
    if self.class.custom_endpoint?(uri_base) && model.blank?
      raise Error, "Model is required when using a custom OpenAI-compatible provider"
    end

    @model = model.presence || DEFAULT_MODEL
    @json_modes = json_mode ? [ json_mode ] : JSON_MODES
    @client = ::OpenAI::Client.new(**{
      access_token:, uri_base: uri_base.presence, request_timeout: self.class.request_timeout,
      extra_headers: self.class.extra_headers.presence
    }.compact)
  end

  # Asks for an answer in the schema's shape and returns the parsed JSON object. Each JSON mode is
  # tried until the server accepts it and answers with JSON.
  def complete_json(instructions:, input:, schema:, schema_name:)
    failure = nil

    @json_modes.each do |mode|
      return parse_json(chat(instructions:, input:, response_format: response_format(mode, schema, schema_name)))
    rescue JsonError => error
      failure = error
    end

    raise failure
  end

  private
    attr_reader :client

    def chat(instructions:, input:, response_format:)
      response = client.chat(parameters: {
        model:,
        messages: [ { role: "system", content: instructions }, { role: "user", content: input } ],
        response_format:
      }.compact)

      response.dig("choices", 0, "message", "content").to_s
    rescue Faraday::Error => error
      raise error_for(error)
    rescue JSON::ParserError, NoMethodError, TypeError
      raise Error, "the server's answer isn't a chat completion"
    end

    def response_format(mode, schema, name)
      case mode
      when "strict" then { type: "json_schema", json_schema: { name:, strict: true, schema: } }
      when "json_object" then { type: "json_object" }
      end
    end

    # Models without a JSON mode can wrap the object in thinking, prose or a code fence.
    def parse_json(content)
      text = content.sub(%r{\A.*</think>}m, "")
      json = JSON.parse(text[/\{.*\}/m].to_s)
      raise JsonError, "the model's answer isn't a JSON object" unless json.is_a?(Hash)

      json
    rescue JSON::ParserError
      raise JsonError, "the model's answer isn't JSON"
    end

    def error_for(error)
      status = error.response_status
      klass = if status == 400 || status == 422
        JsonError
      elsif status.nil? || status == 408 || (status == 429 && !out_of_credit?(error)) || status >= 500
        RetryableError
      else
        Error
      end

      klass.new([ status, provider_message(error) ].compact.join(": "))
    end

    def out_of_credit?(error) = provider_message(error).match?(/insufficient_quota|exceeded your current quota|no credits/i)

    def provider_message(error)
      body = error.response_body
      message = body.dig("error", "message") if body.is_a?(Hash) && body["error"].is_a?(Hash)
      (message.presence || error.message).to_s.truncate(300)
    end
end
