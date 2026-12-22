require "test_helper"

class Provider::OpenaiTest < ActiveSupport::TestCase
  ENDPOINT = "https://ai.example.test/v1/chat/completions".freeze
  SCHEMA = { type: "object", properties: {}, additionalProperties: false }.freeze

  test "a custom base URL without a model is refused" do
    error = assert_raises(Provider::Openai::Error) do
      Provider::Openai.new("ollama-local", uri_base: "http://localhost:11434/v1", model: nil)
    end

    assert_match(/Model is required/, error.message)
  end

  test "a custom base URL accepts any model name, as a local server's models are its own" do
    local = Provider::Openai.new("ollama-local", uri_base: "http://localhost:11434/v1", model: "llama3.1")

    assert_equal "llama3.1", local.model
  end

  test "only OpenAI's own hosts count as a hosted OpenAI endpoint" do
    [ "https://api.openai.com", "https://api.openai.com/v1/", "https://us.api.openai.com", "https://EU.api.openai.com/v1" ].each do |url|
      assert Provider::Openai.hosted_endpoint?(url), url
    end

    [ "http://us.api.openai.com", "https://evil-api.openai.com", "https://api.openai.com.example.com",
      "https://us.api.openai.com/proxy", "https://us.api.openai.com:8443", "https://custom.example/v1", "not a url" ].each do |url|
      assert_not Provider::Openai.hosted_endpoint?(url), url
    end
  end

  test "effective_model uses Setting when ENV is unset" do
    Setting.stubs(:openai_model).returns("llama3")
    with_env_overrides("OPENAI_MODEL" => nil) do
      assert_equal "llama3", Provider::Openai.effective_model
    end
  end

  test "effective_model treats blank ENV as unset and uses Setting" do
    Setting.stubs(:openai_model).returns("llama3")
    with_env_overrides("OPENAI_MODEL" => "") do
      assert_equal "llama3", Provider::Openai.effective_model
    end
  end

  test "effective_model prefers ENV over Setting" do
    Setting.stubs(:openai_model).returns("llama3")
    with_env_overrides("OPENAI_MODEL" => "gpt-4o") do
      assert_equal "gpt-4o", Provider::Openai.effective_model
    end
  end

  test "effective_model falls back to default when ENV and Setting are blank" do
    with_env_overrides("OPENAI_MODEL" => "") do
      Setting.stubs(:openai_model).returns(nil)
      assert_equal Provider::Openai::DEFAULT_MODEL, Provider::Openai.effective_model

      Setting.stubs(:openai_model).returns("")
      assert_equal Provider::Openai::DEFAULT_MODEL, Provider::Openai.effective_model
    end
  end

  test "request_timeout uses ENV then Setting then default" do
    Setting.stubs(:openai_request_timeout).returns(nil)
    with_env_overrides("OPENAI_REQUEST_TIMEOUT" => nil) do
      assert_equal Provider::Openai::DEFAULT_REQUEST_TIMEOUT, Provider::Openai.request_timeout
    end

    Setting.stubs(:openai_request_timeout).returns(180)
    with_env_overrides("OPENAI_REQUEST_TIMEOUT" => nil) do
      assert_equal 180, Provider::Openai.request_timeout
    end

    Setting.stubs(:openai_request_timeout).returns(180)
    with_env_overrides("OPENAI_REQUEST_TIMEOUT" => "300") do
      assert_equal 300, Provider::Openai.request_timeout
    end
  end

  test "request_timeout is passed to OpenAI client" do
    with_env_overrides("OPENAI_REQUEST_TIMEOUT" => nil, "OPENAI_EXTRA_HEADERS" => nil) do
      Setting.stubs(:openai_request_timeout).returns(180)
      ::OpenAI::Client.expects(:new).with(access_token: "test-token", request_timeout: 180).returns(mock)

      Provider::Openai.new("test-token")
    end
  end

  test "extra_headers parses valid JSON, stringifies keys and values, drops blanks" do
    with_env_overrides("OPENAI_EXTRA_HEADERS" => '{"x-session": "abc", "Retry": 3, "empty": "", "drop": null}') do
      assert_equal({ "x-session" => "abc", "Retry" => "3" }, Provider::Openai.extra_headers)
    end
  end

  test "extra_headers stringifies nested values Ruby-style" do
    with_env_overrides("OPENAI_EXTRA_HEADERS" => '{"x-meta":{"a":1}}') do
      assert_equal({ "x-meta" => '{"a" => 1}' }, Provider::Openai.extra_headers)
    end
  end

  test "extra_headers returns empty hash for unset, blank, malformed, and non-object JSON" do
    with_env_overrides("OPENAI_EXTRA_HEADERS" => nil) do
      assert_equal({}, Provider::Openai.extra_headers)
    end

    with_env_overrides("OPENAI_EXTRA_HEADERS" => "  ") do
      assert_equal({}, Provider::Openai.extra_headers)
    end

    with_env_overrides("OPENAI_EXTRA_HEADERS" => "{not json") do
      Rails.logger.expects(:error).with(regexp_matches(/OPENAI_EXTRA_HEADERS must be a JSON object/))
      assert_equal({}, Provider::Openai.extra_headers)
    end

    with_env_overrides("OPENAI_EXTRA_HEADERS" => "[1,2]") do
      Rails.logger.expects(:error).with(regexp_matches(/must be a JSON object/))
      assert_equal({}, Provider::Openai.extra_headers)
    end
  end

  test "client construction receives parsed extra_headers" do
    with_env_overrides(
      "OPENAI_REQUEST_TIMEOUT" => nil,
      "OPENAI_EXTRA_HEADERS" => '{"X-Static":"1"}'
    ) do
      Setting.stubs(:openai_request_timeout).returns(nil)
      ::OpenAI::Client.expects(:new).with(
        access_token: "test-token",
        request_timeout: 60,
        extra_headers: { "X-Static" => "1" }
      ).returns(mock)

      Provider::Openai.new("test-token")
    end
  end

  test "asks for the schema's shape and returns the parsed answer" do
    request = stub_request(:post, ENDPOINT).with { |req|
      body = JSON.parse(req.body)
      body["model"] == "local" &&
        body["messages"] == [ { "role" => "system", "content" => "Be brief" }, { "role" => "user", "content" => "Hi" } ] &&
        body.dig("response_format", "json_schema", "name") == "greeting"
    }.to_return(answer('{"greeting": "hello"}'))

    assert_equal({ "greeting" => "hello" }, ask)
    assert_requested request, times: 1
  end

  test "falls back to weaker JSON modes when the server refuses them" do
    modes = []
    stub_request(:post, ENDPOINT).to_return do |req|
      modes << JSON.parse(req.body).dig("response_format", "type")
      modes.last ? { status: 400, body: { error: { message: "unsupported" } }.to_json, headers: json } : answer('{"ok": true}')
    end

    assert_equal({ "ok" => true }, ask)
    assert_equal [ "json_schema", "json_object", nil ], modes
  end

  test "a chosen JSON mode is the only one tried" do
    stub_request(:post, ENDPOINT).to_return(answer("no json here"))

    assert_raises(Provider::Openai::JsonError) { ask(json_mode: "none") }
    assert_requested :post, ENDPOINT, times: 1
  end

  test "reads JSON wrapped in thinking and a code fence" do
    stub_request(:post, ENDPOINT).to_return(answer("<think>{hmm}</think>Sure!\n```json\n{\"ok\": true}\n```"))

    assert_equal({ "ok" => true }, ask)
  end

  test "outages and rate limits can be retried, a refused key or spent credit can't" do
    { 500 => "down", 429 => "slow down" }.each do |status, message|
      stub_error(status, message)
      assert_raises(Provider::Openai::RetryableError) { ask }
    end

    { 401 => "bad key", 429 => "You exceeded your current quota" }.each do |status, message|
      stub_error(status, message)
      error = assert_raises(Provider::Openai::Error) { ask }
      assert_not_kind_of Provider::Openai::RetryableError, error
      assert_includes error.message, message
    end
  end

  test "a timeout can be retried" do
    stub_request(:post, ENDPOINT).to_timeout

    assert_raises(Provider::Openai::RetryableError) { ask }
  end

  test "is configured by a key, and by a model too when the server isn't OpenAI" do
    with_env_overrides("OPENAI_ACCESS_TOKEN" => nil, "OPENAI_URI_BASE" => nil, "OPENAI_MODEL" => nil) do
      assert_not Provider::Openai.configured?
      Setting.openai_access_token = "key"
      assert Provider::Openai.configured?
      Setting.openai_uri_base = "https://ai.example.test/v1"
      assert_not Provider::Openai.configured?
      Setting.openai_model = "local"
      assert Provider::Openai.configured?
    end
  end

  private
    def ask(json_mode: nil)
      Provider::Openai.new("key", uri_base: "https://ai.example.test/v1", model: "local", json_mode:)
                      .complete_json(instructions: "Be brief", input: "Hi", schema: SCHEMA, schema_name: "greeting")
    end

    def json = { "Content-Type" => "application/json" }

    def answer(content)
      { status: 200, body: { choices: [ { message: { content: } } ] }.to_json, headers: json }
    end

    def stub_error(status, message)
      stub_request(:post, ENDPOINT).to_return(status:, body: { error: { message: } }.to_json, headers: json)
    end
end
