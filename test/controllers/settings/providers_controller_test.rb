require "test_helper"

class Settings::ProvidersControllerTest < ActionDispatch::IntegrationTest
  setup do
    sign_in users(:family_admin)
  end

  test "shows the Enable Banking panel" do
    item = create_enable_banking_item

    get settings_providers_url

    assert_response :success
    assert_includes response.body, I18n.t("settings.providers.enable_banking.title")
    assert_includes response.body, enable_banking_item_path(item)
  end

  test "does not render the stored certificate" do
    item = create_enable_banking_item

    get settings_providers_url

    assert_not_includes response.body, item.client_certificate.lines.second.strip
  end

  test "does not show another family's connections" do
    item = create_enable_banking_item(family: families(:empty), application_id: "other-family-app")

    get settings_providers_url

    assert_response :success
    assert_not_includes response.body, enable_banking_item_path(item)
  end

  test "only admins can open bank sync settings" do
    sign_in users(:family_member)

    get settings_providers_url

    assert_redirected_to root_path
    assert_equal I18n.t("settings.providers.not_authorized"), flash[:alert]
  end

  test "warns a self-hoster without encryption keys" do
    Rails.configuration.stubs(:app_mode).returns("self_hosted".inquiry)
    ActiveRecordEncryptionConfig.stubs(:ready?).returns(false)

    get settings_providers_url

    assert_includes response.body, I18n.t("settings.providers.encryption_error.title")
  end

  test "warns when encryption keys are derived from a known compromised secret" do
    Rails.configuration.stubs(:app_mode).returns("self_hosted".inquiry)
    ActiveRecordEncryptionConfig.stubs(ready?: true, explicitly_configured?: false, using_known_compromised_secret_key_base?: true)

    get settings_providers_url

    assert_includes response.body, I18n.t("settings.securities.show.compromised_secret_warning.title")
  end

  test "no compromised secret warning with explicit encryption keys" do
    Rails.configuration.stubs(:app_mode).returns("self_hosted".inquiry)
    ActiveRecordEncryptionConfig.stubs(ready?: true, explicitly_configured?: true, using_known_compromised_secret_key_base?: true)

    get settings_providers_url

    assert_not_includes response.body, I18n.t("settings.securities.show.compromised_secret_warning.title")
  end
end
