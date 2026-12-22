# frozen_string_literal: true

require "test_helper"

class SettingsHelperTest < ActionView::TestCase
  test "provider_summary for enable_banking asks for re-consent when the bank rejected an unexpired session" do
    @enable_banking_items = [ EnableBankingItem.new(session_id: "session", session_expires_at: 30.days.from_now, status: :requires_update) ]

    summary = provider_summary("enable_banking")

    assert_equal :warn, summary[:status]
    assert_equal I18n.t("settings.providers.meta.reconsent_required"), summary[:meta]
  end

  test "provider_summary is off for a provider whose panel is not declared" do
    assert_equal({ status: :off }, provider_summary("unknown"))
  end
end
