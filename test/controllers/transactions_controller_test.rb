require "test_helper"

class TransactionsControllerTest < ActionDispatch::IntegrationTest
  include EntryableResourceInterfaceTest, EntriesTestHelper
  include ActionView::RecordIdentifier

  setup do
    sign_in @user = users(:family_admin)
    @entry = entries(:transaction)
  end

  # Bills has always linked out to transactions. Until now nothing linked back,
  # so a transaction that settled a bill was a dead end. The link-back is part
  # of the preview-gated bills surface, so the viewer needs the flag.
  test "index lazy loads filters with selected merchants in the frame URL" do
    get transactions_url(q: { merchants: [ "Amazon" ] })

    assert_response :success
    assert_select "#transactions-search turbo-frame#transaction-filters[loading=lazy][src=?]",
                  filters_transactions_path(q: { merchants: [ "Amazon" ] })
    assert_select "input[type=checkbox][name='q[merchants][]']", count: 0
  end

  test "index counts its pages without joining entries twice" do
    queries = []
    ActiveSupport::Notifications.subscribed(->(*, payload) { queries << payload[:sql] }, "sql.active_record") do
      get transactions_url
    end

    assert_response :success
    page_count = queries.find { |sql| sql.start_with?('SELECT COUNT(*) FROM "transactions"') }
    assert page_count, "expected the page count query"
    assert_equal 1, page_count.scan('JOIN "entries"').size, page_count
  end

  test "index keeps active filters in the search form until the filter menu loads" do
    get transactions_url(q: { categories: [ "Food & Drink", "Income" ], start_date: "2026-10-01" })

    assert_response :success
    assert_select "#transactions-search turbo-frame#transaction-filters" do
      assert_select "input[type=hidden][name='q[categories][]'][value=?]", "Food & Drink", count: 1
      assert_select "input[type=hidden][name='q[categories][]'][value=?]", "Income", count: 1
      assert_select "input[type=hidden][name='q[start_date]'][value=?]", "2026-10-01", count: 1
    end
  end

  test "index keeps the amount filter pair but not the search text in the unloaded filter menu" do
    get transactions_url(q: { search: "coffee", amount: "50", amount_operator: "greater" })

    assert_response :success
    assert_select "#transactions-search turbo-frame#transaction-filters" do
      assert_select "input[type=hidden][name='q[amount]'][value=?]", "50", count: 1
      assert_select "input[type=hidden][name='q[amount_operator]'][value=?]", "greater", count: 1
      assert_select "input[name='q[search]']", count: 0
    end
    assert_select "#transactions-search input[name='q[search]']", count: 1
  end

  test "index renders no hidden filter inputs when no filter is active" do
    get transactions_url

    assert_response :success
    assert_select "#transactions-search turbo-frame#transaction-filters input", count: 0
  end

  test "show disables the calculator and operator buttons of a locked amount" do
    entry = create_transaction(amount: 100, name: "Linked", account: accounts(:depository))
    entry.update!(external_id: "bank-123", source: "plaid")

    get transaction_url(entry), headers: { "Turbo-Frame" => "drawer" }

    assert_response :success
    assert_select "input[data-money-field-target=amount][disabled]", count: 1
    assert_select "button[data-money-field-target=toggle][disabled]", count: 1
    # "+", "−", "×", "÷" and "=": none may change the disabled amount.
    assert_select "[data-money-field-target=operators] button", count: 5
    assert_select "[data-money-field-target=operators] button:not([disabled])", count: 0
  end

  test "index explains a pending transfer match in its tooltip and opens the transfer" do
    outflow = create_transaction(account: accounts(:depository), name: "Match outflow", amount: 320, date: Date.current)
    inflow = create_transaction(account: accounts(:credit_card), name: "Match inflow", amount: -320, date: Date.current)
    transfer = Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction, status: "pending")

    get transactions_url

    assert_response :success
    match = "##{dom_id(outflow.transaction, :transfer_match)}"
    assert_select "#{match} a[href='#{transfer_path(transfer)}'][data-turbo-frame=drawer]" do
      assert_select "span", text: I18n.t("transactions.transfer_match.auto_matched"), minimum: 1
    end
    tooltip = "$320.00 in #{accounts(:credit_card).name} on #{I18n.l(Date.current, format: :long)}. Click to review."
    assert_select "#{match} [role=tooltip]", text: tooltip
    # The amount is blurred in privacy mode, which a native title would escape.
    assert_select "#{match} [role=tooltip] span.privacy-sensitive", text: "$320.00"
    assert_select "#{match} [title*='320']", count: 0
    # The link, which takes focus, is described by the tooltip itself.
    tooltip_id = css_select("#{match} [role=tooltip]").first["id"]
    assert_select "#{match} a[href='#{transfer_path(transfer)}'][aria-describedby=?]", tooltip_id

    # The index shows one leg of a pair; the other leg's row is on its own account's page.
    get account_url(accounts(:credit_card))

    assert_response :success
    assert_select "##{dom_id(inflow.transaction, :transfer_match)} a[href='#{transfer_path(transfer)}']"
    assert_select "##{dom_id(inflow.transaction, :transfer_match)} [role=tooltip]", text: /#{Regexp.escape(accounts(:depository).name)}/
  end

  test "index gives a pending match on a transfer row no second link to the transfer" do
    outflow = create_transaction(account: accounts(:depository), name: "Moved match outflow", amount: 320, date: Date.current, kind: "funds_movement")
    inflow = create_transaction(account: accounts(:credit_card), name: "Moved match inflow", amount: -320, date: Date.current)
    transfer = Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction, status: "pending")

    get transactions_url

    assert_response :success
    match = "##{dom_id(outflow.transaction, :transfer_match)}"
    assert_select "#{match} a[href='#{transfer_path(transfer)}']", count: 0
    assert_select "#{match} [role=tooltip]", text: /#{Regexp.escape(accounts(:credit_card).name)}/
  end

  test "index points an unmatched transaction with a counterpart to the transfer matcher" do
    outflow = create_transaction(account: accounts(:depository), name: "Hint outflow", amount: 500, date: Date.current)
    inflow = create_transaction(account: accounts(:credit_card), name: "Hint inflow", amount: -500, date: Date.current)
    lone = create_transaction(account: accounts(:depository), name: "Hint lone", amount: 77, date: Date.current)

    get transactions_url

    assert_response :success
    [ outflow, inflow ].each do |entry|
      assert_select "a[href='#{new_transaction_transfer_match_path(entry)}'][data-turbo-frame=modal]",
                    text: I18n.t("transactions.transaction.transfer_hint")
    end
    assert_select "a[href='#{new_transaction_transfer_match_path(lone)}']", count: 0
    assert_select "##{dom_id(outflow.transaction, :transfer_hint)} form[action='#{transaction_transfer_match_path(outflow)}'] input[name=_method][value=delete]"
  end

  test "index links a transaction's merchant to its page" do
    merchant = merchants(:netflix)
    create_transaction(account: accounts(:depository), name: "Netflix", merchant: merchant, date: Date.current)

    get transactions_url

    assert_response :success
    assert_select "a[href='#{merchant_path(merchant)}'][data-turbo-frame=_top][title=?]", I18n.t("transactions.transaction.view_merchant")
  end

  test "the idempotency key does not mark the created transaction as provider-linked" do
    # Regression test: the idempotency key must not be stored in
    # external_id/source (Entry#linked? = external_id.present?), or a plain
    # manual entry would incorrectly look provider-synced - disabling its
    # editable fields in the UI and hiding it from future provider dedup.
    post transactions_url, params: {
      entry: {
        account_id: @entry.account_id,
        name: "New transaction",
        date: Date.current,
        currency: "USD",
        amount: 100,
        nature: "inflow",
        entryable_type: @entry.entryable_type,
        entryable_attributes: { category_id: Category.first.id },
        idempotency_key: SecureRandom.uuid
      }
    }

    created_entry = Entry.order(:created_at).last
    assert_not created_entry.linked?
    assert_nil created_entry.external_id
    assert_nil created_entry.source
  end

  # Regression: the sync window must start at the old date, or the incremental
  # balance calculation counts the moved transaction twice.
  test "moving a transaction later syncs from its original date" do
    original_date = 5.days.ago.to_date
    @entry.update!(date: original_date)

    Account.any_instance.expects(:sync_later).with(window_start_date: original_date)

    patch transaction_url(@entry), params: {
      entry: { date: 2.days.ago.to_date, entryable_type: @entry.entryable_type }
    }

    assert_equal 2.days.ago.to_date, @entry.reload.date
  end

  test "editing a transaction that pairs with another redraws its row with the transfer hint" do
    outflow = accounts(:depository).entries.create!(name: "To card", date: 1.day.ago.to_date, amount: 75, currency: "USD", entryable: Transaction.new)
    accounts(:credit_card).entries.create!(name: "From checking", date: 1.day.ago.to_date, amount: -75, currency: "USD", entryable: Transaction.new)

    patch transaction_url(outflow), params: { entry: { notes: "Card payment", entryable_type: "Transaction" } }, as: :turbo_stream

    assert_response :success
    assert_select "turbo-stream[action=replace][target=?]", dom_id(outflow)
    assert_select "##{dom_id(outflow.entryable, :transfer_hint)}"
  end

  test "updates with transaction details" do
    assert_no_difference [ "Entry.count", "Transaction.count" ] do
      patch transaction_url(@entry), params: {
        entry: {
          name: "Updated name",
          date: Date.current,
          currency: "USD",
          amount: 100,
          nature: "inflow",
          entryable_type: @entry.entryable_type,
          notes: "test notes",
          excluded: false,
          entryable_attributes: {
            id: @entry.entryable_id,
            tag_ids: [ tags(:one).id, tags(:two).id ],
            category_id: categories(:income).id,
            merchant_id: Merchant.first.id
          }
        }
      }
    end

    @entry.reload

    assert_equal "Updated name", @entry.name
    assert_equal Date.current, @entry.date
    assert_equal "USD", @entry.currency
    assert_equal -100, @entry.amount
    assert_equal [ tags(:one).id, tags(:two).id ].sort, @entry.entryable.tag_ids.sort
    assert_equal categories(:income).id, @entry.entryable.category_id
    assert_equal Merchant.first.id, @entry.entryable.merchant_id
    assert_equal "test notes", @entry.notes
    assert_equal false, @entry.excluded

    assert_equal "Transaction updated", flash[:notice]
    assert_redirected_to account_url(@entry.account)
    assert_enqueued_with(job: SyncJob)
  end

  test "a blank excluded field includes the transaction again" do
    @entry.update!(excluded: true)

    patch transaction_url(@entry), params: { entry: { excluded: "" } }

    assert_redirected_to account_url(@entry.account)
    assert_equal false, Entry.where(id: @entry.id).pick(:excluded)
  end

  test "turbo_stream update replaces the provenance frame after a category change" do
    transaction = @entry.entryable
    transaction.enrich_attribute(:category_id, categories(:income).id, source: "ai")

    patch transaction_url(@entry), params: {
      entry: {
        entryable_type: @entry.entryable_type,
        entryable_attributes: {
          id: @entry.entryable_id,
          category_id: categories(:subcategory).id
        }
      }
    }, as: :turbo_stream

    assert_response :success
    assert_select "turbo-stream[target='#{dom_id(@entry, :category_provenance)}'] [data-testid='category-provenance']"
  end

  test "transaction count represents filtered total" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

    3.times do
      create_transaction(account: account)
    end

    get transactions_url(per_page: 10)

    assert_dom "#total-transactions", count: 1, text: family.entries.transactions.size.to_s

    searchable_transaction = create_transaction(account: account, name: "Unique test name")

    get transactions_url(q: { search: searchable_transaction.name })

    # Only finds 1 transaction that matches filter
    assert_dom "#" + dom_id(searchable_transaction), count: 1
    assert_dom "#total-transactions", count: 1, text: "1"
    assert_dom "#scheduled-transactions-count", count: 0
  end

  test "transaction count includes scheduled entries shown in the list" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

    create_transaction(account: account)
    scheduled = create_transaction(account: account, date: 1.day.from_now.to_date, name: "Scheduled bill")

    get transactions_url

    # The scheduled entry is excluded from totals.count (see Transaction::Search#totals)
    # but still rendered in the list below -- the headline must match the list, not the totals.
    assert_dom "#" + dom_id(scheduled), count: 1
    assert_dom "#total-transactions", count: 1, text: "2"
    assert_dom "#scheduled-transactions-count", count: 1, text: "including 1 scheduled"
  end

  test "can update tags through tag-only endpoint" do
    patch tags_transaction_url(@entry, format: :json), params: {
      tag_ids: [ tags(:one).id, tags(:two).id ]
    }

    assert_response :success
    assert_equal [ tags(:one).id, tags(:two).id ].sort, @entry.reload.entryable.tag_ids.sort
    assert_equal @entry.entryable.tag_ids.sort, JSON.parse(response.body)["tag_ids"].sort
  end

  test "tag-only endpoint ignores tags from another family" do
    other_tag = users(:empty).family.tags.create!(name: "Other family")

    patch tags_transaction_url(@entry, format: :json), params: {
      tag_ids: [ tags(:one).id, other_tag.id ]
    }

    assert_response :success
    assert_equal [ tags(:one).id ], @entry.reload.entryable.tag_ids
  end

  test "tag-only endpoint locks tags when clearing all tags" do
    @entry.entryable.update!(tag_ids: [ tags(:one).id ], locked_attributes: {})

    patch tags_transaction_url(@entry, format: :json), params: {
      tag_ids: []
    }, as: :json

    assert_response :success
    assert_empty @entry.reload.entryable.tag_ids
    assert @entry.entryable.locked?(:tag_ids)
  end

  test "tag-only endpoint replaces a bare tag set under the row lock" do
    other_family_tag = users(:empty).family.tags.create!(name: "Other family")
    @entry.entryable.update!(tag_ids: [ tags(:one).id ], locked_attributes: {})

    assert_queries_match(/FROM "transactions" WHERE .* FOR UPDATE/) do
      patch tags_transaction_url(@entry, format: :json), params: {
        tag_ids: [ tags(:two).id, other_family_tag.id ]
      }, as: :json
    end

    assert_response :success
    assert_equal [ tags(:two).id ], @entry.reload.entryable.tag_ids
  end

  test "tag-only endpoint keeps tags added since the drawer last saved" do
    other_family_tag = users(:empty).family.tags.create!(name: "Other family")
    rule_tag = @user.family.tags.create!(name: "Added by a rule")
    @entry.entryable.update!(tag_ids: [ tags(:one).id, rule_tag.id ], locked_attributes: {})

    patch tags_transaction_url(@entry, format: :json), params: {
      tag_ids: [ tags(:one).id, tags(:two).id, other_family_tag.id ],
      previous_tag_ids: [ tags(:one).id ]
    }, as: :json

    assert_response :success
    assert_equal [ tags(:one).id, tags(:two).id, rule_tag.id ].sort, @entry.reload.entryable.tag_ids.sort

    patch tags_transaction_url(@entry, format: :json), params: {
      tag_ids: [], previous_tag_ids: [ tags(:one).id, tags(:two).id ]
    }, as: :json

    assert_equal [ rule_tag.id ], @entry.reload.entryable.tag_ids
    assert @entry.entryable.locked?(:tag_ids)
  end

  test "tag-only endpoint returns forbidden json for read-only users" do
    sign_in users(:family_member)
    read_only_entry = entries(:transfer_in)
    original_tag_ids = read_only_entry.entryable.tag_ids

    patch tags_transaction_url(read_only_entry), params: {
      tag_ids: [ tags(:one).id ]
    }, headers: {
      "Accept" => "application/json"
    }

    assert_response :forbidden
    assert_equal "application/json", response.media_type
    assert_equal I18n.t("accounts.not_authorized"), JSON.parse(response.body)["error"]
    assert_equal original_tag_ids, read_only_entry.reload.entryable.tag_ids
  end

  test "tag-only endpoint toggles a single tag and streams the row's tag UI" do
    @entry.entryable.update!(tag_ids: [ tags(:one).id ], locked_attributes: {})

    patch tags_transaction_url(@entry), params: { toggle_tag_id: tags(:two).id }, as: :turbo_stream

    assert_response :success
    assert_equal [ tags(:one).id, tags(:two).id ].sort, @entry.reload.entryable.tag_ids.sort
    assert @entry.entryable.locked?(:tag_ids)
    assert_select "turbo-stream[action=replace][target=?]", dom_id(@entry.entryable, "tag_summary_desktop")
    assert_select "turbo-stream[action=replace][target=?]", dom_id(@entry.entryable, "tag_summary_mobile")
    assert_select "turbo-stream[action=replace][target=?]", "#{dom_id(@entry, :tag_option)}_#{tags(:two).id}"

    patch tags_transaction_url(@entry), params: { toggle_tag_id: tags(:one).id }, as: :turbo_stream

    assert_response :success
    assert_equal [ tags(:two).id ], @entry.reload.entryable.tag_ids
  end

  test "tag-only endpoint falls back to a redirect for plain HTML toggles" do
    @entry.entryable.update!(tag_ids: [], locked_attributes: {})

    patch tags_transaction_url(@entry), params: { toggle_tag_id: tags(:one).id }

    assert_redirected_to transaction_path(@entry)
    assert_equal [ tags(:one).id ], @entry.reload.entryable.tag_ids
  end

  test "tag-only endpoint does not toggle tags from another family" do
    other_tag = users(:empty).family.tags.create!(name: "Other family")
    original_tag_ids = @entry.entryable.tag_ids

    patch tags_transaction_url(@entry), params: { toggle_tag_id: other_tag.id }, as: :turbo_stream

    assert_response :not_found
    assert_equal original_tag_ids, @entry.reload.entryable.tag_ids
  end

  test "tag-only endpoint does not toggle tags for read-only users" do
    sign_in users(:family_member)
    read_only_entry = entries(:transfer_in)
    original_tag_ids = read_only_entry.entryable.tag_ids

    patch tags_transaction_url(read_only_entry), params: { toggle_tag_id: tags(:one).id }, as: :turbo_stream

    assert_equal original_tag_ids, read_only_entry.reload.entryable.tag_ids
  end

  # The category and tag dropdowns are fetched when their popover opens, so
  # rows carry no <turbo-frame> markup for them.
  test "transaction rows defer the category and tag dropdown frames until opened" do
    get transactions_url

    assert_response :success
    assert_select "turbo-frame#category_dropdown", count: 0
    assert_select "turbo-frame#tag_dropdown", count: 0

    transaction = @entry.entryable
    %w[desktop mobile].each do |variant|
      assert_select "##{dom_id(transaction, "category_menu_#{variant}")} [data-ds--popover-frame-id-value='category_dropdown'][data-ds--popover-frame-src-value=?]",
        category_dropdown_path(category_id: transaction.category_id, transaction_id: transaction.id)
    end
    assert_select "[data-ds--popover-frame-id-value='tag_dropdown'][data-ds--popover-frame-src-value=?]",
      tag_dropdown_path(entry_id: @entry.id), count: 2
  end

  test "the mobile category cell renders only the icon badge, the desktop cell both" do
    get transactions_url

    assert_response :success
    transaction = @entry.entryable
    assert_select "##{dom_id(transaction, "category_menu_mobile")} [data-testid='category-name']", count: 0
    assert_select "##{dom_id(transaction, "category_menu_desktop")} [data-testid='category-name']", count: 1
  end

  test "transaction rows show tags" do
    @entry.entryable.update!(tag_ids: [ tags(:one).id ])

    get transactions_url

    assert_response :success
    assert_select "##{dom_id(@entry.entryable, "tag_summary_desktop")}", text: /#{tags(:one).name}/
    assert_select "##{dom_id(@entry.entryable, "tag_summary_mobile")}", text: /#{tags(:one).name}/
  end

  # Row only opened on a precise click on the name text (whitespace between
  # name/avatar/amount looked clickable via the row's hover styling but did
  # nothing). A row-level click delegates to the name link now, so the whole
  # row opens the drawer while interactive descendants (checkbox, category
  # menu, account link) keep handling their own clicks.
  test "transaction row delegates whole-row clicks to the drawer link" do
    get transactions_url

    assert_response :success
    doc = Nokogiri::HTML::Document.parse(response.body)
    frame_id = ActionView::RecordIdentifier.dom_id(@entry.entryable)
    row = doc.at_css("turbo-frame##{frame_id} [data-controller='clickable-row']")
    drawer_link = row.at_css("a[data-clickable-row-target='link']")

    assert_equal "click->clickable-row#open", row["data-action"]
    assert_equal entry_path(@entry, view_ctx: "global", is_filtered: false), drawer_link["href"]
  end

  test "can paginate" do
  family = families(:empty)
  sign_in users(:empty)

  # Clean up any existing entries to ensure clean test
  family.accounts.each { |account| account.entries.delete_all }

  account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

  # Create multiple transactions for pagination
  25.times do |i|
    create_transaction(
      account: account,
      name: "Transaction #{i + 1}",
      amount: 100 + i,  # Different amounts to prevent transfer matching
      date: Date.current - i.days  # Different dates
    )
  end

  total_transactions = family.entries.transactions.count
  assert_operator total_transactions, :>=, 20, "Should have at least 20 transactions for testing"

  # Test page 1 - should show limited transactions
  get transactions_url(page: 1, per_page: 10)
  assert_response :success

  page_1_count = css_select("turbo-frame[id^='entry_']").count
  assert_equal 10, page_1_count, "Page 1 should respect per_page limit"

  # Test page 2 - should show different transactions
  get transactions_url(page: 2, per_page: 10)
  assert_response :success

  page_2_count = css_select("turbo-frame[id^='entry_']").count
  assert_operator page_2_count, :>, 0, "Page 2 should show some transactions"
  assert_operator page_2_count, :<=, 10, "Page 2 should not exceed per_page limit"

  # Test Pagy overflow handling - should redirect or handle gracefully
  get transactions_url(page: 9999999, per_page: 10)

  # Either success (if Pagy shows last page) or redirect (if Pagy redirects)
  assert_includes [ 200, 302 ], response.status, "Pagy should handle overflow gracefully"

  if response.status == 302
    follow_redirect!
    assert_response :success
  end

  overflow_count = css_select("turbo-frame[id^='entry_']").count
  assert_operator overflow_count, :>, 0, "Overflow should show some transactions"
