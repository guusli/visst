require "test_helper"
require "ostruct"

class Settings::HostingsControllerTest < ActionDispatch::IntegrationTest
  include ProviderTestHelper

  setup do
    # setting[...] values are instance-wide, so saving them takes a super
    # admin. Promote the fixture admin rather than switching users so the
    # family-scoped assertions below keep using dylan_family.
    users(:family_admin).update!(role: :super_admin)
    sign_in users(:family_admin)

    @provider = mock
    Provider::Registry.stubs(:get_provider).with(:twelve_data).returns(@provider)

    @provider.stubs(:health_status).returns(:healthy)
    Provider::Registry.stubs(:get_provider).with(:yahoo_finance).returns(@provider)
    @provider.stubs(:usage).returns(provider_success_response(
      OpenStruct.new(
        used: 10,
        limit: 100,
        utilization: 10,
        plan: "free",
      )
    ))
  end

  teardown do
    # These tests persist global Setting.* values; reset them so state can't
    # leak into later (order-dependent) tests.
    %i[twelve_data_api_key openai_access_token openai_request_timeout
       market_data_sync_enabled market_data_sync_time market_data_sync_timezone page_cache_days page_cache_max_mb page_cache_cooldown_minutes].each do |key|
      Setting.public_send("#{key}=", nil)
    end
  end

  test "cannot edit when self hosting is disabled" do
    @provider.stubs(:usage).returns(@usage_response)

    Rails.configuration.stubs(:app_mode).returns("managed".inquiry)
    get settings_hosting_url
    assert_response :forbidden

    patch settings_hosting_url, params: { setting: { onboarding_state: "invite_only" } }
    assert_response :forbidden
  end

  test "a family admin cannot change instance-wide settings on an instance with several families" do
    with_self_hosting do
      sign_in users(:empty)

      patch settings_hosting_url, params: { setting: {
        openai_access_token: "attacker-token",
        openai_uri_base: "https://attacker.example/v1",
        openai_model: "gpt-4.1"
      } }

      assert_redirected_to settings_hosting_url
      assert_equal I18n.t("settings.hostings.not_authorized"), flash[:alert]
      assert_nil Setting.openai_access_token
      assert_not_equal "https://attacker.example/v1", Setting.openai_uri_base
    end
  end

  test "a family admin sees why instance-wide settings are not offered" do
    with_self_hosting do
      sign_in users(:empty)

      get settings_hosting_url

      assert_response :success
      assert_includes response.body, I18n.t("settings.hostings.show.instance_settings_restricted")
      assert_select "form input[name^='setting[']", count: 0
    end
  end

  test "the admin of the only family on a self-hosted instance can change instance-wide settings" do
    with_self_hosting do
      Family.stubs(:limit).returns(stub(count: 1))
      sign_in users(:empty)

      patch settings_hosting_url, params: { setting: { twelve_data_api_key: "own-key" } }

      assert_redirected_to settings_hosting_url
      assert_equal "own-key", Setting.twelve_data_api_key

      get settings_hosting_url
      refute_includes response.body, I18n.t("settings.hostings.show.instance_settings_restricted")
    end
  end

  test "should get edit when self hosting is enabled" do
    @provider.expects(:usage).returns(@usage_response)

    with_self_hosting do
      get settings_hosting_url
      assert_response :success
    end
  end

  test "caps the Twelve Data usage bar at full width when usage exceeds the daily limit" do
    @provider.stubs(:usage).returns(provider_success_response(
      OpenStruct.new(used: 900, limit: 800, utilization: 112.5, plan: "free")
    ))

    with_self_hosting do
      get settings_hosting_url

      assert_response :success
      bar = css_select("div.w-52.bg-surface-inset > div.bg-green-500").sole
      assert_equal "width: 100%;", bar["style"]
    end
  end

  test "keeps the Twelve Data usage bar at the utilization when usage is within the daily limit" do
    with_self_hosting do
      get settings_hosting_url

      assert_response :success
      bar = css_select("div.w-52.bg-surface-inset > div.bg-green-500").sole
      assert_equal "width: 10%;", bar["style"]
    end
  end

  test "keeps a sliver of the Twelve Data usage bar visible when nothing is used" do
    @provider.stubs(:usage).returns(provider_success_response(
      OpenStruct.new(used: 0, limit: 800, utilization: 0, plan: "free")
    ))

    with_self_hosting do
      get settings_hosting_url

      assert_response :success
      bar = css_select("div.w-52.bg-surface-inset > div.bg-green-500").sole
      assert_equal "width: 2%;", bar["style"]
    end
  end

  test "the exchange-rate select shows the ENV provider over a saved setting" do
    Setting.exchange_rate_provider = "twelve_data"

    with_env_overrides("EXCHANGE_RATE_PROVIDER" => "yahoo_finance") do
      with_self_hosting do
        get settings_hosting_url

        assert_response :success
        assert_select "select#setting_exchange_rate_provider[disabled] option[selected]", count: 1
        assert_select "select#setting_exchange_rate_provider option[selected][value=yahoo_finance]"
      end
    end
  ensure
    Setting.exchange_rate_provider = nil
  end

  test "the exchange-rate select shows a padded, capitalised ENV provider" do
    with_env_overrides("EXCHANGE_RATE_PROVIDER" => " Yahoo_Finance ") do
      with_self_hosting do
        get settings_hosting_url

        assert_response :success
        assert_select "select#setting_exchange_rate_provider[disabled] option[selected][value=yahoo_finance]"
      end
    end
  end

  test "the exchange-rate select shows the saved setting when ENV is unset" do
    Setting.exchange_rate_provider = "yahoo_finance"

    with_env_overrides("EXCHANGE_RATE_PROVIDER" => nil) do
      with_self_hosting do
        get settings_hosting_url

        assert_response :success
        assert_select "select#setting_exchange_rate_provider:not([disabled]) option[selected][value=yahoo_finance]"
      end
    end
  ensure
    Setting.exchange_rate_provider = nil
  end

  test "shows Yahoo Finance rate limiting as a warning" do
    @provider.stubs(:health_status).returns(:rate_limited)

    with_env_overrides("EXCHANGE_RATE_PROVIDER" => "yahoo_finance") do
      with_self_hosting do
        get settings_hosting_url

        assert_response :success
        assert_select "div[class~=?]", "bg-warning/10"
        assert_includes response.body, "Yahoo Finance is temporarily rate limiting requests."
        assert_includes response.body, "Yahoo Finance rate limit reached."
        assert_includes response.body, "No action is required."
        assert_not_includes response.body, "firewall"
      end
    end
  end

  test "renders healthy unavailable and unknown Yahoo Finance states" do
    @provider.stubs(:health_status).returns(:healthy, :unavailable, :unknown)

    with_env_overrides("EXCHANGE_RATE_PROVIDER" => "yahoo_finance") do
      with_self_hosting do
        get settings_hosting_url
        assert_includes response.body, "Yahoo Finance is active and working."
        assert_select "div[class~=?]", "bg-success"

        get settings_hosting_url
        assert_includes response.body, "Yahoo Finance is currently unavailable."
        assert_includes response.body, "Could not verify Yahoo Finance."
        assert_includes response.body, "Check your internet connection and try again later."
        assert_not_includes response.body, "firewall"
        assert_select "div[class~=?]", "bg-destructive"

        get settings_hosting_url
        assert_includes response.body, "Yahoo Finance status is being checked."
        assert_not_includes response.body, "Could not verify Yahoo Finance."
        assert_not_includes response.body, "Yahoo Finance rate limit reached."
        assert_select "div[class~=?]", "bg-surface-inset"
      end
    end
  end

  test "can update settings when self hosting is enabled" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { twelve_data_api_key: "1234567890" } }

      assert_equal "1234567890", Setting.twelve_data_api_key
    end
  end

  test "can clear an encrypted api key by submitting a blank value" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { twelve_data_api_key: "1234567890" } }
      assert_equal "1234567890", Setting.twelve_data_api_key

      patch settings_hosting_url, params: { setting: { twelve_data_api_key: "" } }
      assert_nil Setting.twelve_data_api_key
    end
  end

  test "submitting the masked placeholder leaves an encrypted api key unchanged" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { twelve_data_api_key: "1234567890" } }

      patch settings_hosting_url, params: { setting: { twelve_data_api_key: "********" } }
      assert_equal "1234567890", Setting.twelve_data_api_key
    end
  end

  test "can update onboarding state when self hosting is enabled" do
    sign_in users(:sure_support_staff)

    with_self_hosting do
      patch settings_hosting_url, params: { setting: { onboarding_state: "invite_only" } }

      assert_equal "invite_only", Setting.onboarding_state
      assert Setting.require_invite_for_signup

      patch settings_hosting_url, params: { setting: { onboarding_state: "closed" } }

      assert_equal "closed", Setting.onboarding_state
      refute Setting.require_invite_for_signup
    end
  end

  test "can update openai access token when self hosting is enabled" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { openai_access_token: "token" } }

      assert_equal "token", Setting.openai_access_token
    end
  end

  # Regression: issue #2465 symptom for the OpenAI token. Blanking the field
  # (the form auto-submits on blur) must clear the stored value, not silently
  # keep the old one.
  test "can clear openai access token by submitting a blank value" do
    with_self_hosting do
      Setting.openai_access_token = "previous-token"

      patch settings_hosting_url, params: { setting: { openai_access_token: "" } }

      assert_nil Setting.openai_access_token
    end
  end

  test "ignores redacted openai token placeholder" do
    with_self_hosting do
      Setting.openai_access_token = "previous-token"

      patch settings_hosting_url, params: { setting: { openai_access_token: "********" } }

      assert_equal "previous-token", Setting.openai_access_token
    end
  end

  test "can update openai uri base and model together when self hosting is enabled" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { openai_uri_base: "https://api.example.com/v1", openai_model: "gpt-4" } }

      assert_equal "https://api.example.com/v1", Setting.openai_uri_base
      assert_equal "gpt-4", Setting.openai_model
    end
  end

  test "cannot update openai uri base without model when self hosting is enabled" do
    with_self_hosting do
      Setting.openai_model = ""

      patch settings_hosting_url, params: { setting: { openai_uri_base: "https://api.example.com/v1" } }

      assert_response :unprocessable_entity
      assert_match(/OpenAI model is required/, flash[:alert])
      assert Setting.openai_uri_base.blank?, "Expected openai_uri_base to remain blank after failed validation"
    end
  end

  # Regression: issue #1824. The OpenAI form auto-submits on blur, so entering
  # the URI base before the model fires a partial submit that fails validation.
  # The re-rendered form must show the user's submitted URI base — not the
  # still-blank saved value — so they can finish typing the model.
  test "preserves submitted openai uri base in form when validation fails" do
    with_self_hosting do
      Setting.openai_uri_base = nil
      Setting.openai_model = ""

      patch settings_hosting_url, params: { setting: { openai_uri_base: "https://api.example.com/v1" } }

      assert_response :unprocessable_entity
      assert_select "input[name=?]", "setting[openai_uri_base]" do |inputs|
        assert_equal "https://api.example.com/v1", inputs.first["value"]
      end
    end
  ensure
    Setting.openai_uri_base = nil
    Setting.openai_model = nil
  end

  # PR #1862 review (jjmata): symmetric coverage for the model field. When the
  # user changes the URI base and clears the model in the same auto-submit, the
  # cross-field validation fails — the re-rendered model input must reflect the
  # user's submitted (cleared) value, not silently revert to the saved model.
  test "preserves submitted openai model in form when validation fails" do
    with_self_hosting do
      Setting.openai_uri_base = "https://saved.example.com/v1"
      Setting.openai_model = "saved-model"

      patch settings_hosting_url, params: { setting: {
        openai_uri_base: "https://new.example.com/v1",
        openai_model: ""
      } }

      assert_response :unprocessable_entity
      assert_select "input[name=?]", "setting[openai_uri_base]" do |inputs|
        assert_equal "https://new.example.com/v1", inputs.first["value"]
      end
      assert_select "input[name=?]", "setting[openai_model]" do |inputs|
        assert_not_equal "saved-model", inputs.first["value"].to_s,
          "model field must reflect the submitted (cleared) value, not the saved model"
      end
    end
  ensure
    Setting.openai_uri_base = nil
    Setting.openai_model = nil
  end

  test "can update openai model alone when self hosting is enabled" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { openai_model: "gpt-4" } }

      assert_equal "gpt-4", Setting.openai_model
    end
  end

  test "cannot clear openai model when custom uri base is set" do
    with_self_hosting do
      Setting.openai_uri_base = "https://api.example.com/v1"
      Setting.openai_model = "gpt-4"

      patch settings_hosting_url, params: { setting: { openai_model: "" } }

      assert_response :unprocessable_entity
      assert_match(/OpenAI model is required/, flash[:alert])
      assert_equal "gpt-4", Setting.openai_model
    end
  end

  test "accepts valid llm budget overrides and blanks clear them" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: {
        llm_max_items_per_call: "40",
        openai_request_timeout: "180"
      } }

      assert_redirected_to settings_hosting_url
      assert_equal 40, Setting.llm_max_items_per_call
      assert_equal 180, Setting.openai_request_timeout

      patch settings_hosting_url, params: { setting: {
        llm_max_items_per_call: "",
        openai_request_timeout: ""
      } }
      assert_nil Setting.llm_max_items_per_call
      assert_nil Setting.openai_request_timeout
    end
  ensure
    Setting.llm_max_items_per_call = nil
    Setting.openai_request_timeout = nil
  end

  test "saves how long cached pages are kept, and a blank goes back to the default" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { page_cache_days: "30" } }

      assert_redirected_to settings_hosting_url
      assert_equal 30, Setting.page_cache_days
      assert_equal 30.days, Setting.page_cache_ttl

      patch settings_hosting_url, params: { setting: { page_cache_days: "" } }

      assert_nil Setting.page_cache_days
      assert_equal Setting::PAGE_CACHE_DAYS_DEFAULT.days, Setting.page_cache_ttl
    end
  end

  test "saves the page cache's size limit and rebuild cooldown" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { page_cache_max_mb: "250", page_cache_cooldown_minutes: "0" } }

      assert_redirected_to settings_hosting_url
      assert_equal 250.megabytes, PageCache.max_bytes
      assert_equal 0.minutes, Setting.page_cache_cooldown

      patch settings_hosting_url, params: { setting: { page_cache_max_mb: "", page_cache_cooldown_minutes: "" } }

      assert_equal Setting::PAGE_CACHE_MAX_MB_DEFAULT.megabytes, PageCache.max_bytes
      assert_equal Setting::PAGE_CACHE_COOLDOWN_MINUTES_DEFAULT.minutes, Setting.page_cache_cooldown
    end
  end

  test "an environment value the cache ignores doesn't lock its setting" do
    with_self_hosting do
      with_env_overrides("PAGE_CACHE_MAX_MB" => "0") do
        get settings_hosting_url
        assert_select "input[name='setting[page_cache_max_mb]'][disabled]", count: 0

        patch settings_hosting_url, params: { setting: { page_cache_max_mb: "250" } }
        assert_equal 250, Setting.page_cache_max_mb
      end
    end
  end

  test "a valid environment value locks its setting" do
    with_self_hosting do
      with_env_overrides("PAGE_CACHE_MAX_MB" => "300") do
        get settings_hosting_url
        assert_select "input[name='setting[page_cache_max_mb]'][disabled]"

        patch settings_hosting_url, params: { setting: { page_cache_max_mb: "250" } }
        assert_not_equal 250, Setting.page_cache_max_mb
        assert_equal 300.megabytes, PageCache.max_bytes
      end
    end
  end

  test "rejects a cache size or cooldown out of range" do
    with_self_hosting do
      { page_cache_max_mb: %w[0 100001], page_cache_cooldown_minutes: %w[-1 10081] }.each do |key, values|
        values.each do |value|
          patch settings_hosting_url, params: { setting: { key => value } }

          assert_response :unprocessable_entity
          assert_nil Setting.public_send(key)
        end
      end
    end
  end

  test "rejects a cache length outside 1 to 365 days" do
    with_self_hosting do
      %w[0 366 soon].each do |value|
        patch settings_hosting_url, params: { setting: { page_cache_days: value } }

        assert_response :unprocessable_entity
        assert_equal I18n.t("settings.hostings.update.invalid_page_cache_days", minimum: 1, maximum: 365), flash[:alert]
        assert_nil Setting.page_cache_days
      end
    end
  end

  test "rejects llm budget below field minimum" do
    with_self_hosting do
      patch settings_hosting_url, params: { setting: { llm_max_items_per_call: "not-a-number" } }

      assert_response :unprocessable_entity
      assert_equal "Transactions per request (Optional) must be a whole number ≥ 1.", flash[:alert]
      assert_nil Setting.llm_max_items_per_call

      patch settings_hosting_url, params: { setting: { openai_request_timeout: "0" } }

      assert_response :unprocessable_entity
      assert_match(/must be a whole number/, flash[:alert])
      assert_nil Setting.openai_request_timeout
    end
  ensure
    Setting.llm_max_items_per_call = nil
    Setting.openai_request_timeout = nil
  end

  test "shows environment backed OpenAI request timeout when field is disabled" do
    with_self_hosting do
      Setting.openai_request_timeout = 180

      with_env_overrides("OPENAI_REQUEST_TIMEOUT" => "300") do
        get settings_hosting_url

        assert_response :success
        assert_select "input[name='setting[openai_request_timeout]'][value='300'][disabled='disabled']"
      end
    end
  ensure
    Setting.openai_request_timeout = nil
  end

  ENV_LOCKED_AI_FIELDS = {
    "input[name='setting[openai_uri_base]']" => [ "OPENAI_URI_BASE", :openai_uri_base, "http://stored.example", "http://env.example/v1" ],
    "input[name='setting[openai_model]']" => [ "OPENAI_MODEL", :openai_model, "stored-model", "env-model" ],
    "input[name='setting[llm_max_items_per_call]']" => [ "LLM_MAX_ITEMS_PER_CALL", :llm_max_items_per_call, 10, "40" ]
  }.freeze

  test "env-locked AI fields show the environment value, not the stored setting" do
    with_self_hosting do
      ENV_LOCKED_AI_FIELDS.each_value { |_env, key, stored, _value| Setting.public_send("#{key}=", stored) }
      Setting.openai_json_mode = "none"

      env = ENV_LOCKED_AI_FIELDS.values.to_h { |name, _key, _stored, value| [ name, value ] }
      with_env_overrides(env.merge("LLM_JSON_MODE" => "strict")) do
        get settings_hosting_url
      end

      assert_response :success
      ENV_LOCKED_AI_FIELDS.each do |selector, (_env, _key, stored, value)|
        assert_select "#{selector}[disabled='disabled'][value='#{value}']", 1, "#{selector} should show #{value}"
        assert_select "#{selector}[value='#{stored}']", 0, "#{selector} should not show the stored #{stored}"
      end
      assert_select "select[name='setting[openai_json_mode]'][disabled='disabled'] option[selected][value='strict']"
      assert_select "select[name='setting[openai_json_mode]'] option[selected][value='none']", 0
    end
  ensure
    %i[openai_uri_base openai_model llm_max_items_per_call openai_json_mode].each { |key| Setting.public_send("#{key}=", nil) }
  end

  test "an env value the runtime ignores locks the field but shows the value in use" do
    with_self_hosting do
      Setting.llm_max_items_per_call = 10
      Setting.openai_json_mode = "none"

      with_env_overrides("LLM_MAX_ITEMS_PER_CALL" => "0", "LLM_JSON_MODE" => "bogus") do
        get settings_hosting_url
      end

      assert_response :success
      assert_select "input[name='setting[llm_max_items_per_call]'][disabled='disabled'][value='10']"
      assert_select "select[name='setting[openai_json_mode]'][disabled='disabled'] option[selected][value='none']"
    end
  ensure
    %i[llm_max_items_per_call openai_json_mode].each { |key| Setting.public_send("#{key}=", nil) }
  end

  test "without env values, or with blank ones, AI fields stay editable and show the stored setting" do
    with_self_hosting do
      ENV_LOCKED_AI_FIELDS.each_value { |_env, key, stored, _value| Setting.public_send("#{key}=", stored) }

      [ nil, "" ].each do |blank|
        env = ENV_LOCKED_AI_FIELDS.values.to_h { |name, *| [ name, blank ] }
        with_env_overrides(env.merge("LLM_JSON_MODE" => blank)) do
          get settings_hosting_url
        end

        assert_response :success
        ENV_LOCKED_AI_FIELDS.each do |selector, (_env, _key, stored, _value)|
          assert_select "#{selector}[value='#{stored}']:not([disabled])", 1, "#{selector} should show the stored #{stored} (env #{blank.inspect})"
        end
      end
    end
  ensure
    %i[openai_uri_base openai_model llm_max_items_per_call].each { |key| Setting.public_send("#{key}=", nil) }
  end

  test "can clear data only when admin" do
    with_self_hosting do
      sign_in users(:family_member)

      assert_no_enqueued_jobs do
        delete clear_cache_settings_hosting_url
      end

      assert_redirected_to settings_hosting_url
      assert_equal I18n.t("settings.hostings.not_authorized"), flash[:alert]
    end
  end

  # --- Securities provider toggle ---

  # --- T-Invest visibility (issue #3089) ---

  # The cron job lives under one global key in the shared Redis, so these
  # tests stub Sidekiq::Cron instead: parallel workers creating and deleting
  # the real job made them fail at random.
  test "can update market data sync settings when self hosting is enabled" do
    with_self_hosting do
      Sidekiq::Cron::Job.expects(:create)
        .with(has_entries(name: MarketDataScheduler::JOB_NAME, class: "ImportMarketDataJob", cron: regexp_matches(/\A30 18 /)))
        .returns(OpenStruct.new(valid?: true))

      patch settings_hosting_url, params: { setting: { market_data_sync_enabled: "1", market_data_sync_time: "18:30" } }

      assert_redirected_to settings_hosting_url
      assert Setting.market_data_sync_enabled
      assert_equal "18:30", Setting.market_data_sync_time
    end
  end

  test "disabling market data sync removes its cron job" do
    with_self_hosting do
      Sidekiq::Cron::Job.expects(:create)
        .with(has_entries(name: MarketDataScheduler::JOB_NAME))
        .returns(OpenStruct.new(valid?: true))
      patch settings_hosting_url, params: { setting: { market_data_sync_enabled: "1" } }

      job = mock("cron job")
      job.expects(:destroy)
      Sidekiq::Cron::Job.expects(:find).with(MarketDataScheduler::JOB_NAME).returns(job)
      patch settings_hosting_url, params: { setting: { market_data_sync_enabled: "0" } }
    end
  end

  test "rejects an invalid market data sync time" do
    with_self_hosting do
      original_time = Setting.market_data_sync_time

      patch settings_hosting_url, params: { setting: { market_data_sync_time: "not-a-time" } }

      assert_redirected_to settings_hosting_path
      assert_equal original_time, Setting.market_data_sync_time
    end
  end

  test "still applies market_data_sync_enabled when market_data_sync_time in the same request is invalid" do
    with_self_hosting do
      Setting.market_data_sync_enabled = false
      Sidekiq::Cron::Job.stubs(:create).returns(OpenStruct.new(valid?: true))

      patch settings_hosting_url, params: { setting: { market_data_sync_enabled: "1", market_data_sync_time: "not-a-time" } }

      assert_redirected_to settings_hosting_path
      assert Setting.market_data_sync_enabled, "enabled flag from the same submission should not be dropped by the invalid time"
    end
  end

  test "logs a failed market data schedule sync to the debug log" do
    with_self_hosting do
      MarketDataScheduler.stubs(:sync!).raises(StandardError, "cron create failed")

      assert_difference -> { DebugLogEntry.where(category: "market_data_schedule").count }, 1 do
        patch settings_hosting_url, params: { setting: { market_data_sync_enabled: "1" } }
      end

      assert_redirected_to settings_hosting_url
      entry = DebugLogEntry.where(category: "market_data_schedule").last
      assert_equal "Settings::HostingsController", entry.source
      assert_equal users(:family_admin), entry.user
      assert_equal "cron create failed", entry.metadata["exception_message"]
    end
  end

  private
    def enable_preview_features!
      @user = users(:family_admin)
      @user.update!(preferences: (@user.preferences || {}).merge("preview_features_enabled" => true))
    end
end
