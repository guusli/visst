require "test_helper"

class Settings::PreferencesControllerTest < ActionDispatch::IntegrationTest
  setup do
    sign_in users(:family_admin)
  end

  test "get" do
    get settings_preferences_url

    assert_response :success
  end

  test "shows the saved timezone instead of another city sharing its zone" do
    users(:family_admin).family.update!(timezone: "Europe/Moscow")

    get settings_preferences_url

    assert_response :success
    assert_select "input[type=hidden][name='user[family_attributes][timezone]'][value='Europe/Moscow']"
    assert_select "button#timezone_trigger", text: "(+03:00) Europe/Moscow"
    assert_select "[role=option][data-value='Europe/Moscow']", count: 1
    assert_select "[role=option][aria-selected=true][data-value='Europe/Moscow']", count: 1
  end

  test "the AI switch reflects and changes the user's choice" do
    users(:family_admin).update!(ai_enabled: false)
    get settings_preferences_url
    assert_select "input[type=checkbox][name='user[ai_enabled]']:not([checked])"

    patch user_url(users(:family_admin)), params: { user: { ai_enabled: "true", redirect_to: "preferences" } }
    get settings_preferences_url
    assert_select "input[type=checkbox][name='user[ai_enabled]'][checked]"
  end

  test "every user sees the synced balance updates toggle, off by default" do
    sign_in users(:family_member)
    get settings_preferences_url

    assert_response :success
    assert_select "input[type=checkbox][name='user[show_balance_updates]']:not([checked])"
    assert_match I18n.t("settings.preferences.show.show_balance_updates"), response.body
  end

  test "group moniker uses group currencies copy and hides legacy currency field" do
    users(:family_admin).family.update!(moniker: "Group")

    get settings_preferences_url

    assert_response :success
    assert_includes response.body, "Group Currencies"
    assert_includes response.body, "your group"
    assert_select "select[name='user[family_attributes][currency]']", count: 0
  end

  test "renders preview features toggle for non-admin users too" do
    sign_in users(:family_member)
    get settings_preferences_url

    assert_response :success
    assert_includes response.body, "Enable preview features"
  end

  test "update toggles preview_features_enabled on" do
    user = users(:family_admin)
    assert_not user.preview_features_enabled?

    patch settings_preferences_url, params: { user: { preview_features_enabled: "1" } }

    assert_redirected_to settings_preferences_url
    assert user.reload.preview_features_enabled?
  end

  test "update toggles preview_features_enabled off" do
    user = users(:family_admin)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true))
    assert user.preview_features_enabled?

    patch settings_preferences_url, params: { user: { preview_features_enabled: "0" } }

    assert_redirected_to settings_preferences_url
    assert_not user.reload.preview_features_enabled?
  end

  test "hides the sharing card when personal_budgets is on but preview features are off" do
    user = users(:family_admin)
    user.family.update!(personal_budgets: true)
    assert_not user.preview_features_enabled?

    get settings_preferences_url

    assert_response :success
    assert_not_includes response.body, I18n.t("settings.preferences.show.household_budget_enabled")
    assert_not_includes response.body, I18n.t("settings.preferences.show.budget_sharing_title")
  end

  test "admins with preview access see the manual reconciliation toggle" do
    user = users(:family_admin)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true))

    get settings_preferences_url

    assert_response :success
    assert_select "input[name='user[family_attributes][manual_reconciliation]']"
    assert_match I18n.t("settings.preferences.show.manual_reconciliation"), response.body
  end

  test "hides the manual reconciliation toggle without preview access" do
    get settings_preferences_url

    assert_response :success
    assert_select "input[name='user[family_attributes][manual_reconciliation]']", count: 0
  end

  test "members with preview access do not see the manual reconciliation toggle" do
    user = users(:family_member)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true))
    sign_in user

    get settings_preferences_url

    assert_response :success
    assert_select "input[name='user[family_attributes][manual_reconciliation]']", count: 0
  end
end
