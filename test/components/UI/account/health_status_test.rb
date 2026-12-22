require "test_helper"

class UI::Account::HealthStatusTest < ViewComponent::TestCase
  setup do
    @account = accounts(:savings)
    Current.session = sessions(:one)
  end

  teardown { Current.session = nil }

  test "renders nothing for a healthy account" do
    render_inline(UI::Account::HealthStatus.new(account: @account))

    assert_no_selector "[data-testid='account-health-status']"
  end
end
