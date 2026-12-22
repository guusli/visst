require "test_helper"

class TransferMatchesControllerTest < ActionDispatch::IntegrationTest
  include EntriesTestHelper

  setup do
    sign_in @user = users(:family_admin)
  end

  test "new preloads account logo dependencies for every select option" do
    outflow_entry = create_transaction(amount: 123.45, account: accounts(:depository))
    3.times do |i|
      account = @user.family.accounts.create!(name: "Logo account #{i}", currency: "USD", balance: 0, accountable: Depository.new, owner: @user)
      create_transaction(amount: -123.45, account: account)
    end
    option_account_ids = @user.family.accounts.where.not(id: outflow_entry.account_id).pluck(:id)

    # Batched IN (...) preloads are fine; a per-account lookup is the N+1.
    single_lookup_ids = []
    callback = lambda do |*, payload|
      next unless payload[:sql].match?(/FROM "(account_providers|active_storage_attachments)" WHERE .*"(account_id|record_id)" = \$1/)

      single_lookup_ids << payload[:binds].first.value
    end
    ActiveSupport::Notifications.subscribed(callback, "sql.active_record") do
      get new_transaction_transfer_match_path(outflow_entry)
    end

    assert_response :success
    assert_empty single_lookup_ids & option_account_ids
  end

  test "new shows the transaction being matched with its account logo" do
    Setting.stubs(:brand_fetch_client_id).returns("test-client")
    accounts(:credit_card).update!(institution_domain: "example-card.com")
    inflow = create_transaction(amount: -100, account: accounts(:credit_card))

    get new_transaction_transfer_match_path(inflow)

    assert_response :success
    assert_select "button[disabled][data-select-target=button] img[src*='example-card.com']"
    assert_select "select[name='transfer_match[entry_id]']", count: 0
  end

  test "destroy dismisses the transfer hint by rejecting its pairs" do
    outflow = create_transaction(amount: 500, account: accounts(:depository))
    inflow = create_transaction(amount: -500, account: accounts(:credit_card))

    assert_difference -> { RejectedTransfer.count } => 1 do
      delete transaction_transfer_match_path(outflow), as: :turbo_stream
    end

    assert_response :success
    assert_match %(<turbo-stream action="remove" target="#{ActionView::RecordIdentifier.dom_id(outflow.transaction, :transfer_hint)}">), response.body
    assert RejectedTransfer.exists?(inflow_transaction_id: inflow.entryable_id, outflow_transaction_id: outflow.entryable_id)
  end

  test "destroy is refused on an account the user may only read" do
    loan = accounts(:loan)
    loan.update!(owner: users(:family_member))
    loan.account_shares.create!(user: @user, permission: "read_only")
    outflow = create_transaction(amount: 500, account: loan)
    create_transaction(amount: -500, account: accounts(:credit_card))

    assert_no_difference -> { RejectedTransfer.count } do
      delete transaction_transfer_match_path(outflow)
    end
  end
end
