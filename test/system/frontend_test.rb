require "application_system_test_case"

# The new frontend under /next. Needs its build: `npm run build` in frontend/.
class FrontendTest < ApplicationSystemTestCase
  include EntriesTestHelper

  setup do
    assert FrontendController::PAGE.exist?, "Build the frontend first: cd frontend && npm ci && npm run build"

    @user = users(:family_admin)
    @food = categories(:food_and_drink)
    @groceries = create_transaction(account: accounts(:depository), name: "Groceries", amount: 100, category: @food)
    @rent = create_transaction(account: accounts(:savings), name: "Rent", amount: 300)
    create_transaction(account: accounts(:depository), name: "Salary", amount: -900, category: categories(:income))
  end

  test "the dashboard shows both charts and leads to a category's transactions" do
    sign_in @user
    visit "/next"

    assert_selector "figure[aria-label='Cash flow by category'] a[aria-label^='#{@food.name}']"
    assert_text "Total outflows"
    take_screenshot if ENV["KEEP_SCREENSHOTS"]

    within("li", text: @food.name) { find("a").click }

    assert_current_path %r{/next/transactions\?category_ids=#{@food.id}}
    assert_text "Groceries"
    assert_no_text "Salary"
  end

  test "transactions can be filtered and the filters survive a reload" do
    sign_in @user
    visit "/next/transactions"
    assert_text "Salary"
    take_screenshot if ENV["KEEP_SCREENSHOTS"]

    find("summary", text: "Accounts").click
    check accounts(:savings).name
    assert_no_text "Salary"
    assert_text "Rent"

    refresh
    assert_text "Rent"
    assert_no_text "Salary"

    click_button "Clear filters"
    find("input[aria-label='Search']").set("sala")
    assert_no_text "Rent"
    assert_text "Salary"
  end

  test "a category change is saved" do
    sign_in @user
    visit "/next/transactions"

    find("select[aria-label='Category for Rent']", visible: :all).select(@food.name)

    within("li", text: "Rent") { assert_selector "span", text: @food.name }
    wait_until { @rent.transaction.reload.category == @food }
    assert_equal @food, @rent.transaction.category
  end

  test "a visitor without a session is sent to sign in" do
    visit "/next/transactions"

    assert_current_path new_session_path
  end
end
