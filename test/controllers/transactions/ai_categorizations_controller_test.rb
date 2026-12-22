require "test_helper"

class Transactions::AiCategorizationsControllerTest < ActionDispatch::IntegrationTest
  include EntriesTestHelper

  setup do
    sign_in @user = users(:family_admin)
    @family = @user.family
    @family.transactions.update_all(category_id: categories(:food_and_drink).id)
    @uncategorized = create_transaction(account: accounts(:depository), name: "ICA Maxi", amount: 250).transaction
    use_ai_routes
    @user.update!(ai_enabled: true)
  end

  test "queues the uncategorized transactions" do
    assert_difference "Ai::GenerationRun.count", 1 do
      post transactions_ai_categorization_url
    end

    assert_redirected_to transactions_path
    assert_equal I18n.t("transactions.ai_categorizations.create.queued", count: 1), flash[:notice]
    run = Ai::GenerationRun.order(:created_at).last
    assert_equal "categorize", run.feature
    assert_equal [ @uncategorized.id ], run.items.pluck(:item_id)
  end

  test "applies the categories AI answers" do
    category = categories(:food_and_drink)
    stub_ai(:categorize, returns: { categorizations: [ { transaction_id: @uncategorized.id, category_name: category.name } ] })

    perform_enqueued_jobs { post transactions_ai_categorization_url }

    assert_equal category, @uncategorized.reload.category
  end

  test "queues nothing when everything is categorized" do
    @uncategorized.update!(category: categories(:food_and_drink))

    assert_no_difference("Ai::GenerationRun.count") { post transactions_ai_categorization_url }

    assert_equal I18n.t("transactions.ai_categorizations.create.none"), flash[:notice]
  end

  test "leaves out accounts the member cannot annotate" do
    AccountShare.where(user: users(:family_member)).delete_all
    accounts(:depository).update!(owner: @user)
    sign_in users(:family_member)

    assert_no_difference("Ai::GenerationRun.count") { post transactions_ai_categorization_url }
  end

  test "asks for categories first" do
    Family.any_instance.stubs(:categories).returns(Category.none)

    assert_no_difference("Ai::GenerationRun.count") { post transactions_ai_categorization_url }

    assert_equal I18n.t("transactions.ai_categorizations.create.no_categories"), flash[:alert]
  end

  test "sends nothing without the family's consent, and offers to turn AI on" do
    @family.users.update_all(ai_enabled: false)

    assert_no_difference("Ai::GenerationRun.count") { post transactions_ai_categorization_url }
    assert flash[:alert].present?

    get transactions_url
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 0
    assert_select "form[action=?] input[name='user[ai_enabled]'][value=true]", user_path(@user)
  end

  test "the transactions page offers it while transactions are uncategorized" do
    get transactions_url
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 1

    @uncategorized.update!(category: categories(:food_and_drink))
    get transactions_url
    assert_select "form[action=?]", transactions_ai_categorization_path, count: 0
  end
end