end

  test "filtered requests without per_page keep the stored page size" do
    family = families(:empty)
    sign_in users(:empty)

    family.accounts.each { |account| account.entries.delete_all }

    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

    25.times do |i|
      create_transaction(
        account: account,
        name: "Transaction #{i + 1}",
        amount: 100 + i,
        date: Date.current - i.days
      )
    end

    get transactions_url(per_page: 20)
    assert_response :success

    # A filtered request that omits per_page has query params present, so it
    # is not eligible for the "restore stored params" redirect - it must fall
    # back to the previously stored per_page instead of the hardcoded default.
    get transactions_url(q: { search: "Transaction" })
    assert_response :success
    assert_select "select[name='per_page'] option[value='20'][selected]"
    assert_equal 20, css_select("turbo-frame[id^='entry_']").count
  end

  test "pagination does not duplicate or skip transactions with same date and timestamp" do
    family = families(:empty)
    user = users(:empty)
    sign_in user

    family.accounts.each { |account| account.entries.delete_all }

    account = family.accounts.create! name: "Same day", balance: 0, currency: "USD", accountable: Depository.new
    timestamp = Time.zone.parse("2026-05-05 12:00:00")

    entries = 13.times.map do |index|
      create_transaction(
        account: account,
        name: "May 05 Transaction #{index + 1}",
        amount: 100 + index,
        date: Date.new(2026, 5, 5),
        created_at: timestamp,
        updated_at: timestamp
      )
    end

    expected_entry_ids = Entry.where(id: entries.map(&:id)).reverse_chronological.pluck(:id).map(&:to_s)

    get transactions_url(page: 1, per_page: 10)
    assert_response :success
    page_1_entry_ids = rendered_entry_ids

    get transactions_url(page: 2, per_page: 10)
    assert_response :success
    page_2_entry_ids = rendered_entry_ids

    assert_equal expected_entry_ids.first(10), page_1_entry_ids
    assert_equal expected_entry_ids.drop(10), page_2_entry_ids
    assert_empty page_1_entry_ids & page_2_entry_ids
    assert_equal expected_entry_ids, page_1_entry_ids + page_2_entry_ids
  end

  test "calls Transaction::Search totals method with correct search parameters" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

    create_transaction(account: account, amount: 100)

    search = Transaction::Search.new(family)
    totals = OpenStruct.new(
      count: 1,
      excluded_scheduled_count: 0,
      transfer_count: 0,
      expense_money: Money.new(10000, "USD"),
      income_money: Money.new(0, "USD"),
      transfer_inflow_money: Money.new(0, "USD"),
      transfer_outflow_money: Money.new(0, "USD")
    )

    Transaction::Search.expects(:new).with(family, filters: {}, accessible_account_ids: [ account.id ]).returns(search)
    search.expects(:totals).once.returns(totals)

    get transactions_url
    assert_response :success
  end

  test "calls Transaction::Search totals method with filtered search parameters" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    category = family.categories.create! name: "Food", color: "#ff0000"

    create_transaction(account: account, amount: 100, category: category)

    search = Transaction::Search.new(family, filters: { "categories" => [ "Food" ], "types" => [ "expense" ] })
    totals = OpenStruct.new(
      count: 1,
      excluded_scheduled_count: 0,
      transfer_count: 0,
      expense_money: Money.new(10000, "USD"),
      income_money: Money.new(0, "USD"),
      transfer_inflow_money: Money.new(0, "USD"),
      transfer_outflow_money: Money.new(0, "USD")
    )

    Transaction::Search.expects(:new).with(family, filters: { "categories" => [ "Food" ], "types" => [ "expense" ] }, accessible_account_ids: [ account.id ]).returns(search)
    search.expects(:totals).once.returns(totals)

    get transactions_url(q: { categories: [ "Food" ], types: [ "expense" ] })
    assert_response :success
  end

  test "shows inflow/outflow labels when filtering by transfers only" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

    create_transaction(account: account, amount: 100)

    search = Transaction::Search.new(family, filters: { "types" => [ "transfer" ] })
    totals = OpenStruct.new(
      count: 2,
      excluded_scheduled_count: 0,
      transfer_count: 2,
      expense_money: Money.new(0, "USD"),
      income_money: Money.new(0, "USD"),
      transfer_inflow_money: Money.new(5000, "USD"),
      transfer_outflow_money: Money.new(3000, "USD")
    )

    Transaction::Search.expects(:new).with(family, filters: { "types" => [ "transfer" ] }, accessible_account_ids: [ account.id ]).returns(search)
    search.expects(:totals).once.returns(totals)

    get transactions_url(q: { types: [ "transfer" ] })
    assert_response :success
    assert_select "#total-income", text: totals.transfer_inflow_money.format
    assert_select "#total-expense", text: totals.transfer_outflow_money.format
  end

  test "keeps inflow/outflow labels when every matching transfer is excluded" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    create_transaction(account: account, amount: -100, kind: "funds_movement", excluded: true)

    get transactions_url(q: { types: [ "transfer" ] })

    assert_response :success
    assert_select "#total-transactions", text: "1"
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.inflow")
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.outflow")
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.income"), count: 0
    assert_select "#total-income", text: Money.new(0, "USD").format
  end

  test "keeps income/expenses labels when the only non-transfer entry is excluded" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    create_transaction(account: account, amount: 80, kind: "standard", excluded: true)
    create_transaction(account: account, amount: -100, kind: "funds_movement")

    get transactions_url

    assert_response :success
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.income")
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.expenses")
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.inflow"), count: 0
  end

  test "keeps income/expenses labels when the search matches nothing" do
    family = families(:empty)
    sign_in users(:empty)
    family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new

    get transactions_url(q: { types: [ "transfer" ] })

    assert_response :success
    assert_select "#total-transactions", text: "0"
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.income")
    assert_select "p.text-secondary", text: I18n.t("transactions.summary.inflow"), count: 0
  end

  test "unlock clears protection flags on user-modified entry" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    entry = create_transaction(account: account, amount: 100)
    transaction = entry.entryable

    # Mark as protected with locked_attributes on both entry and entryable
    entry.update!(user_modified: true, locked_attributes: { "date" => Time.current.iso8601 })
    transaction.update!(locked_attributes: { "category_id" => Time.current.iso8601 })

    assert entry.reload.protected_from_sync?

    post unlock_transaction_path(transaction)

    assert_redirected_to transactions_path
    assert_equal "Entry unlocked. It may be updated on next sync.", flash[:notice]

    entry.reload
    assert_not entry.user_modified?
    assert_empty entry.locked_attributes, "Entry locked_attributes should be cleared"
    assert_empty entry.entryable.locked_attributes, "Transaction locked_attributes should be cleared"
    assert_not entry.protected_from_sync?
  end

  test "unlock clears import_locked flag" do
    family = families(:empty)
    sign_in users(:empty)
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    entry = create_transaction(account: account, amount: 100)
    transaction = entry.entryable

    # Mark as import locked
    entry.update!(import_locked: true)

    assert entry.reload.protected_from_sync?

    post unlock_transaction_path(transaction)

    assert_redirected_to transactions_path
    entry.reload
    assert_not entry.import_locked?
    assert_not entry.protected_from_sync?
  end

  test "index preloads transfer counterparty entry and account to avoid N+1" do
    family = @user.family
    from_account = family.accounts.visible.first
    to_account = family.accounts.create!(
      name: "Transfer Counterparty",
      currency: family.currency,
      balance: 0,
      accountable: Depository.new
    )

    transfers = 6.times.map do |i|
      create_transfer(
        from_account: from_account,
        to_account: to_account,
        amount: 25 + i,
        date: Date.current - i.days
      )
    end

    queries = capture_sql_queries do
      # per_page must fit all transfer legs + fixtures so assertions below
      # actually exercise the transfer render path this preload protects.
      get transactions_url(per_page: 50)
    end

    assert_response :success

    # Index dedupes transfers to the outflow side; assert those rows rendered so
    # the SQL assertions below actually exercise Transfer#to_account.
    rendered_ids = rendered_entry_ids
    transfers.each do |transfer|
      assert_includes rendered_ids, transfer.outflow_transaction.entry.id.to_s,
                      "Expected transfer outflow entry to render on the index"
    end

    # Transfer#categorizable? / #payment? walk to_account via
    # transfer.inflow_transaction.entry.account. Without nested includes those
    # become one lookup triad per transfer row during list render.
    # categorizable? also walks from_account via the outflow leg, which is only
    # loaded through the inverse_of on Transaction::Transferable; dropping it
    # makes the transactions.id assertion below fail.
    normalized_queries = queries.map { |sql| normalize_sql_query(sql) }
    assert_empty single_record_lookups(normalized_queries, table: "transactions", column: "id"),
                 "Expected transfer counterparty transactions to be preloaded"
    assert_empty single_record_lookups(normalized_queries, table: "entries", column: "entryable_id"),
                 "Expected transfer counterparty entries to be preloaded"
    assert_empty single_record_lookups(normalized_queries, table: "accounts", column: "id"),
                 "Expected transfer counterparty accounts to be preloaded"
  end

  test "reconcile is unavailable when manual reconciliation is disabled" do
    manual_account = accounts(:depository)
    entry = create_transaction(account: manual_account, amount: 50)

    patch reconcile_transaction_path(entry.transaction)

    assert_response :not_found
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile cycles through unreconciled -> cleared -> reconciled -> unreconciled on a manual account" do
    @user.family.update!(manual_reconciliation: true)
    manual_account = accounts(:depository)
    assert manual_account.manual?, "fixture precondition: depository account must be manual"

    entry = create_transaction(account: manual_account, amount: 50)
    assert_equal "unreconciled", entry.reconciled_status

    patch reconcile_transaction_path(entry.transaction)
    assert_redirected_to transactions_path
    assert_equal "cleared", entry.reload.reconciled_status
    assert_equal "Marked as Cleared", flash[:notice]

    patch reconcile_transaction_path(entry.transaction)
    assert_equal "reconciled", entry.reload.reconciled_status

    patch reconcile_transaction_path(entry.transaction)
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile records a debug log entry when the status update fails" do
    @user.family.update!(manual_reconciliation: true)
    manual_account = accounts(:depository)
    entry = create_transaction(account: manual_account, amount: 50)
    Entry.any_instance.stubs(:advance_reconciled_status!).raises(ActiveRecord::RecordInvalid.new(entry))

    assert_difference -> { DebugLogEntry.where(category: "reconciliation", level: "error").count }, 1 do
      patch reconcile_transaction_path(entry.transaction)
    end

    assert_redirected_to transactions_path
    assert_equal I18n.t("transactions.reconcile.failure"), flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status

    log_entry = DebugLogEntry.order(:created_at).last
    assert_equal "TransactionsController#reconcile", log_entry.source
    assert_equal @user.family, log_entry.family
    assert_equal @user, log_entry.user
    assert_equal manual_account, log_entry.account
    assert_equal entry.transaction.id.to_s, log_entry.metadata["transaction_id"]
    assert_equal entry.id, log_entry.metadata["entry_id"]
  end

  test "reconcile is rejected for accounts with a live bank sync connection" do
    @user.family.update!(manual_reconciliation: true)
    linked_account = accounts(:connected)
    assert_not linked_account.manual?, "fixture precondition: connected account must not be manual"

    entry = create_transaction(account: linked_account, amount: 50)

    patch reconcile_transaction_path(entry.transaction)

    assert_redirected_to transactions_path
    assert_equal "Reconciliation status only applies to manually-entered accounts (no bank sync)", flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  # The badge used to render for any manual account, so a read_only share got a
  # control the action refuses -- the click redirected back with an alert and
  # the status never moved. Reconciling needs write access, not annotate access.
  test "reconcile is rejected on a manual account shared with read-only access" do
    @user.family.update!(manual_reconciliation: true)
    read_only_account = accounts(:credit_card)
    assert read_only_account.manual?, "fixture precondition: credit_card account must be manual"

    entry = create_transaction(account: read_only_account, amount: 75)

    sign_in users(:family_member)
    patch reconcile_transaction_path(entry.transaction)

    assert_redirected_to account_path(read_only_account)
    assert_equal "You don't have permission to manage this account", flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile is not accessible for another family's transaction" do
    @user.family.update!(manual_reconciliation: true)
    other_family = families(:empty)
    other_account = other_family.accounts.create!(name: "Other family manual account", balance: 0, currency: "USD", accountable: Depository.new)
    other_entry = create_transaction(account: other_account, amount: 25)

    patch reconcile_transaction_path(other_entry.transaction)

    assert_response :not_found
    assert_equal "unreconciled", other_entry.reload.reconciled_status
  end

  test "index caches uncategorized_count and projected_recurring across requests" do
    # Test environment uses null_store; swap in a memory store so the cache
    # actually persists between the two requests below.
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    get transactions_url
    assert_response :success

    queries = capture_sql_queries { get transactions_url }
    assert_response :success

    # uncategorized_transactions is a scope (joins/wheres), so its name never
    # appears in the generated SQL -- match the COUNT query it produces instead.
    assert_empty queries.select { |q| q =~ /SELECT COUNT/i && q =~ /category_id.*IS NULL/i },
      "second request with unchanged data should reuse the cached uncategorized count"
    # Building the cache key itself still runs small COUNT/MAX queries against
    # recurring_transactions (Family#recurring_transactions_version and
    # #recurring_transaction_merchants_version), so match the projection query
    # the cached block itself would run instead of the whole table name.
    assert_empty queries.grep(/next_expected_date/i),
      "second request with unchanged data should reuse the cached projected recurring lookup"
  ensure
    Rails.cache = original_cache
  end

  test "index uncategorized_count cache reflects new transactions immediately" do
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    get transactions_url
    initial_count = rendered_uncategorized_count

    account = @user.family.accounts.visible.first
    account.entries.create!(
      name: "New uncategorized transaction",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    get transactions_url
    updated_count = rendered_uncategorized_count

    assert_equal initial_count + 1, updated_count,
      "a new uncategorized transaction must be reflected without a stale cache read"
  ensure
    Rails.cache = original_cache
  end

  test "index uncategorized_count cache reflects categorizing a transaction immediately" do
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    entry = @user.family.accounts.visible.first.entries.create!(
      name: "Needs a category",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    get transactions_url
    initial_count = rendered_uncategorized_count

    entry.entryable.update!(category: categories(:food_and_drink))

    get transactions_url
    updated_count = rendered_uncategorized_count

    assert_equal initial_count - 1, updated_count,
      "categorizing a transaction must be reflected without a stale cache read"
  ensure
    Rails.cache = original_cache
  end

  test "index uncategorized_count cache is invalidated when account-share access is revoked" do
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    member = users(:family_member)
    share = account_shares(:depository_shared_with_member)
    share.account.entries.create!(
      name: "Uncategorized on shared account",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    sign_in member
    get transactions_url
    count_with_access = rendered_uncategorized_count
    assert_operator count_with_access, :>, 0,
      "the member should see the shared account's uncategorized transaction before revocation"

    share.destroy!

    get transactions_url
    count_after_revocation = rendered_uncategorized_count

    assert_operator count_after_revocation, :<, count_with_access,
      "revoking account-share access must not leave a stale cached count that still includes the now-inaccessible account"
  ensure
    Rails.cache = original_cache
  end

  test "index uncategorized_count leaves out read-only shared accounts" do
    sign_in users(:family_member)
    get transactions_url
    count_before = rendered_uncategorized_count

    accounts(:credit_card).entries.create!( # shared read_only with family_member
      name: "Uncategorized on read-only share",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )
    accounts(:depository).entries.create!( # shared full_control with family_member
      name: "Uncategorized on full-control share",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    get transactions_url
    assert_equal count_before + 1, rendered_uncategorized_count,
      "the categorize count should only include entries the member can categorize"
  end

  test "index uncategorized_count cache reflects deleting an uncategorized transaction immediately" do
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    entry = @user.family.accounts.visible.first.entries.create!(
      name: "Deleted while uncategorized",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    get transactions_url
    initial_count = rendered_uncategorized_count

    entry.destroy!

    get transactions_url
    updated_count = rendered_uncategorized_count

    assert_equal initial_count - 1, updated_count,
      "deleting an uncategorized transaction must not leave a stale cached count"
  ensure
    Rails.cache = original_cache
  end

  test "index uncategorized_count cache reflects disabling an account immediately" do
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    account = @user.family.accounts.visible.first
    account.entries.create!(
      name: "Uncategorized on account about to be disabled",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    get transactions_url
    initial_count = rendered_uncategorized_count
    assert_operator initial_count, :>, 0

    account.disable!

    get transactions_url
    updated_count = rendered_uncategorized_count

    assert_operator updated_count, :<, initial_count,
      "disabling an account must not leave a stale cached count that still includes its transactions"
  ensure
    Rails.cache = original_cache
  end

  test "index uncategorized_count cache is scoped per user, not just per family" do
    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    # family_member has no share on this account (see test/fixtures/account_shares.yml),
    # so only the admin can see its uncategorized transaction.
    accounts(:savings).entries.create!(
      name: "Admin-only uncategorized transaction",
      amount: 42,
      currency: "USD",
      date: Date.current,
      entryable: Transaction.new
    )

    get transactions_url
    admin_count = rendered_uncategorized_count
    assert_operator admin_count, :>, 0

    sign_in users(:family_member)
    get transactions_url
    member_count = rendered_uncategorized_count

    assert_not_equal admin_count, member_count,
      "a member without access to the admin-only account must not reuse the admin's cached uncategorized count"
  ensure
    Rails.cache = original_cache
  end

  test "category-only update does not sync the account" do
    assert_no_enqueued_jobs only: SyncJob do
      patch transaction_url(@entry), params: {
        entry: { entryable_attributes: { id: @entry.entryable_id, category_id: categories(:food_and_drink).id } }
      }
    end

    assert_equal categories(:food_and_drink).id, @entry.reload.entryable.category_id
  end

  test "amount update syncs the account" do
    assert_enqueued_with(job: SyncJob) do
      patch transaction_url(@entry), params: { entry: { amount: @entry.amount + 10 } }
    end
  end

  test "category and date updated together still sync the account" do
    assert_enqueued_with(job: SyncJob) do
      patch transaction_url(@entry), params: {
        entry: {
          date: @entry.date - 1.day,
          entryable_attributes: { id: @entry.entryable_id, category_id: categories(:food_and_drink).id }
        }
      }
    end
  end

  test "toggling a tag does not sync the account" do
    assert_no_enqueued_jobs only: SyncJob do
      patch tags_transaction_url(@entry), params: { toggle_tag_id: tags(:two).id }, as: :turbo_stream
    end
  end

  # --- Preview-gated compact / group_by_date / per_page ---

  test "preview per_page preference takes precedence over session stored value" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => false))
    family.accounts.each { |a| a.entries.delete_all }
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    25.times { |i| create_transaction(account: account, name: "Tx #{i}", amount: 100 + i, date: Date.current - i.days) }

    # store 50 in session while preview off (persists only to session)
    get transactions_url(per_page: 50)
    assert_response :success
    assert_select "select[name='per_page'] option[value='50'][selected]"

    # enable preview with pref 20 — should win over stored 50 when request has query params (bypasses restore redirect)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true, "transactions_per_page" => 20))

    get transactions_url(q: { search: "Tx" })
    assert_response :success
    assert_select "select[name='per_page'] option[value='20'][selected]"
    assert_equal 20, css_select("turbo-frame[id^='entry_']").count
  end

  test "pagination per-page select uses the shared options with an accessible name" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => false))
    family.accounts.each { |a| a.entries.delete_all }
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    create_transaction(account: account)

    get transactions_url(per_page: 50)

    assert_response :success
    assert_select "select[name='per_page'][aria-label='#{I18n.t("shared.pagination.per_page")}']", count: 1
    User::TRANSACTIONS_PER_PAGE_OPTIONS.each do |value|
      assert_select "select[name='per_page'] option[value='#{value}']", count: 1
    end
    assert_select "select[name='per_page'] option[selected][value='50']", count: 1
  end

  test "restore redirect prefers preview per_page preference over stale session value" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => false))
    family.accounts.each { |a| a.entries.delete_all }
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    5.times { |i| create_transaction(account: account, name: "Tx #{i}", amount: 100 + i, date: Date.current - i.days) }

    # Store a stale per_page=10 in the session while preview is off
    get transactions_url(per_page: 10)
    assert_response :success

    # User then changes "Transactions per page" to 50 in Appearance settings
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true, "transactions_per_page" => 50))

    # A plain visit (no query params) restores params — must carry 50, not the stale 10
    get transactions_url
    assert_response :redirect
    redirect_params = URI.decode_www_form(URI.parse(response.location).query.to_s).to_h
    assert_equal "50", redirect_params["per_page"]

    follow_redirect!
    assert_response :success
    assert_select "select[name='per_page'] option[value='50'][selected]"
    assert_equal 50, user.reload.transactions_per_page
  end

  test "per_page falls back to session when preview disabled ignores preference" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    family.accounts.each { |a| a.entries.delete_all }
    account = family.accounts.create! name: "Test", balance: 0, currency: "USD", accountable: Depository.new
    25.times { |i| create_transaction(account: account, name: "Tx #{i}", amount: 100 + i, date: Date.current - i.days) }

    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true, "transactions_per_page" => 10))
    get transactions_url(per_page: 30)
    assert_select "select[name='per_page'] option[value='30'][selected]"
    # now disable preview but keep pref 30 in DB — session still holds 30
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => false))
    # explicitly store 50 via session to prove it wins
    get transactions_url(per_page: 50)
    assert_select "select[name='per_page'] option[value='50'][selected]"
    # next request without param should stay at 50, not revert to pref 30
    get transactions_url(q: { search: "Tx" })
    assert_select "select[name='per_page'] option[value='50'][selected]"
  end

  test "per_page param persists to preference only when preview enabled and value allowed" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true))
    user.update!(preferences: user.preferences.merge("transactions_per_page" => nil))

    get transactions_url(per_page: 30)
    assert_response :success
    assert_equal 30, user.reload.transactions_per_page

    # non-allowed value (nearest would be 30) must not persist
    get transactions_url(per_page: 27)
    assert_response :success
    assert_equal 30, user.reload.transactions_per_page, "nearest allowed must not be persisted when not exact"

    # preview off — must not persist even when allowed
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => false))
    get transactions_url(per_page: 50)
    assert_response :success
    assert_equal 30, user.reload.transactions_per_page
  end

  test "restore redirect uses preference default when no stored per_page" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => true, "transactions_per_page" => 20))
    # seed session with q so should_restore_params? is true but per_page blank
    Current.session.update!(prev_transaction_page_params: { "q" => { "search" => "foo" }, "page" => "1", "per_page" => nil })

    get transactions_url
    assert_response :redirect
    assert_equal "20", Rack::Utils.parse_query(URI.parse(response.location).query)["per_page"]
  end

  test "restore redirect falls back to 50 when preview disabled and no stored per_page" do
    family = families(:empty)
    sign_in users(:empty)
    user = users(:empty)
    user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => false, "transactions_per_page" => 20))
    Current.session.update!(prev_transaction_page_params: { "q" => { "search" => "foo" }, "page" => "1", "per_page" => nil })

    get transactions_url
    assert_response :redirect
    assert_equal "50", Rack::Utils.parse_query(URI.parse(response.location).query)["per_page"]
  end

  test "index with ai_status=current renders the AI filter badge" do
    @entry.entryable.enrich_attribute(:category_id, categories(:income).id, source: "ai")

    get transactions_url(q: { ai_status: [ "current" ] })

    assert_response :success
    assert_select "#transaction-search-filters li p", text: "AI", count: 1
    assert_select "#entry_#{@entry.id}", count: 1
  end

  test "index with ai_status=history renders the AI history filter badge" do
    @entry.entryable.enrich_attribute(:category_id, categories(:income).id, source: "ai")
    @entry.entryable.update!(category: categories(:subcategory))

    get transactions_url(q: { ai_status: [ "history" ] })

    assert_response :success
    assert_select "#transaction-search-filters li p", text: "AI history", count: 1
    assert_select "#entry_#{@entry.id}", count: 1
  end

  test "index with ai_status=current excludes history-only transactions" do
    @entry.entryable.enrich_attribute(:category_id, categories(:income).id, source: "ai")
    @entry.entryable.update!(category: categories(:subcategory))

    get transactions_url(q: { ai_status: [ "current" ] })

    assert_response :success
    assert_select "#transaction-search-filters li p", text: "AI", count: 1
    assert_select "#entry_#{@entry.id}", count: 0
  end

  test "index ignores unsupported ai_status values without rendering a badge" do
    get transactions_url(q: { ai_status: [ "bogus" ] })

    assert_response :success
    assert_select "#transaction-search-filters li", count: 0
    assert_no_match(/translation missing/, response.body)

    # The bogus value must be dropped entirely, not applied as a filter
    assert_select "#entry_#{@entry.id}", count: 1
  end

  test "clear_filter removes an ai_status value and redirects" do
    delete clear_filter_transactions_url(
      param_key: "ai_status",
      param_value: "current",
      q: { ai_status: [ "current" ] }
    )

    assert_response :redirect
    assert_includes response.location, "filter_cleared=1"
    assert_no_match(/ai_status/, response.location)
  end

  test "index says which currencies are left out of its totals" do
    family = @user.family
    family.accounts.create!(name: "KRW Savings", balance: 1_000_000, currency: "KRW", accountable: Depository.new)

    get transactions_path
    assert_response :ok

    assert_select "[data-testid='missing-exchange-rates']", text: /No exchange rate from KRW to USD is stored yet, so some totals may leave out amounts in KRW/
  end

  test "index with attachment_status=with lists only transactions that have a file" do
    @entry.entryable.attachments.attach(io: StringIO.new("invoice"), filename: "invoice.pdf", content_type: "application/pdf")

    get transactions_url(q: { attachment_status: [ "with" ] })

    assert_response :success
    assert_select "#transaction-search-filters li p", text: "With attachment", count: 1
    assert_select "#entry_#{@entry.id}", count: 1
  end

  test "index with attachment_status=without hides transactions that have a file" do
    @entry.entryable.attachments.attach(io: StringIO.new("invoice"), filename: "invoice.pdf", content_type: "application/pdf")

    get transactions_url(q: { attachment_status: [ "without" ] })

    assert_response :success
    assert_select "#transaction-search-filters li p", text: "Without attachment", count: 1
    assert_select "#entry_#{@entry.id}", count: 0
  end

  test "index names the account on an account_ids filter chip" do
    account = @entry.account

    get transactions_url(q: { account_ids: [ account.id ] })

    assert_response :success
    assert_select "#transaction-search-filters li p", text: account.name, count: 1
    assert_select "#transaction-search-filters li p", text: account.id, count: 0
  end

  test "index renders a blank account filter value without failing" do
    get transactions_url(q: { account_ids: [ "" ], accounts: [ "" ] })

    assert_response :success
  end

  test "index ignores unsupported attachment_status values without rendering a badge" do
    get transactions_url(q: { attachment_status: [ "bogus" ] })

    assert_response :success
    assert_select "#transaction-search-filters li", count: 0
    assert_select "#entry_#{@entry.id}", count: 1
  end

  test "clear_filter removes an attachment_status value and redirects" do
    delete clear_filter_transactions_url(
      param_key: "attachment_status",
      param_value: "without",
      q: { attachment_status: [ "without" ] }
    )

    assert_response :redirect
    assert_includes response.location, "filter_cleared=1"
    assert_no_match(/attachment_status/, response.location)
  end

  test "an unconfirmed auto-matched transfer keeps its category menu in the list" do
    outflow = create_transaction(account: accounts(:depository), amount: 500, name: "PENDING_MATCH_OUT").transaction
    inflow = create_transaction(account: accounts(:credit_card), amount: -500).transaction
    Transfer.create!(outflow_transaction: outflow, inflow_transaction: inflow)

    get transactions_url

    assert_response :success
    assert_select "##{dom_id(outflow, "category_menu_desktop")} [data-ds--popover-frame-id-value='category_dropdown']"
  end

  # A rule can change these fields while the drawer is open. Sharing a form
  # with another field would send the drawer's stale value back on the next
  # save of that field, undoing the rule's result and locking it.
  test "the drawer sends each field that rules can set in a form of its own" do
    rule_fields = %w[entry[name] entry[excluded] entry[entryable_attributes][category_id] entry[entryable_attributes][merchant_id] entry[entryable_attributes][tag_ids][]]
    form_meta = %w[authenticity_token _method grouped view_ctx is_filtered entry[entryable_attributes][id]]

    get transaction_url(@entry), headers: { "Turbo-Frame" => "drawer" }
    assert_response :success

    seen = css_select("form[action='#{transaction_path(@entry)}']").filter_map do |form|
      names = form.css("input[name], select[name], textarea[name]").reject { |field| field["disabled"] }.map { |field| field["name"] }.uniq - form_meta
      next if (names & rule_fields).empty?

      assert_equal 1, names.size, "#{names.inspect} share one form"
      names.first
    end

    assert_equal rule_fields.sort, seen.sort
    # Leaving the name field untouched must not send its stale value either.
    assert_select "input[name='entry[name]'][data-autosubmit-trigger-event=change]"
  end

  test "transaction drawer shows auto-categorization provenance" do
    @entry.entryable.enrich_attribute(:category_id, categories(:income).id, source: "ai")

    get transaction_url(@entry), headers: { "Turbo-Frame" => "drawer" }

    assert_response :success
    assert_select "[data-testid='category-provenance']"
    assert_match(/Assigned &quot;Income&quot; by AI .* ago\./, response.body)
  end

  test "transaction drawer labels bayes provenance as Bayes" do
    @entry.entryable.enrich_attribute(:category_id, categories(:income).id, source: "bayes")

    get transaction_url(@entry), headers: { "Turbo-Frame" => "drawer" }

    assert_response :success
    assert_select "[data-testid='category-provenance'] span[title=?]", "Bayes"
    assert_match(/Assigned &quot;Income&quot; by the local Bayes classifier .* ago\./, response.body)
  end

  test "transaction drawer shows history for a category returned to a superseded claim" do
    @entry.entryable.enrich_attribute(:category_id, categories(:income).id, source: "ai")
    @entry.entryable.update!(category: categories(:subcategory))
    @entry.entryable.update!(category: categories(:income))

    get transaction_url(@entry), headers: { "Turbo-Frame" => "drawer" }

    assert_response :success
    assert_select "[data-testid='category-provenance'] span[title=?]", "AI history"
    assert_includes response.body, "The category was changed afterwards."
  end

  test "failed update re-render keeps explicit view_ctx/is_filtered hidden fields" do
    patch transaction_url(@entry), params: {
      view_ctx: "account",
      is_filtered: "1",
      entry: {
        name: "",
        entryable_attributes: { id: @entry.entryable_id }
      }
    }

    assert_response :unprocessable_entity
    assert_select "input[type='hidden'][name='view_ctx'][value='account']", minimum: 1
    assert_select "input[type='hidden'][name='is_filtered'][value='1']", minimum: 1
  end

  test "show drawer renders explicit view_ctx/is_filtered hidden fields" do
    get transaction_url(@entry, view_ctx: "account", is_filtered: "1")

    assert_response :success
    assert_select "form[action='#{transaction_path(@entry)}']:has(input[name='_method'][value='patch'])", minimum: 5 do |forms|
      forms.each do |form|
        assert_select form, "input[type='hidden'][name='view_ctx'][value='account']", count: 1
        assert_select form, "input[type='hidden'][name='is_filtered'][value='1']", count: 1
      end
    end
    assert_select "input#view_ctx", count: 0
    assert_select "input#is_filtered", count: 0
  end

  private
    def create_immediate_rule
      @user.family.rules.create!(
        name: "Immediate", resource_type: "transaction", active: true, apply_immediately: true,
        conditions: [ Rule::Condition.new(condition_type: "transaction_name", operator: "like", value: "Renamed") ],
        actions: [ Rule::Action.new(action_type: "set_transaction_category", value: categories(:food_and_drink).id) ]
      )
    end

    # The Allocator's two-key advisory lock on this entry, held by this session.
    def entry_lock_held?(entry)
      ActiveRecord::Base.connection.select_value(ActiveRecord::Base.sanitize_sql_array([ <<~SQL, RecurringTransaction::Allocator::ENTRY_LOCK_NAMESPACE, RecurringTransaction::Allocator.entry_lock_id(entry) ]))
        SELECT EXISTS (
          SELECT 1 FROM pg_locks
          WHERE locktype = 'advisory' AND pid = pg_backend_pid() AND granted
            AND classid = ? AND objid = ? AND objsubid = 2
        )
      SQL
    end

    def rendered_entry_ids
      css_select("turbo-frame[id^='entry_']").map { |node| node["id"].delete_prefix("entry_") }
    end

    # Extracts the entry-row turbo-stream's inner HTML from an update response,
    # so compact-row rendering (e.g. the running-balance column) can be asserted.
    def turbo_stream_row_html(entry)
      doc = Nokogiri::HTML::Document.parse(response.body)
      stream = doc.css("turbo-stream[action='replace']").find { |s| s["target"] == dom_id(entry) }
      assert stream.present?, "Expected a turbo-stream replacing the entry row"
      stream.to_html
    end

    def normalize_sql_query(sql)
      sql.to_s.squish.gsub(/[`"]/, "").downcase
    end

    # The "Categorize (N)" menu item only renders when @uncategorized_count
    # is positive, so an absent match means the count is 0.
    def rendered_uncategorized_count
      match = response.body.match(/Categorize \((\d+)\)/)
      match ? match[1].to_i : 0
    end

    # Per-row lazy loads use `column = ?`. Do not treat `IN (...)` as lazy
    # loads — ActiveRecord nested preloads also use single-value IN when only
    # one associated record is needed (e.g. one counterparty account).
    def single_record_lookups(normalized_queries, table:, column:)
      pattern = /
        from\s+#{Regexp.escape(table)}\s+
        where\s+#{Regexp.escape(table)}\.#{Regexp.escape(column)}\s*=
      /x

      normalized_queries.grep(pattern)
    end

    def capture_sql_queries
      queries = []
      callback = lambda do |_name, _started, _finished, _unique_id, payload|
        next if payload[:cached]
        next if %w[SCHEMA TRANSACTION].include?(payload[:name])

        queries << payload[:sql].squish
      end

      ActiveSupport::Notifications.subscribed(callback, "sql.active_record") do
        yield
      end

      queries
    end
end
