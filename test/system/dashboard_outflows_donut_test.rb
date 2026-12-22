require "application_system_test_case"

class DashboardOutflowsDonutTest < ApplicationSystemTestCase
  include EntriesTestHelper

  setup do
    @user = users(:family_admin)
    @food = categories(:food_and_drink)
    @rent = @user.family.categories.create!(name: "Rent", color: "#123456")
    account = @user.family.accounts.first
    create_transaction(account: account, name: "Groceries", amount: 100, category: @food)
    create_transaction(account: account, name: "Rent", amount: 300, category: @rent)
  end

  test "hovering a segment shows its category in the middle and greys out the rest" do
    sign_in @user

    within "section[data-section-key='outflows_donut']" do
      assert_selector "path.visible-path", count: 2, visible: :all
      assert_no_selector "#segment_#{@food.id}"

      # A path's center lies inside the ring, not on it, so the event is dispatched.
      find("path.hover-path[data-segment-id='#{@food.id}']", visible: :all)
        .execute_script("this.dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))")

      assert_selector "#segment_#{@food.id}", text: @food.name
      assert_selector "path.visible-path[data-segment-id='#{@rent.id}'][fill='var(--budget-unallocated-fill)']", visible: :all
      assert_no_selector "path.visible-path[data-segment-id='#{@food.id}'][fill='var(--budget-unallocated-fill)']", visible: :all
    end
  end
end
