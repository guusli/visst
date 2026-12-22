require "application_system_test_case"

class ReplaceUrlBackTest < ApplicationSystemTestCase
  setup do
    sign_in users(:family_admin)
  end

  test "Back to a page that dropped its auto-open param shows that page" do
    visit settings_providers_path(manage: 1)
    assert_selector "details[open]", text: "SnapTrade"
    assert_current_path settings_providers_path

    click_link "Preferences"
    assert_selector "h1", text: "Preferences"

    page.go_back

    assert_selector "h1", text: "Bank sync"
    assert_current_path settings_providers_path
  end
end
