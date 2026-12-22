require "test_helper"

class TransfersControllerTest < ActionDispatch::IntegrationTest
  include ActionView::RecordIdentifier
  include EntriesTestHelper

  setup do
    sign_in users(:family_admin)
  end

  test "soft deletes transfer" do
    assert_difference -> { Transfer.count }, -1 do
      delete transfer_url(transfers(:one))
    end
  end

  test "removing a confirmed transfer keeps the pair out of the next auto-match" do
    family = users(:family_admin).family
    outflow = create_transaction(date: 1.day.ago.to_date, account: accounts(:depository), amount: 432.10)
    inflow = create_transaction(date: Date.current, account: accounts(:credit_card), amount: -432.10)
    assert_difference -> { Transfer.count } => 1 do
      family.auto_match_transfers!
    end
    transfer = Transfer.find_by!(inflow_transaction_id: inflow.entryable_id, outflow_transaction_id: outflow.entryable_id)
    transfer.confirm!

    assert_difference -> { Transfer.count } => -1, -> { RejectedTransfer.count } => 1 do
      delete transfer_url(transfer)
    end

    assert RejectedTransfer.exists?(inflow_transaction_id: inflow.entryable_id, outflow_transaction_id: outflow.entryable_id)
    assert_no_difference -> { Transfer.count } do
      family.auto_match_transfers!
    end
  end

  # The rejection is of the pair, so a third transaction that matches one
  # leg can still be auto-matched to it.
  test "removing a transfer leaves its legs free to auto-match another transaction" do
    family = users(:family_admin).family
    outflow = create_transaction(date: 1.day.ago.to_date, account: accounts(:depository), amount: 432.10)
    inflow = create_transaction(date: Date.current, account: accounts(:credit_card), amount: -432.10)
    family.auto_match_transfers!
    delete transfer_url(Transfer.find_by!(inflow_transaction_id: inflow.entryable_id))
    other_outflow = create_transaction(date: Date.current, account: accounts(:savings), amount: 432.10)

    family.auto_match_transfers!

    assert Transfer.exists?(inflow_transaction_id: inflow.entryable_id, outflow_transaction_id: other_outflow.entryable_id)
  end

  # Reject takes the transfer row before inserting the rejection; removing in
  # the other order lets the two deadlock on the row and the unique index.
  test "removing a transfer locks it before recording the rejection" do
    transfer = transfers(:one)
    statements = []
    record = ->(*, payload) do
      sql = payload[:sql]
      statements << sql if sql.include?("FOR UPDATE") || sql.include?('INSERT INTO "rejected_transfers"')
    end

    ActiveSupport::Notifications.subscribed(record, "sql.active_record") do
      delete transfer_url(transfer)
    end

    assert_redirected_to transactions_url
    assert_match(/FROM "transfers".*FOR UPDATE/, statements.first)
    assert statements.any? { |sql| sql.include?('INSERT INTO "rejected_transfers"') }
  end

  test "can update transfer tags on both sides" do
    transfer = transfers(:one)
    tag = tags(:one)

    patch tags_transfer_url(transfer), params: { tag_ids: [ tag.id ] }, as: :json

    assert_response :success
    assert_equal [ tag.id ], transfer.outflow_transaction.reload.tag_ids
    assert_equal [ tag.id ], transfer.inflow_transaction.reload.tag_ids
    assert_equal [ tag.id ], JSON.parse(response.body)["tag_ids"]
  end

  test "update transfer tags ignores tags from other families" do
    transfer = transfers(:one)
    family_tag = tags(:one)
    other_family = Family.create!(name: "Other Family", currency: "USD")
    other_tag = other_family.tags.create!(name: "Foreign")

    patch tags_transfer_url(transfer), params: {
      tag_ids: [ family_tag.id, other_tag.id ]
    }, as: :json

    assert_response :success
    assert_equal [ family_tag.id ], transfer.outflow_transaction.reload.tag_ids
    assert_equal [ family_tag.id ], transfer.inflow_transaction.reload.tag_ids
  end

  test "can clear transfer tags" do
    transfer = transfers(:one)
    tag = tags(:one)
    transfer.outflow_transaction.update!(tag_ids: [ tag.id ])
    transfer.inflow_transaction.update!(tag_ids: [ tag.id ])

    patch tags_transfer_url(transfer), params: { tag_ids: [] }, as: :json

    assert_response :success
    assert_empty transfer.outflow_transaction.reload.tag_ids
    assert_empty transfer.inflow_transaction.reload.tag_ids
  end

  test "update tags requires annotate permission on both transfer sides" do
    # family_member: full_control on depository (outflow), read_only on credit_card (inflow)
    sign_in users(:family_member)
    transfer = transfers(:one)
    tag = tags(:one)
    original_outflow_tags = transfer.outflow_transaction.tag_ids
    original_inflow_tags = transfer.inflow_transaction.tag_ids

    patch tags_transfer_url(transfer), params: { tag_ids: [ tag.id ] }, as: :json

    assert_response :forbidden
    assert_equal I18n.t("accounts.not_authorized"), JSON.parse(response.body)["error"]
    assert_equal original_outflow_tags, transfer.outflow_transaction.reload.tag_ids
    assert_equal original_inflow_tags, transfer.inflow_transaction.reload.tag_ids
  end

  test "confirming requires write permission on both transfer sides" do
    # family_member: full_control on depository (outflow), read_only on credit_card (inflow)
    sign_in users(:family_member)
    transfer = transfers(:one)

    assert_no_changes -> { transfer.inflow_transaction.reload.kind } do
      patch transfer_url(transfer), params: { transfer: { status: "confirmed" } }
    end

    assert_redirected_to transactions_url
    assert transfer.reload.pending?
  end

  test "a request denied on either leg takes no row lock" do
    # family_member: full_control on depository, read_only on credit_card
    sign_in users(:family_member)
    denied_inflow = transfers(:one)
    denied_outflow = cross_owner_transfer(outflow_account: accounts(:credit_card), inflow_account: accounts(:depository))
    Transfer.any_instance.expects(:with_edit_lock).never

    [ denied_inflow, denied_outflow ].each do |transfer|
      patch transfer_url(transfer), params: { transfer: { status: "confirmed" } }

      assert_redirected_to transactions_url
      assert_equal I18n.t("accounts.not_authorized"), flash[:alert]
    end
  end

  test "can add notes to transfer" do
    transfer = transfers(:one)
    assert_nil transfer.notes

    patch transfer_url(transfer), params: { transfer: { notes: "Test notes" } }

    assert_redirected_to transactions_url
    assert_equal "Transfer updated", flash[:notice]
    assert_equal "Test notes", transfer.reload.notes
  end

  test "editing a transfer locks the transfer before its legs" do
    transfer = transfers(:one)
    locking = []
    record = ->(*, payload) do
      sql = payload[:sql]
      locking << sql if sql.include?("FOR UPDATE") || sql.match?(/\A\s*(UPDATE|DELETE)\b/i)
    end

    ActiveSupport::Notifications.subscribed(record, "sql.active_record") do
      patch transfer_url(transfer), params: { transfer: { category_id: categories(:food_and_drink).id, notes: "Rent" } }
    end

    assert_redirected_to transactions_url
    assert_match(/FROM "transfers".*FOR UPDATE/, locking.first)
  end

  test "confirming a transfer keeps the outflow category" do
    transfer = transfers(:one)
    transfer.outflow_transaction.update!(category: categories(:food_and_drink))

    patch transfer_url(transfer), params: { transfer: { status: "confirmed" } }

    assert_redirected_to transactions_url
    assert transfer.reload.confirmed?
    assert_equal categories(:food_and_drink), transfer.outflow_transaction.reload.category
  end

  test "confirming a transfer keeps its notes" do
    transfer = transfers(:one)
    transfer.update!(notes: "Rent split")

    patch transfer_url(transfer), params: { transfer: { status: "confirmed" } }

    assert_redirected_to transactions_url
    assert transfer.reload.confirmed?
    assert_equal "Rent split", transfer.notes
  end

  test "handles rejection without FrozenError" do
    transfer = transfers(:one)

    assert_difference "Transfer.count", -1 do
      patch transfer_url(transfer), params: {
        transfer: {
          status: "rejected"
        }
      }
    end

    assert_redirected_to transactions_url
    assert_equal "Transfer updated", flash[:notice]

    # Verify the transfer was actually destroyed
    assert_raises(ActiveRecord::RecordNotFound) do
      transfer.reload
    end
  end

  test "rejecting a pending match from an account page redraws both rows in place" do
    transfer = transfers(:one)
    assert transfer.pending?, "precondition: the fixture is a pending match"
    inflow_entry = transfer.inflow_transaction.entry
    outflow_entry = transfer.outflow_transaction.entry

    assert_difference -> { Transfer.count } => -1, -> { RejectedTransfer.count } => 1 do
      patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
        headers: { "Referer" => account_url(transfer.outflow_transaction.entry.account) }
    end

    assert_response :success
    assert_equal "text/vnd.turbo-stream.html", response.media_type
    assert_select "turbo-stream[action=replace][target=?]", dom_id(inflow_entry)
    assert_select "turbo-stream[action=replace][target=?]", dom_id(outflow_entry)
    assert_select "turbo-stream[action=redirect]", count: 0
    assert_no_match transfer_path(transfer), response.body, "the redrawn rows still offer the rejected match"
  end

  test "rejecting a pending match redraws only the rows the user can see" do
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan)

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream

    assert_response :success
    assert_select "turbo-stream[action=replace][target=?]", dom_id(transfer.outflow_transaction.entry)
    assert_select "turbo-stream[target=?]", dom_id(transfer.inflow_transaction.entry), count: 0
  end

  test "rejecting a pending match with fees reloads the page, as the fees go with it" do
    transfer = transfers(:one)
    attach_fee(transfer, account: accounts(:depository))

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
      headers: { "Referer" => transactions_url }

    assert_select "turbo-stream[action=redirect][target=?]", transactions_url
  end

  test "a redrawn leg that still pairs with another transaction offers the transfer hint" do
    transfer = transfers(:one)
    inflow_entry = transfer.inflow_transaction.entry
    create_transaction(account: accounts(:depository), amount: -inflow_entry.amount, date: inflow_entry.date, name: "Another payment")

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,

      headers: { "Referer" => account_url(transfer.outflow_transaction.entry.account) }

    assert_select "turbo-stream[action=replace][target=?]", dom_id(inflow_entry)
    assert_select "##{dom_id(transfer.inflow_transaction, :transfer_hint)}"
  end

  # A pair touching a transfer is never offered, so destroying the match can
  # free another visible row to pair with one of its legs.
  test "a row the rejection frees to pair with a leg is redrawn with the transfer hint" do
    transfer = transfers(:one)
    inflow_entry = transfer.inflow_transaction.entry
    other = create_transaction(account: accounts(:depository), amount: -inflow_entry.amount, date: inflow_entry.date, name: "Another payment")

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,

      headers: { "Referer" => account_url(transfer.outflow_transaction.entry.account) }

    assert_select "turbo-stream[action=replace][target=?]", dom_id(other)
    assert_select "##{dom_id(other.transaction, :transfer_hint)}"
  end

  test "a rejection freeing more rows than the bound to pair reloads the page" do
    transfer = transfers(:one)
    inflow_entry = transfer.inflow_transaction.entry
    (TransfersController::MAX_REDRAWN_PAIRED_ROWS + 1).times do |i|
      create_transaction(account: accounts(:depository), amount: -inflow_entry.amount, date: inflow_entry.date, name: "Candidate #{i}")
    end

    account_page = account_url(transfer.outflow_transaction.entry.account)
    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
      headers: { "Referer" => account_page }

    assert_select "turbo-stream[action=redirect][target=?]", account_page
  end

  test "a rejection leaving no row the user can see reloads the page" do
    transfer = transfers(:one)
    TransfersController.any_instance.stubs(:accessible_transaction_entries).returns([])

    account_page = account_url(transfer.outflow_transaction.entry.account)
    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
      headers: { "Referer" => account_page }

    assert_select "turbo-stream[action=redirect][target=?]", account_page
  end

  # The transactions list draws a transfer once, by its outflow, so the
  # inflow has no row there to redraw.
  test "rejecting a pending match whose legs are both on the transactions list reloads the page" do
    transfer = transfers(:one)

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
      headers: { "Referer" => transactions_url }

    assert_select "turbo-stream[action=redirect][target=?]", transactions_url
    assert_not Transfer.exists?(transfer.id)
  end

  test "rows redrawn on an account page keep the account view's signed amounts" do
    transfer = transfers(:one)
    transfer.outflow_transaction.update_columns(kind: "funds_movement")

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,

      headers: { "Referer" => account_url(transfer.outflow_transaction.entry.account) }

    assert_select "turbo-stream[action=replace][target=?]", dom_id(transfer.outflow_transaction.entry)
    assert_no_match "+/-", response.body
  end

  test "an account page's reject button carries no view of its own" do
    transfer = transfers(:one)

    get account_url(transfer.outflow_transaction.entry.account)

    assert_select "##{dom_id(transfer.outflow_transaction, :transfer_match)} form[action=?]",
      transfer_path(transfer, transfer: { status: "rejected" })
  end

  # The page a request comes from decides the view, so a client flag cannot
  # claim the account view on the transactions list.
  test "a view_ctx param does not make the transactions list redraw a rejection in place" do
    transfer = transfers(:one)

    patch transfer_url(transfer, view_ctx: "account"), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
      headers: { "Referer" => transactions_url }

    assert_select "turbo-stream[action=redirect][target=?]", transactions_url
  end

  test "editing a pending transfer on an account page redraws its rows in the account view" do
    transfer = transfers(:one)
    transfer.outflow_transaction.update_columns(kind: "funds_movement")

    patch transfer_url(transfer), params: { transfer: { notes: "Rent" } }, as: :turbo_stream,
      headers: { "Referer" => account_url(transfer.outflow_transaction.entry.account) }

    assert_select "turbo-stream[action=replace][target=?]", dom_id(transfer.outflow_transaction.entry)
    assert_no_match "+/-", response.body
  end

  test "editing a pending transfer on the transactions list redraws its rows in the list's view" do
    transfer = transfers(:one)
    transfer.outflow_transaction.update_columns(kind: "funds_movement")

    patch transfer_url(transfer), params: { transfer: { notes: "Rent" } }, as: :turbo_stream,
      headers: { "Referer" => transactions_url }

    assert_select "turbo-stream[action=replace][target=?]", dom_id(transfer.outflow_transaction.entry)
    assert_match "+/-", response.body
  end

  test "rejecting a confirmed transfer reloads the page, whose totals it moves" do
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan, status: "confirmed")

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }, as: :turbo_stream,
      headers: { "Referer" => transactions_url }

    assert_select "turbo-stream[action=redirect][target=?]", transactions_url
  end

  test "can reject a match when only the outflow account is accessible" do
    # Confirmed, so the legs carry transfer kinds that rejecting must reset
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan, status: "confirmed")

    assert_difference -> { Transfer.count } => -1, -> { RejectedTransfer.count } => 1 do
      patch transfer_url(transfer), params: { transfer: { status: "rejected" } }
    end

    assert_redirected_to transactions_url
    assert_equal "standard", transfer.outflow_transaction.reload.kind
    assert_equal "standard", transfer.inflow_transaction.reload.kind
  end

  test "can reject a match when only the inflow account is accessible" do
    transfer = cross_owner_transfer(outflow_account: member_loan, inflow_account: accounts(:depository))

    assert_difference -> { Transfer.count } => -1, -> { RejectedTransfer.count } => 1 do
      patch transfer_url(transfer), params: { transfer: { status: "rejected" } }
    end

    assert_redirected_to transactions_url
  end

  test "can unlink a match when only one side is accessible" do
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan)

    assert_difference -> { Transfer.count }, -1 do
      delete transfer_url(transfer)
    end
  end

  test "cannot unlink a match from one side when a fee sits in the other account" do
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan)
    writable_fee = attach_fee(transfer, account: accounts(:depository))
    unwritable_fee = attach_fee(transfer, account: member_loan)

    assert_no_difference -> { Transfer.count } do
      patch transfer_url(transfer), params: { transfer: { status: "rejected" } }
      delete transfer_url(transfer)
    end

    assert_equal I18n.t("accounts.not_authorized"), flash[:alert]
    assert Transfer.exists?(transfer.id)
    assert Transaction.exists?(writable_fee.id)
    assert Transaction.exists?(unwritable_fee.id)
  end

  test "can reject a match from one side when its fees sit in a writable account" do
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan)
    fee = attach_fee(transfer, account: accounts(:depository))

    assert_difference -> { Transfer.count } => -1, -> { RejectedTransfer.count } => 1 do
      patch transfer_url(transfer), params: { transfer: { status: "rejected" } }
    end

    assert_not Transaction.exists?(fee.id)
  end

  test "cannot edit a match when only the inflow account is accessible" do
    transfer = cross_owner_transfer(outflow_account: member_loan, inflow_account: accounts(:depository))

    patch transfer_url(transfer), params: { transfer: { status: "confirmed", notes: "Nope" } }

    assert_response :not_found
    assert transfer.reload.pending?
    assert_nil transfer.notes
  end

  test "cannot edit a match when only the outflow account is accessible" do
    transfer = cross_owner_transfer(outflow_account: accounts(:depository), inflow_account: member_loan)
    inflow_amount = transfer.inflow_transaction.entry.amount

    patch transfer_url(transfer), params: { transfer: { status: "confirmed", amount: transfer.amount + 10, notes: "Nope" } }

    assert_response :not_found
    assert transfer.reload.pending?
    assert_nil transfer.notes
    assert_equal inflow_amount, transfer.inflow_transaction.entry.reload.amount
  end

  test "show names each side's transaction beside its amount" do
    transfer = transfers(:one)
    transfer.outflow_transaction.entry.update!(name: "Card bill sent from checking")
    transfer.inflow_transaction.entry.update!(name: "Payment received, thank you")

    get transfer_url(transfer)

    assert_response :success
    assert_select "dt", text: I18n.t("transfers.show.transaction"), count: 2
    assert_select "dd", text: "Card bill sent from checking"
    assert_select "dd", text: "Payment received, thank you"
  end

  test "show leaves out the name of a side whose account the user cannot see" do
    transfer = cross_owner_transfer(outflow_account: member_loan, inflow_account: accounts(:depository))
    transfer.outflow_transaction.entry.update!(name: "Private loan payment")
    transfer.inflow_transaction.entry.update!(name: "Money in")

    get transfer_url(transfer)

    assert_response :success
    assert_select "dt", text: I18n.t("transfers.show.transaction"), count: 1
    assert_select "dd", text: "Money in"
    assert_select "dd", text: "Private loan payment", count: 0
    assert_no_match "Private loan payment", response.body
  end

  test "adding a fee to a transfer creates exactly one fee transaction" do
    transfer = transfers(:one)

    assert_difference -> { transfer.fee_transactions.count }, 1 do
      patch transfer_url(transfer), params: { transfer: { source_fee_amount: 5 } }
    end

    assert_redirected_to transactions_url
    assert_equal "Transfer updated", flash[:notice]
    assert_equal 5, transfer.reload.derived_source_fee_amount
  end

  test "an edit of a transfer gone by its lock writes nothing and says it was removed" do
    transfer = transfers(:one)
    # Gone by the time its row lock is taken, as when Auto Match displaces a
    # pending guess while the drawer is open.
    Transfer.any_instance.stubs(:lock!).raises(ActiveRecord::RecordNotFound)

    writes = []
    callback = ->(*, payload) { writes << payload[:sql] if payload[:sql].match?(/\A\s*(INSERT INTO|UPDATE|DELETE FROM) "(transactions|entries|transfers)"/) }
    assert_no_difference -> { Transaction.count } do
      ActiveSupport::Notifications.subscribed(callback, "sql.active_record") do
        patch transfer_url(transfer), params: { transfer: { source_fee_amount: 5, notes: "Bank fee" } }
      end
    end

    assert_redirected_to transactions_url
    assert_equal I18n.t("transfers.update.removed"), flash[:alert]
    assert_empty writes, "nothing may be written before the lock is taken"
    assert_nil transfer.reload.notes
  end

  test "a deadlock during a transfer edit rolls it back and asks to try again" do
    transfer = transfers(:one)
    TransfersController.any_instance.stubs(:update_transfer_details).raises(ActiveRecord::Deadlocked)

    assert_no_difference -> { Transaction.count } do
      patch transfer_url(transfer), params: { transfer: { source_fee_amount: 5, notes: "Bank fee" } }
    end

    assert_redirected_to transactions_url
    assert_equal I18n.t("transfers.update.busy"), flash[:alert]
    assert_equal 0, transfer.reload.derived_source_fee_amount
  end

  test "rejecting a transfer gone by its lock writes nothing and says it was removed" do
    transfer = transfers(:one)
    Transfer.any_instance.stubs(:lock!).raises(ActiveRecord::RecordNotFound)

    assert_no_difference -> { RejectedTransfer.count } do
      patch transfer_url(transfer), params: { transfer: { status: "rejected" } }
    end

    assert_redirected_to transactions_url
    assert_equal I18n.t("transfers.update.removed"), flash[:alert]
    assert Transfer.exists?(transfer.id)
  end

  test "a deadlock while rejecting a transfer rolls it back and asks to try again" do
    transfer = transfers(:one)
    Transfer.any_instance.stubs(:reject!).raises(ActiveRecord::Deadlocked)

    patch transfer_url(transfer), params: { transfer: { status: "rejected" } }

    assert_redirected_to transactions_url
    assert_equal I18n.t("transfers.update.busy"), flash[:alert]
    assert Transfer.exists?(transfer.id)
  end

  test "a record missing inside a transfer edit is not reported as removed" do
    transfer = transfers(:one)
    TransfersController.any_instance.stubs(:update_transfer_details).raises(ActiveRecord::RecordNotFound)

    patch transfer_url(transfer), params: { transfer: { notes: "Rent" } }

    assert_response :not_found
    assert_nil flash[:alert]
  end

  test "a transfer update locks the transfer before writing any transaction" do
    transfer = transfers(:one)

    statements = []
    callback = ->(*, payload) { statements << payload[:sql] }
    ActiveSupport::Notifications.subscribed(callback, "sql.active_record") do
      patch transfer_url(transfer), params: { transfer: { source_fee_amount: 5 } }
    end
    assert_redirected_to transactions_url

    lock_at = statements.index { |sql| sql.match?(/FROM "transfers".*FOR UPDATE/m) }
    first_write_at = statements.index { |sql| sql.match?(/\A\s*(INSERT INTO|UPDATE) "transactions"/) }

    assert lock_at, "expected the transfer to be selected FOR UPDATE"
    assert first_write_at, "expected the fee to write a transaction"
    assert_operator lock_at, :<, first_write_at, "the transfer lock must come before the first write to transactions"
  end

  private
    # Extracts a leg row's turbo-stream from an update response, so compact
    # vs full-size row rendering can be asserted per leg.
    def transfer_leg_stream(entry)
      doc = Nokogiri::HTML::Document.parse(response.body)
      doc.css("turbo-stream[action='replace']").find { |s| s["target"] == dom_id(entry) }
    end

    def create_dated_transfer(date:, amount: 2000)
      outflow_entry = create_transaction(date: date, account: accounts(:depository), amount: amount)
      inflow_entry = create_transaction(date: date, account: accounts(:savings), amount: -amount)

      Transfer.create!(inflow_transaction: inflow_entry.transaction, outflow_transaction: outflow_entry.transaction).tap(&:confirm!)
    end

    def create_confirmed_transfer(to:)
      outflow_entry = create_transaction(date: Date.current, account: accounts(:depository), amount: 500)
      inflow_entry = create_transaction(date: Date.current, account: to, amount: -500)

      Transfer.create!(inflow_transaction: inflow_entry.transaction, outflow_transaction: outflow_entry.transaction).tap(&:confirm!)
    end

    # A loan owned by family_member and not shared with family_admin
    def member_loan
      accounts(:loan).tap { |loan| loan.update!(owner: users(:family_member)) }
    end

    def cross_owner_transfer(outflow_account:, inflow_account:, status: "pending")
      outflow = create_transaction(account: outflow_account, amount: 250, kind: "funds_movement")
      inflow = create_transaction(account: inflow_account, amount: -250, kind: "funds_movement")

      Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction, status: status)
    end

    def principal_only_loan_payment(loan)
      outflow_entry = create_transaction(date: 5.days.ago.to_date, account: accounts(:depository), amount: 500)
      inflow_entry = create_transaction(date: 5.days.ago.to_date, account: loan, amount: -500)

      Transfer.create!(inflow_transaction: inflow_entry.transaction, outflow_transaction: outflow_entry.transaction)
    end

    def attach_fee(transfer, account:)
      create_transaction(account: account, amount: 5, name: "Transfer fee").transaction.tap do |fee|
        fee.update!(transfer: transfer)
      end
    end

    # Two balances of one Wise connection holding the two legs of a conversion.
    def wise_conversion
      family = users(:family_admin).family
      wise_item = WiseItem.create!(family: family, name: "Wise", token: "test_token", profile_id: "123", profile_type: :business)
      legs = { "EUR" => -117.5, "GBP" => 100 }.to_h do |currency, amount|
        wise_account = wise_item.wise_accounts.create!(balance_id: "1000000#{currency == 'EUR' ? 1 : 2}", name: "Wise #{currency}",
                                                       currency: currency, raw_payload: { "type" => "STANDARD" })
        account = Account.create!(family: family, name: "Wise #{currency}", balance: 0, currency: currency,
                                  accountable: Depository.new(subtype: "checking"))
        AccountProvider.create!(account: account, provider: wise_account)
        side = amount.negative? ? "inflow" : "outflow"
        [ currency, account.entries.create!(external_id: "wise_interbalance_8001_#{side}", source: "wise", amount: amount, currency: currency,
                                            date: Date.current, name: "Conversion", entryable: Transaction.new) ]
      end
      [ wise_item, legs ]
    end
end
