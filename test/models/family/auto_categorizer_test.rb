require "test_helper"

class Family::AutoCategorizerTest < ActiveSupport::TestCase
  include EntriesTestHelper

  setup do
    @family = families(:dylan_family)
    @account = accounts(:depository)
    @groceries = @family.categories.create!(name: "Groceries & Food")
  end

  test "sets and locks the categories the model picked" do
    known = create_transaction(account: @account, name: "ICA Kvantum").transaction
    unsure = create_transaction(account: @account, name: "Card terminal").transaction
    answers known => @groceries.name, unsure => nil

    assert_equal 1, categorize(known, unsure)

    assert_equal @groceries, known.reload.category
    assert known.locked?(:category_id)
    assert known.data_enrichments.exists?(source: "ai", attribute_name: "category_id")
    assert_nil unsure.reload.category
    assert_not unsure.locked?(:category_id)
  end

  test "sends the categories and what is known about each transaction" do
    transaction = create_transaction(account: @account, name: "ICA Kvantum", amount: 125, notes: "Weekly shop").transaction
    input = nil
    provider = stub_provider
    provider.expects(:complete_json).with { |args| input = JSON.parse(args[:input]) }.returns("categorizations" => [])

    categorize(transaction)

    assert_includes input["categories"], { "name" => @groceries.name }
    assert_equal [ { "transaction_id" => transaction.id, "amount" => "125.0", "currency" => "USD", "type" => "expense",
                     "description" => "ICA Kvantum Weekly shop" } ], input["transactions"]
  end

  test "accepts a category name with other case and punctuation" do
    transaction = create_transaction(account: @account, name: "ICA").transaction
    answers transaction => "groceries and food"

    categorize(transaction)

    assert_equal @groceries, transaction.reload.category
  end

  test "ignores categories and transactions the family doesn't have" do
    transaction = create_transaction(account: @account, name: "ICA").transaction
    stub_provider.stubs(:complete_json).returns("categorizations" => [
      { "transaction_id" => transaction.id, "category_name" => "Made up" },
      { "transaction_id" => SecureRandom.uuid, "category_name" => @groceries.name },
      "nonsense"
    ])

    assert_equal 0, categorize(transaction)
    assert_nil transaction.reload.category
  end

  test "never asks about categorized, locked, excluded or transfer transactions" do
    categorized = create_transaction(account: @account, name: "A", category: @groceries).transaction
    locked = create_transaction(account: @account, name: "B").transaction
    locked.lock_attr!(:category_id)
    excluded = create_transaction(account: @account, name: "C").transaction
    excluded.entry.update!(excluded: true)
    transfer = create_transaction(account: @account, name: "D", kind: "funds_movement").transaction
    Provider::Openai.expects(:from_settings).never

    assert_equal 0, categorize(categorized, locked, excluded, transfer)
  end

  test "keeps a category the user picks while the model is answering" do
    transaction = create_transaction(account: @account, name: "ICA").transaction
    chosen = @family.categories.create!(name: "Dinner party")
    stub_provider.stubs(:complete_json).with { |*| Transaction.find(transaction.id).update!(category: chosen) }
                 .returns("categorizations" => [ { "transaction_id" => transaction.id, "category_name" => @groceries.name } ])

    assert_equal 0, categorize(transaction)
    assert_equal chosen, transaction.reload.category
  end

  private
    def categorize(*transactions)
      Family::AutoCategorizer.new(@family, transaction_ids: transactions.map(&:id)).auto_categorize
    end

    def stub_provider
      stub(model: "test").tap { |provider| Provider::Openai.stubs(:from_settings).returns(provider) }
    end

    def answers(categories)
      stub_provider.stubs(:complete_json).returns(
        "categorizations" => categories.map { |transaction, name| { "transaction_id" => transaction.id, "category_name" => name } }
      )
    end
end
