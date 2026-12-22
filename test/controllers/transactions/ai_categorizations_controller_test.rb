require "test_helper"

class Transactions::AiCategorizationsControllerTest < ActionDispatch::IntegrationTest
  include EntriesTestHelper

  setup do
    sign_in @user = users(:family_admin)
    @family = @user.family
    @family.transactions.update_all(category_id: categories(:food_and_drink).id)
    @uncategorized = create_transaction(account: accounts(:depository), name: "ICA Maxi", amount: 250).transaction
    Provider::Openai.stubs(:configured?).returns(true)
    @user.update!(ai_enabled: true)
  end

  test "applies the categories AI answers" do
    category = categories(:food_and_drink)
    provider = stub(model: "test")
    provider.stubs(:complete_json).returns("categorizations" => [ { "transaction_id" => @uncategorized.id, "category_name" => category.name } ])
    Provider::Openai.stubs(:from_settings).returns(provider)

    perform_enqueued_jobs { post transactions_ai_categorization_url }

    assert_equal category, @uncategorized.reload.category
  end

  test "the transactions page offers to turn AI on while it is off" do
    @user.update!(ai_enabled: false)
    get transactions_url
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 0
    assert_select "form[action=?] input[name='user[ai_enabled]'][value=true]", user_path(@user)

    patch user_url(@user), params: { user: { ai_enabled: true, redirect_to: "back" } }, headers: { "HTTP_REFERER" => transactions_url }
    assert_redirected_to transactions_url
    follow_redirect!
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 1
  end

  test "the transactions page offers it while transactions are uncategorized" do
    get transactions_url
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 1

    @uncategorized.update!(category: categories(:food_and_drink))
    get transactions_url
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 0
  end
end
