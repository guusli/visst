require "application_system_test_case"

class Settings::ProvidersTest < ApplicationSystemTestCase
  setup do
    login_as users(:family_admin)
    @connection = enable_banking_items(:one)
  end

  test "Enable Banking credentials can be saved and lead to the bank connection step" do
    @connection.destroy!
    visit settings_providers_path

    select "Sweden", from: "enable_banking_item[country_code]"
    fill_in "enable_banking_item[application_id]", with: "my-application"
    fill_in "enable_banking_item[client_certificate]", with: OpenSSL::PKey::RSA.new(2048).to_pem
    click_button I18n.t("settings.providers.enable_banking_panel.save_and_connect")

    assert_button I18n.t("settings.providers.enable_banking_panel.update_connection")
    assert_equal "my-application", users(:family_admin).family.enable_banking_items.sole.application_id
  end

  test "a connected bank shows on the page" do
    visit settings_providers_path

    assert_text @connection.institution_display_name
  end
end
