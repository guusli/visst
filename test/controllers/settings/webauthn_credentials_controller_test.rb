require "test_helper"
require "webauthn/fake_client"

class Settings::WebauthnCredentialsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:family_admin)
    @user.webauthn_credentials.destroy_all
    sign_in @user
    @client = WebAuthn::FakeClient.new("http://www.example.com")
  end

  test "asks for a discoverable credential so it can be used for passwordless sign-in" do
    options = registration_options

    assert_equal "required", options.dig("authenticatorSelection", "residentKey")
    assert_equal "required", options.dig("authenticatorSelection", "userVerification")
  end

  test "creates a credential from a verified registration challenge" do
    options = registration_options
    credential = @client.create(challenge: options.fetch("challenge"), rp_id: "www.example.com", user_verified: true)

    assert_difference -> { @user.webauthn_credentials.count }, 1 do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "MacBook Touch ID", password: user_password_test },
        credential: credential
      }, as: :json
    end

    assert_response :success
    assert_equal settings_security_path, JSON.parse(response.body).fetch("redirect_url")

    stored_credential = @user.webauthn_credentials.reload.last
    assert_equal "MacBook Touch ID", stored_credential.nickname
    assert_equal credential.fetch("id"), stored_credential.credential_id
    assert_includes stored_credential.transports, "internal"
    assert @user.reload.webauthn_id.present?
  end

  test "creating a credential writes an audit log entry" do
    options = registration_options
    credential = @client.create(challenge: options.fetch("challenge"), rp_id: "www.example.com", user_verified: true)

    assert_difference "SecurityAuditLog.count", 1 do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "MacBook Touch ID", password: user_password_test },
        credential: credential
      }, as: :json
    end

    log = SecurityAuditLog.last
    stored_credential = @user.webauthn_credentials.reload.last
    assert_equal "webauthn_credential_added", log.event_type
    assert_equal stored_credential.id, log.metadata["credential_id"]
    assert_equal "MacBook Touch ID", log.metadata["nickname"]
  end

  test "does not persist the credential when the audit log write fails" do
    options = registration_options
    credential = @client.create(challenge: options.fetch("challenge"), rp_id: "www.example.com", user_verified: true)
    SecurityAuditLog.stubs(:log_webauthn_credential_added!).raises(ActiveRecord::RecordInvalid.new(SecurityAuditLog.new))

    assert_no_difference -> { @user.webauthn_credentials.count } do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "MacBook Touch ID", password: user_password_test },
        credential: credential
      }, as: :json
    end

    assert_response :unprocessable_entity
  end

  test "still destroys the credential when the audit log write fails" do
    # Log-and-continue, not transactional: a failed audit write must not
    # block removing a security key the user believes is compromised.
    credential = @user.webauthn_credentials.create!(
      nickname: "YubiKey",
      credential_id: "credential-audit-fail",
      public_key: "public-key"
    )
    SecurityAuditLog.stubs(:log_webauthn_credential_removed!).raises(ActiveRecord::RecordInvalid.new(SecurityAuditLog.new))

    assert_difference -> { @user.webauthn_credentials.count }, -1 do
      delete settings_webauthn_credential_path(credential)
    end

    assert_redirected_to settings_security_path
    assert_not SecurityAuditLog.exists?(user: @user, event_type: "webauthn_credential_removed")
  end

  test "a rejected registration does not write an audit log" do
    registration_options

    assert_no_difference "SecurityAuditLog.count" do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "Malformed" },
        credential: []
      }, as: :json
    end
  end

  test "registering a credential requires the account password" do
    [ nil, "", "wrong-password" ].each do |password|
      options = registration_options
      credential = @client.create(challenge: options.fetch("challenge"), rp_id: "www.example.com", user_verified: true)

      assert_no_difference -> { @user.webauthn_credentials.count } do
        register(credential, password: password)
      end

      assert_response :unprocessable_entity
      assert_equal I18n.t("webauthn_credentials.invalid_password"), JSON.parse(response.body).fetch("error")
    end
  end

  test "options refuse a missing or wrong password before the browser creates a passkey" do
    [ nil, "", "wrong-password" ].each do |password|
      post options_settings_webauthn_credentials_path, params: { webauthn_credential: { password: password } }, as: :json

      assert_response :unprocessable_entity
      assert_equal I18n.t("webauthn_credentials.invalid_password"), JSON.parse(response.body).fetch("error")
      assert_nil session[:webauthn_registration_challenge]
    end
  end

  test "password attempts are rate limited per user" do
    registration_options
    Settings::WebauthnCredentialsController.cache_store.stubs(:increment).returns(11)

    register({ id: "x", response: {} }, password: "wrong-password")

    assert_response :too_many_requests
    assert_equal I18n.t("webauthn_credentials.rate_limited"), JSON.parse(response.body).fetch("error")
  end

  test "guessing passwords through options alone is limited to 10 a minute" do
    # The test cache is a null store, so hand out the counts a real store
    # would return for the options counter, which create does not share.
    Settings::WebauthnCredentialsController.cache_store.stubs(:increment)
      .with { |key, *| key.include?("password-check") && key.exclude?("password-confirm") }
      .returns(*1..11)

    10.times do
      post options_settings_webauthn_credentials_path, params: { webauthn_credential: { password: "wrong-password" } }, as: :json
      assert_response :unprocessable_entity
    end

    post options_settings_webauthn_credentials_path, params: { webauthn_credential: { password: "wrong-password" } }, as: :json

    assert_response :too_many_requests
    assert_equal I18n.t("webauthn_credentials.rate_limited"), JSON.parse(response.body).fetch("error")
  end

  test "uses configured relying party id and allowed origin" do
    with_webauthn_config(rp_id: "example.test", allowed_origins: [ "https://app.example.test" ]) do
      client = WebAuthn::FakeClient.new("https://app.example.test")
      options = registration_options

      assert_equal "example.test", options.dig("rp", "id")

      credential = client.create(challenge: options.fetch("challenge"), rp_id: "example.test", user_verified: true)

      assert_difference -> { @user.webauthn_credentials.count }, 1 do
        post settings_webauthn_credentials_path, params: {
          webauthn_credential: { nickname: "Configured origin key", password: user_password_test },
          credential: credential
        }, as: :json
      end

      assert_response :success
    end
  end

  test "rejects a credential when registration challenge has already been used" do
    options = registration_options
    credential = @client.create(challenge: options.fetch("challenge"), rp_id: "www.example.com", user_verified: true)

    post settings_webauthn_credentials_path, params: {
      webauthn_credential: { nickname: "MacBook Touch ID", password: user_password_test },
      credential: credential
    }, as: :json
    assert_response :success

    assert_no_difference -> { @user.webauthn_credentials.count } do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "Replay", password: user_password_test },
        credential: credential
      }, as: :json
    end

    assert_response :unprocessable_entity
  end

  test "rejects malformed credential payloads" do
    registration_options

    assert_no_difference -> { @user.webauthn_credentials.count } do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "Malformed", password: user_password_test },
        credential: []
      }, as: :json
    end

    assert_response :unprocessable_entity
    assert_equal I18n.t("webauthn_credentials.failure"), JSON.parse(response.body).fetch("error")
  end

  test "rejects database-level duplicate credential races" do
    registration_options
    @user.webauthn_credentials.create!(
      nickname: "Existing security key",
      credential_id: "duplicate-credential-id",
      public_key: "public-key"
    )

    verified_credential = Struct.new(:id, :public_key, :sign_count).new("duplicate-credential-id", "new-public-key", 0)
    relying_party = mock("webauthn_relying_party")
    relying_party.expects(:verify_registration).returns(verified_credential)
    Settings::WebauthnCredentialsController.any_instance.stubs(:webauthn_relying_party).returns(relying_party)

    assert_no_difference -> { @user.webauthn_credentials.count } do
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "Duplicate security key", password: user_password_test },
        credential: { id: "duplicate-credential-id", response: {} }
      }, as: :json
    end

    assert_response :unprocessable_entity
    assert_equal I18n.t("webauthn_credentials.failure"), JSON.parse(response.body).fetch("error")
  end

  test "uses localized default credential nickname" do
    options = registration_options
    credential = @client.create(challenge: options.fetch("challenge"), rp_id: "www.example.com", user_verified: true)

    post settings_webauthn_credentials_path, params: {
      webauthn_credential: { nickname: "", password: user_password_test },
      credential: credential
    }, as: :json

    assert_response :success
    assert_equal I18n.t("webauthn_credentials.default_name"), @user.webauthn_credentials.reload.last.nickname
  end

  test "a passkey needs no other setup than the password" do
    post options_settings_webauthn_credentials_path, params: { webauthn_credential: { password: user_password_test } }, as: :json

    assert_response :success
    assert_equal session[:webauthn_registration_challenge], JSON.parse(response.body).fetch("challenge")
  end

  test "destroys a credential owned by the current user" do
    credential = @user.webauthn_credentials.create!(
      nickname: "YubiKey",
      credential_id: "credential-to-delete",
      public_key: "public-key"
    )

    assert_difference -> { @user.webauthn_credentials.count }, -1 do
      delete settings_webauthn_credential_path(credential)
    end

    assert_redirected_to settings_security_path

    log = SecurityAuditLog.where(user: @user, event_type: "webauthn_credential_removed").last
    assert_equal credential.id, log.metadata["credential_id"]
    assert_equal "YubiKey", log.metadata["nickname"]
  end

  private
    def registration_options
      post options_settings_webauthn_credentials_path, params: { webauthn_credential: { password: user_password_test } }, as: :json
      assert_response :success
      JSON.parse(response.body)
    end

    def register(credential, password:)
      post settings_webauthn_credentials_path, params: {
        webauthn_credential: { nickname: "Attempt", password: password },
        credential: credential
      }, as: :json
    end

    def with_webauthn_config(rp_id:, allowed_origins:)
      config = Rails.application.config.x.webauthn
      previous_rp_id = config.rp_id
      previous_allowed_origins = config.allowed_origins
      config.rp_id = rp_id
      config.allowed_origins = allowed_origins

      yield
    ensure
      config.rp_id = previous_rp_id
      config.allowed_origins = previous_allowed_origins
    end
end
