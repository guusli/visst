require "test_helper"

class AccountsControllerTest < ActionDispatch::IntegrationTest
  include ActionView::RecordIdentifier
  include EntriesTestHelper

  setup do
    sign_in @user = users(:family_admin)
    @account = accounts(:depository)
  end

  test "should get index" do
    get accounts_url
    assert_response :success
    assert_select "p.ml-auto.privacy-sensitive"
  end

  test "index shows the empty state for a family with nothing to list, and not once it has a connection" do
    sign_in user = users(:empty)
    assert_empty user.family.accounts

    get accounts_url
    assert_response :success
    assert_includes response.body, I18n.t("accounts.empty.no_accounts")

    create_enable_banking_item(family: user.family)
    get accounts_url
    assert_response :success
    assert_not_includes response.body, I18n.t("accounts.empty.no_accounts")
  end

  test "account reconciliation indicator renders only on the account page" do
    create_transaction(account: @account, name: "Unreconciled", amount: 10)

    get account_url(@account)

    assert_response :success
    assert_not_includes response.body, I18n.t("accounts.reconciliation_indicator.needs_attention")

    @user.family.update!(manual_reconciliation: true)

    get account_url(@account)

    assert_response :success
    assert_equal 1, response.body.scan(I18n.t("accounts.reconciliation_indicator.needs_attention")).size

    get accounts_url

    assert_response :success
    assert_not_includes response.body, I18n.t("accounts.reconciliation_indicator.needs_attention")

    get root_url

    assert_response :success
    assert_not_includes response.body, I18n.t("accounts.reconciliation_indicator.needs_attention")
  end

  # Opening the account groups makes the list scroll; reserving the scrollbar's
  # space keeps the sidebar from shifting sideways when it appears.
  test "the sidebar keeps room for its scrollbar" do
    get root_url

    assert_select "#sidebar-scroll[class*='[scrollbar-gutter:stable]']"
  end

  test "show points an unmatched transaction with a counterpart to the transfer matcher" do
    outflow = create_transaction(account: @account, name: "Hint outflow", amount: 500, date: Date.current)
    create_transaction(account: accounts(:credit_card), name: "Hint inflow", amount: -500, date: Date.current)

    get account_url(@account)

    assert_response :success
    assert_select "a[href='#{new_transaction_transfer_match_path(outflow)}']", text: I18n.t("transactions.transaction.transfer_hint")
  end

  test "show filters account activity to uncategorized transactions" do
    uncategorized = create_transaction(account: @account, name: "Uncategorized Filter Target", category: nil)
    categorized = create_transaction(account: @account, name: "Categorized Filter Decoy", category: categories(:food_and_drink))

    get account_url(@account, q: { categories: [ Category::UNCATEGORIZED_FILTER_VALUE ] })

    assert_response :success
    assert_match uncategorized.name, response.body
    assert_no_match categorized.name, response.body
  end

  test "index delegates whole-row account clicks to the account link" do
    get accounts_url

    assert_response :success
    doc = Nokogiri::HTML::Document.parse(response.body)
    row = doc.at_css("turbo-frame##{dom_id(@account)} [data-controller='clickable-row']")
    account_link = row.at_css("a[data-clickable-row-target='link']")

    assert_equal "click->clickable-row#open", row["data-action"]
    assert_equal account_path(@account), account_link["href"]
  end

  test "index shows the excluded-from-reports indicator with its explanation" do
    @account.update!(exclude_from_reports: true)

    get accounts_url

    assert_response :success
    doc = Nokogiri::HTML::Document.parse(response.body)
    frame = doc.at_css("turbo-frame##{dom_id(@account)}")
    text = I18n.t("accounts.account.excluded_from_reports_indicator")
    panel = frame.css("[role='tooltip']").find { |node| node.text.strip == text }
    assert panel, "expected a tooltip panel with the indicator text"
    assert_nil panel.at_css("svg"), "the tooltip panel should show text, not the icon"

    trigger = frame.at_css("[aria-describedby='#{panel["id"]}']")
    assert_equal "button", trigger.name
    assert_equal eye_off_icon_paths, trigger.css("svg path").map { |path| path["d"] }, "the trigger should be the eye-off icon"
  end

  test "index omits the excluded-from-reports indicator for included accounts" do
    @account.update!(exclude_from_reports: false)

    get accounts_url

    assert_response :success
    frame = Nokogiri::HTML::Document.parse(response.body).at_css("turbo-frame##{dom_id(@account)}")
    text = I18n.t("accounts.account.excluded_from_reports_indicator")
    assert_empty frame.css("[role='tooltip']").select { |node| node.text.strip == text }
    assert_not_includes frame.text, text
  end

  # The default trail ends on "Accounts", which is never a link, so an account's
  # page had no way back to the accounts list.
  # A connection's card is shown to a member as soon as ONE of its accounts is
  # shared with them, so it must list only the accounts they may see.
  test "a partially shared member sees only their account on a bank connection" do
    item = create_enable_banking_item
    shared, unshared = link_two_accounts_to(item)

    sign_in users(:family_member)
    get accounts_url

    assert_response :success
    assert_select "##{dom_id(item)}"
    assert_select "turbo-frame##{dom_id(shared)}", count: 1
    assert_select "turbo-frame##{dom_id(unshared)}", count: 0
    assert_not_includes response.body, unshared.name
  end

  test "an admin sees every account on a bank connection" do
    shared, unshared = link_two_accounts_to(create_enable_banking_item)

    get accounts_url

    assert_response :success
    assert_select "turbo-frame##{dom_id(shared)}", count: 1
    assert_select "turbo-frame##{dom_id(unshared)}", count: 1
  end

  test "only a viewer of the whole connection sees account names in its sync summary" do
    item = create_enable_banking_item
    _shared, unshared = link_two_accounts_to(item)
    item.syncs.create!(status: "completed", sync_stats: {
      "tx_seen" => 1, "tx_skipped" => 1,
      "skip_details" => [ { "name" => "Secret Txn 235", "reason" => "excluded", "account_name" => unshared.name } ],
      "total_errors" => 1,
      "errors" => [ { "name" => unshared.name, "message" => "Import failed 235" } ]
    })

    get accounts_url
    assert_includes response.body, "Secret Txn 235"

    sign_in users(:family_member)
    get accounts_url

    assert_response :success
    assert_not_includes response.body, unshared.name
    assert_not_includes response.body, "Secret Txn 235"
  end

  test "show links the Accounts crumb back to the accounts list" do
    get account_url(@account)

    assert_response :success
    assert_select "[data-breadcrumbs] a[href=?]", accounts_path, text: I18n.t("breadcrumbs.accounts")
    assert_select "[data-breadcrumbs] > span:last-child", text: @account.name
  end

  test "the accounts list itself stays the unlinked current crumb" do
    get accounts_url

    assert_response :success
    assert_select "[data-breadcrumbs] a[href=?]", accounts_path, count: 0
    assert_select "[data-breadcrumbs] > span:last-child", text: I18n.t("breadcrumbs.accounts")
  end

  test "should get show" do
    get account_url(@account)
    assert_response :success
  end

  test "show has no account status for a healthy account" do
    get account_url(@account)

    assert_response :success
    assert_select "[data-testid='account-health-status']", count: 0
  end

  test "a member sees the status of an account shared with them" do
    @account.syncs.create!(status: :failed, failed_at: 1.hour.ago)
    sign_in users(:family_member)

    get account_url(@account)

    assert_response :success
    assert_select "[data-testid='account-health-status']", text: /#{I18n.t("accounts.health_status.sync_failed.message")}/
  end

  test "show renders the scheduled balance tooltip when a scheduled transaction exists" do
    create_transaction(account: @account, amount: 200, date: 3.days.from_now.to_date)

    get account_url(@account)

    assert_response :success
    assert_select "[data-controller='DS--tooltip']"
  end

  test "show renders the balance chart as drag-selectable for a custom date range" do
    get account_url(@account)

    assert_response :success
    assert_select "#lineChart[data-time-series-chart-selectable-value='true']"
  end

  test "show honors a custom start_date/end_date range" do
    start_date = 15.days.ago.to_date
    end_date = Date.current

    get account_url(@account), params: { start_date: start_date.to_s, end_date: end_date.to_s }

    assert_response :success
    # If the params were ignored, the user's default preset would render as the
    # checked option instead of the custom row.
    assert_select "a[role='menuitemradio'][aria-checked='true'][href*='period=']", count: 0
    assert_select "a[role='menuitemradio'][aria-checked='true'][href*='start_date=']", count: 1
  end

  test "the activity filter menu offers the same filters as transactions except the account tab" do
    get activity_filters_account_url(@account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }

    assert_response :success
    assert_select "turbo-frame#account-activity-filter-menu"
    # The account search applies no attachment filter, so the menu leaves it out.
    assert_select "#transaction-filters-menu button[data-id=?]", "attachment_filter", count: 0
    assert_select "#transaction-filters-menu button[data-id=?]", "account_filter", count: 0
    assert_select "#transaction-filters-menu button[data-id=?]", "category_filter", count: 1
    assert_select "#transaction-filters-menu button[data-id=?]", "tag_filter", count: 1
    assert_select "#transaction-filters-menu button[data-id=?]", "merchant_filter", count: 1
    assert_select "#transaction-filters-menu button[data-id=?]", "type_filter", count: 1
  end

  test "show filters activity by category and excludes non-Transaction entries" do
    categorized = create_transaction(name: "Categorized", amount: 50, account: @account, category: categories(:food_and_drink))
    uncategorized = create_transaction(name: "Uncategorized", amount: 60, account: @account)
    valuation = @account.entries.create!(
      name: "Balance update", date: 1.day.ago.to_date, amount: 1000, currency: "USD", entryable: Valuation.new
    )

    get account_url(@account), params: { q: { categories: [ "Food & Drink" ] } }

    assert_response :success
    assert_select "##{dom_id(categorized)}"
    assert_select "##{dom_id(uncategorized)}", count: 0
    assert_select "##{dom_id(valuation)}", count: 0
  end

  test "activity filter menu carries no account_ids or active_accounts_only field, which the account page does not accept" do
    params = { q: { account_ids: [ accounts(:credit_card).id ], active_accounts_only: "false" } }

    get account_url(@account), params: params
    assert_response :success
    assert_select "input[name='q[account_ids][]']", count: 0
    assert_select "input[name='q[active_accounts_only]']", count: 0

    get activity_filters_account_url(@account), params: params, headers: { "Turbo-Frame" => "account-activity-filter-menu" }
    assert_response :success
    assert_select "#transaction-filters-menu"
    assert_select "input[name='q[account_ids][]']", count: 0
    assert_select "input[name='q[active_accounts_only]']", count: 0
  end

  test "show filters activity by reconciliation status on a manual account" do
    @user.family.update!(manual_reconciliation: true)
    cleared = create_transaction(name: "Cleared", amount: 50, account: @account)
    cleared.update!(reconciled_status: "cleared")
    unreconciled = create_transaction(name: "Unreconciled", amount: 60, account: @account)

    get account_url(@account), params: { q: { reconcile_status: [ "cleared" ] } }

    assert_response :success
    assert_select "##{dom_id(cleared)}"
    assert_select "##{dom_id(unreconciled)}", count: 0

    get activity_filters_account_url(@account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }
    assert_select "#transaction-filters-menu button[data-id=?]", "reconcile_status_filter"
  end

  test "show hides the reconciliation filter on a synced account and drops the param" do
    @user.family.update!(manual_reconciliation: true)
    synced_account = accounts(:connected)
    entry = create_transaction(name: "Synced entry", amount: 50, account: synced_account)

    get account_url(synced_account), params: { q: { reconcile_status: [ "unreconciled" ] } }

    assert_response :success
    assert_select "##{dom_id(entry)}"

    get activity_filters_account_url(synced_account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }, params: { q: { reconcile_status: [ "unreconciled" ] } }
    assert_select "#transaction-filters-menu button[data-id=?]", "reconcile_status_filter", count: 0
    assert_select "#transaction-filters-menu button[data-id=?]", "category_filter", count: 1
  end

  test "reconcile_all marks every transaction on a manual account and keeps statement data" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    first = create_transaction(account: account, name: "First", amount: 10)
    second = create_transaction(account: account, name: "Second", amount: 20)
    valuation = create_valuation(account: account, date: 2.days.ago.to_date)
    other_account_entry = create_transaction(account: accounts(:credit_card), name: "Other account")
    reconciled_at = 2.days.ago.change(usec: 0)
    first.update_columns(reconciled_at: reconciled_at)

    patch reconcile_all_account_url(account), params: { reconciled_status: "reconciled" }

    assert_redirected_to account_url(account)
    assert_equal I18n.t("accounts.reconcile_all.success", count: 2, status: I18n.t("transactions.reconcile.statuses.reconciled")), flash[:notice]
    assert_equal %w[reconciled reconciled], [ first, second ].map { |entry| entry.reload.reconciled_status }
    assert_equal reconciled_at, first.reload.reconciled_at
    assert_equal "unreconciled", valuation.reload.reconciled_status
    assert_equal "unreconciled", other_account_entry.reload.reconciled_status
  end

  test "reconcile_all rejects a synced account" do
    @user.family.update!(manual_reconciliation: true)
    account = accounts(:connected)
    entry = create_transaction(account: account, name: "Synced")

    patch reconcile_all_account_url(account), params: { reconciled_status: "reconciled" }

    assert_redirected_to account_url(account)
    assert_equal I18n.t("accounts.reconcile_all.not_manual_account"), flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile_all rejects an unknown status" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    entry = create_transaction(account: account, name: "Untouched")

    patch reconcile_all_account_url(account), params: { reconciled_status: "bogus" }

    assert_redirected_to account_url(account)
    assert_equal I18n.t("accounts.reconcile_all.invalid_status"), flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile_all returns not found when manual reconciliation is disabled" do
    account = create_manual_account
    entry = create_transaction(account: account, name: "Untouched")

    patch reconcile_all_account_url(account), params: { reconciled_status: "reconciled" }

    assert_response :not_found
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile_all requires write permission" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    entry = create_transaction(account: account, name: "Untouched")
    member = users(:family_member)
    account.account_shares.create!(user: member, permission: "read_only")

    sign_in member
    patch reconcile_all_account_url(account), params: { reconciled_status: "reconciled" }

    assert_redirected_to account_url(account)
    assert_equal I18n.t("accounts.not_authorized"), flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "show offers bulk reconciliation only on an eligible manual account" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    create_transaction(account: account, name: "Transaction")

    get account_url(account)

    assert_response :success
    assert_select "[data-testid='account-menu']" do
      assert_select "button", text: /#{I18n.t("accounts.show.menu.reconcile_all.unreconciled")}/
      assert_select "button", text: /#{I18n.t("accounts.show.menu.reconcile_all.cleared")}/
      assert_select "button", text: /#{I18n.t("accounts.show.menu.reconcile_all.reconciled")}/
    end
    assert_select "form[action=?]", reconcile_all_account_path(account, reconciled_status: "reconciled")
  end

  test "show hides bulk reconciliation without the family setting" do
    account = create_manual_account
    create_transaction(account: account, name: "Transaction")

    get account_url(account)

    assert_response :success
    assert_select "form[action=?]", reconcile_all_account_path(account, reconciled_status: "reconciled"), count: 0
  end

  test "show hides bulk reconciliation on a synced account" do
    @user.family.update!(manual_reconciliation: true)
    account = accounts(:connected)
    create_transaction(account: account, name: "Synced")

    get account_url(account)

    assert_response :success
    assert_select "form[action=?]", reconcile_all_account_path(account, reconciled_status: "reconciled"), count: 0
  end

  test "show hides bulk reconciliation on an account without transactions" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account

    get account_url(account)

    assert_response :success
    assert_select "form[action=?]", reconcile_all_account_path(account, reconciled_status: "reconciled"), count: 0
  end

  test "show hides bulk reconciliation from a read-only share" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    create_transaction(account: account, name: "Transaction")
    member = users(:family_member)
    account.account_shares.create!(user: member, permission: "read_only")

    sign_in member
    get account_url(account)

    assert_response :success
    assert_select "form[action=?]", reconcile_all_account_path(account, reconciled_status: "reconciled"), count: 0
  end

  test "reconcile_all allows a member with full_control" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    entry = create_transaction(account: account, name: "Shared")
    member = users(:family_member)
    account.account_shares.create!(user: member, permission: "full_control")

    sign_in member
    patch reconcile_all_account_url(account), params: { reconciled_status: "cleared" }

    assert_redirected_to account_url(account)
    assert_equal "cleared", entry.reload.reconciled_status
  end

  test "reconcile_all treats a missing status as invalid" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    entry = create_transaction(account: account, name: "Untouched")

    patch reconcile_all_account_url(account)

    assert_redirected_to account_url(account)
    assert_equal I18n.t("accounts.reconcile_all.invalid_status"), flash[:alert]
    assert_equal "unreconciled", entry.reload.reconciled_status
  end

  test "reconcile_all reports zero updates for an account without transactions" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account

    patch reconcile_all_account_url(account), params: { reconciled_status: "cleared" }

    assert_redirected_to account_url(account)
    assert_equal I18n.t("accounts.reconcile_all.success", count: 0, status: I18n.t("transactions.reconcile.statuses.cleared")), flash[:notice]
  end

  test "reconcile_all does not reach an account in another family" do
    @user.family.update!(manual_reconciliation: true)
    other_account = Account.create!(
      family: families(:inactive_trial),
      name: "Someone else's account",
      balance: 0,
      currency: "USD",
      accountable: Depository.new
    )

    patch reconcile_all_account_url(other_account), params: { reconciled_status: "reconciled" }

    assert_response :not_found
  end

  test "show hides bulk reconciliation on an account with only valuations" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    create_valuation(account: account, date: 2.days.ago.to_date)

    get account_url(account)

    assert_response :success
    assert_select "form[action=?]", reconcile_all_account_path(account, reconciled_status: "reconciled"), count: 0
  end

  test "the bulk reconciliation items carry a confirmation" do
    @user.family.update!(manual_reconciliation: true)
    account = create_manual_account
    create_transaction(account: account, name: "Transaction")

    get account_url(account)

    assert_response :success
    Entry.reconciled_statuses.each_key do |status|
      assert_select "form[action=?] button[data-turbo-confirm]",
                    reconcile_all_account_path(account, reconciled_status: status)
    end
  end

  test "show hides balance updates on a linked account by default" do
    account = accounts(:connected)
    transaction = create_transaction(account: account, name: "Linked Transaction")
    balance_update = create_valuation(account: account, date: 2.days.ago.to_date)

    get account_url(account)

    assert_response :success
    assert_select "##{dom_id(transaction)}"
    assert_select "##{dom_id(balance_update)}", count: 0

    get activity_filters_account_url(account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }
    assert_select "#transaction-filters-menu button[data-id=?]", "balance_updates_filter", count: 1
    assert_select "input[type=checkbox][name=?]:not([checked])", "q[balance_updates]"
  end

  test "show lists balance updates on a linked account when the preference is on" do
    account = accounts(:connected)
    balance_update = create_valuation(account: account, date: 2.days.ago.to_date, name: "Manual balance update")
    @user.update_show_balance_updates(true)

    get account_url(account)

    assert_response :success
    assert_select "##{dom_id(balance_update)}", text: /Synced balance/
    assert_select "#account-activity-filters li", count: 0

    # Nothing left to switch in the filter: it shows as on, and points to Preferences.
    get activity_filters_account_url(account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }
    assert_select "input[type=checkbox][name=?][checked][disabled]", "q[balance_updates]"
  end

  test "the activity filter shows balance updates for one view without saving the preference" do
    account = accounts(:connected)
    balance_update = create_valuation(account: account, date: 2.days.ago.to_date)

    get account_url(account), params: { q: { balance_updates: "show", search: "Valuation" } }

    assert_response :success
    assert_select "##{dom_id(balance_update)}"
    assert_select "#account-activity-filters li", count: 2
    assert_select "#account-activity-filters li", text: /Synced balances/
    assert_not @user.reload.show_balance_updates?
  end

  test "clearing the balance updates badge hides them again and keeps the other filters" do
    account = accounts(:connected)

    delete clear_filter_account_url(account), params: {
      q: { balance_updates: "show", search: "Valuation" },
      param_key: "balance_updates",
      param_value: "show"
    }

    assert_redirected_to account_url(account, q: { search: "Valuation" }, page: nil, per_page: nil)
  end

  test "show lists balance updates on a manual account without offering the filter" do
    balance_update = create_valuation(account: @account, date: 2.days.ago.to_date)

    get account_url(@account)

    assert_response :success
    assert_select "##{dom_id(balance_update)}"

    get activity_filters_account_url(@account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }
    assert_select "#transaction-filters-menu", count: 1
    assert_select "#transaction-filters-menu button[data-id=?]", "balance_updates_filter", count: 0
  end

  test "show omits the balance updates filter on a linked account without any" do
    account = accounts(:connected)
    account.entries.balance_updates.destroy_all

    get activity_filters_account_url(account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }

    assert_response :success
    assert_select "#transaction-filters-menu", count: 1
    assert_select "#transaction-filters-menu button[data-id=?]", "balance_updates_filter", count: 0
  end

  # The menu loads when its popover opens. Until then the active filters ride
  # along as hidden inputs, so a search typed first keeps them.
  test "show defers the activity filter menu and keeps the active filters in the search form" do
    get account_url(@account), params: { q: { categories: [ "Food & Drink" ], amount: "12", amount_operator: "less", search: "grocery" } }

    assert_response :success
    assert_select "#transaction-filters-menu", count: 0
    assert_select "form#entries-search turbo-frame#account-activity-filter-menu[loading=lazy]" do |frame|
      src = frame.first["src"]
      assert_includes src, activity_filters_account_path(@account)
      assert_includes CGI.unescape(src), "q[categories][]=Food & Drink"
    end
    assert_select "form#entries-search turbo-frame#account-activity-filter-menu input[type=hidden][name=?][value=?]", "q[categories][]", "Food & Drink"
    assert_select "form#entries-search turbo-frame#account-activity-filter-menu input[type=hidden][name=?][value=?]", "q[amount]", "12"
    assert_select "form#entries-search turbo-frame#account-activity-filter-menu input[type=hidden][name=?][value=?]", "q[amount_operator]", "less"
    assert_select "form#entries-search turbo-frame#account-activity-filter-menu input[name=?]", "q[search]", count: 0
  end

  test "the activity filter menu checks the active filters" do
    get activity_filters_account_url(@account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }, params: { q: { categories: [ "Food & Drink" ] } }

    assert_response :success
    assert_select "input[type=checkbox][name=?][value=?][checked]", "q[categories][]", "Food & Drink"
    assert_select "#transaction-filters-menu a[href=?]", account_path(@account)
  end

  test "the activity filter menu ignores blank filters when showing the clear link" do
    get activity_filters_account_url(@account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }, params: { q: { categories: [ "" ], amount_operator: "equal" } }

    assert_response :success
    assert_select "#transaction-filters-menu a[href=?]", account_path(@account), count: 0
  end

  test "the activity filter menu does not reach an account in another family" do
    other_account = Account.create!(
      family: families(:inactive_trial),
      name: "Someone else's account",
      balance: 0,
      currency: "USD",
      accountable: Depository.new
    )

    get activity_filters_account_url(other_account), headers: { "Turbo-Frame" => "account-activity-filter-menu" }

    assert_response :not_found
  end

  test "show renders a badge for each active filter" do
    get account_url(@account), params: { q: { categories: [ "Food & Drink" ], search: "grocery" } }

    assert_response :success
    assert_select "#account-activity-filters li", count: 2
  end

  test "show renders badge delete links that preserve the other active filters" do
    get account_url(@account), params: { q: { categories: [ "Food & Drink" ], search: "grocery" } }

    assert_response :success
    doc = Nokogiri::HTML::Document.parse(response.body)
    badge = doc.css("#account-activity-filters li").find { |li| li.text.include?("Food & Drink") }
    form = badge&.at_css("form")

    assert_not_nil form, "expected the category badge to render a delete form"
    action_uri = URI.parse(form["action"])
    action_params = Rack::Utils.parse_nested_query(action_uri.query)

    # Regression: the badge's delete link must carry the *other* active
    # filters along (like clear_filter_transactions_path does via
    # request.query_parameters), or clearing one filter wipes them all.
    assert_equal "grocery", action_params.dig("q", "search"),
      "clearing the category badge must not drop the search filter from the delete link"
  end

  test "clear_filter removes only the targeted filter value and preserves the rest" do
    delete clear_filter_account_url(@account), params: {
      q: { categories: [ "Food & Drink" ], search: "grocery" },
      param_key: "categories",
      param_value: "Food & Drink"
    }

    assert_redirected_to account_url(@account, q: { search: "grocery" }, page: nil, per_page: nil)
  end

  test "show's period links keep the activity filters but not the dates of the range they replace" do
    get account_url(@account), params: {
      start_date: "2026-01-05", end_date: "2026-02-10",
      q: { start_date: "2026-01-05", end_date: "2026-02-10", search: "grocery" }
    }

    assert_response :success
    preset = css_select("a[role='menuitemradio']").find { |link| link["href"].include?("period=last_90_days") }
    query = Rack::Utils.parse_nested_query(URI.parse(preset["href"]).query)
    assert_equal({ "search" => "grocery" }, query["q"])
  end

  test "clear_filter drops the amount_operator once amount is cleared" do
    delete clear_filter_account_url(@account), params: {
      q: { amount: "50", amount_operator: "equal" },
      param_key: "amount",
      param_value: "50"
    }

    assert_redirected_to account_url(@account, q: nil, page: nil, per_page: nil)
  end

  test "show renders without missing translations" do
    get account_url(@account)

    assert_response :success
    assert_empty response.body.scan(/translation missing: [\w.]+/).uniq
  end

  test "show avoids N+1 transfer queries across paginated entries" do
    queries = capture_sql_queries { get account_url(@account) }
    assert_response :success

    # Per-row transfer lookups (N+1 pattern) hit transfers with a single id
    # Preloading batches them into IN(...) — assert no single-id lookups remain
    per_row_transfer = queries.count { |q|
      q.match?(/FROM "transfers".*WHERE.*"(inflow|outflow)_transaction_id"/) &&
        !q.include?(" IN (")
    }
    assert_equal 0, per_row_transfer, "N+1 per-row transfer queries detected (#{per_row_transfer})"
  end

  test "show avoids N+1 split-parent queries across paginated entries" do
    queries = capture_sql_queries { get account_url(@account) }
    assert_response :success

    # Per-row child-entry existence checks (N+1) hit entries with a single parent_entry_id
    # @split_parent_entry_ids preloads this in one batch IN query
    per_row_split = queries.count { |q|
      q.match?(/FROM "entries".*WHERE.*"parent_entry_id"/) && !q.include?(" IN (")
    }
    assert_equal 0, per_row_split, "N+1 per-row split-parent queries detected (#{per_row_split})"
  end

  # --- Compact view: valuations, split groups, running balance, and filters ---

  test "unchanged page size does not write transaction preferences" do
    @user.update!(preferences: (@user.preferences || {}).merge("preview_features_enabled" => true, "transactions_per_page" => 50))
    User.any_instance.expects(:update_transaction_preferences).never

    get account_url(@account, per_page: 50)
    assert_response :success

    get transactions_url(per_page: 50)
    assert_response :success
  end

  test "show filters entries by search term" do
    create_transaction(name: "Uniquely Named Coffee Shop", amount: 5, account: @account)
    create_transaction(name: "Grocery Store", amount: 40, account: @account)

    get account_url(@account, q: { search: "Uniquely Named" })

    assert_response :success
    assert_match "Uniquely Named Coffee Shop", response.body
    assert_no_match "Grocery Store", response.body
  end

  test "show filters entries by date range" do
    in_range = create_transaction(name: "In Range Entry", amount: 10, account: @account, date: 5.days.ago.to_date)
    out_of_range = create_transaction(name: "Out Of Range Entry", amount: 10, account: @account, date: 30.days.ago.to_date)

    get account_url(@account, q: { start_date: 10.days.ago.to_date.to_s, end_date: Date.current.to_s })

    assert_response :success
    assert_match in_range.name, response.body
    assert_no_match out_of_range.name, response.body
  end

  test "show filters entries by amount" do
    create_transaction(name: "Small Amount Entry", amount: 5, account: @account)
    create_transaction(name: "Big Amount Entry", amount: 500, account: @account)

    get account_url(@account, q: { amount: "100", amount_operator: "greater" })

    assert_response :success
    assert_match "Big Amount Entry", response.body
    assert_no_match "Small Amount Entry", response.body
  end

  test "show filters account activity by automatic categorization" do
    category = categories(:food_and_drink)
    matching = create_transaction(name: "Automatically Categorized Target", account: @account)
    matching.entryable.enrich_attribute(:category_id, category.id, source: "ai")
    manual = create_transaction(name: "Manually Categorized Decoy", account: @account, category: category)
    other_account = create_transaction(name: "Other Account AI Decoy", account: accounts(:credit_card))
    other_account.entryable.enrich_attribute(:category_id, category.id, source: "ai")

    [ { ai_status: [ "current" ] }, { ai_status: [ "current" ], categories: [ category.name ] } ].each do |filters|
      get account_url(@account, q: filters)

      assert_response :success
      assert_select "turbo-frame##{dom_id(matching)}"
      assert_select "turbo-frame##{dom_id(manual)}", count: 0
      assert_select "turbo-frame##{dom_id(other_account)}", count: 0

      get activity_filters_account_url(@account), params: { q: filters }, headers: { "Turbo-Frame" => "account-activity-filter-menu" }

      assert_response :success
      assert_select "#transaction-filters-menu button[data-id='ai_filter']", count: 1
    end
  end

  test "show filters entries by category" do
    category = categories(:food_and_drink)
    matching = create_transaction(name: "Categorized Entry", amount: 10, account: @account, category: category)
    non_matching = create_transaction(name: "Uncategorized Entry", amount: 10, account: @account)

    get account_url(@account, q: { categories: [ category.name ] })

    assert_response :success
    assert_match matching.name, response.body
    assert_no_match non_matching.name, response.body
  end

  test "show filters entries by category on a disabled account" do
    category = categories(:food_and_drink)
    matching = create_transaction(name: "Disabled Categorized Entry", amount: 10, account: @account, category: category)
    non_matching = create_transaction(name: "Disabled Uncategorized Entry", amount: 10, account: @account)
    @account.disable!

    get account_url(@account, q: { categories: [ category.name ] })

    assert_response :success
    assert_match matching.name, response.body
    assert_no_match non_matching.name, response.body
  end

  test "show filters entries by status" do
    confirmed = create_transaction(name: "Confirmed Status Entry", amount: 10, account: @account)
    pending_entry = create_transaction(name: "Pending Status Entry", amount: 10, account: @account)
    pending_entry.entryable.update!(extra: { "enable_banking" => { "pending" => true } })

    get account_url(@account, q: { status: [ "confirmed" ] })

    assert_response :success
    assert_match confirmed.name, response.body
    assert_no_match pending_entry.name, response.body
  end

  test "show filters entries by merchant" do
    merchant = @account.family.merchants.create!(name: "Unique Test Merchant")
    matching = create_transaction(name: "Merchant Filter Entry", amount: 10, account: @account, merchant: merchant)
    non_matching = create_transaction(name: "No Merchant Filter Entry", amount: 10, account: @account)

    get account_url(@account, q: { merchants: [ merchant.name ] })

    assert_response :success
    assert_match matching.name, response.body
    assert_no_match non_matching.name, response.body
  end

  test "show filters entries by tag" do
    tag = @account.family.tags.create!(name: "Unique Test Tag")
    matching = create_transaction(name: "Tagged Filter Entry", amount: 10, account: @account)
    matching.entryable.update!(tag_ids: [ tag.id ])
    non_matching = create_transaction(name: "Untagged Filter Entry", amount: 10, account: @account)

    get account_url(@account, q: { tags: [ tag.name ] })

    assert_response :success
    assert_match matching.name, response.body
    assert_no_match non_matching.name, response.body
  end

  test "show filters entries by type" do
    expense = create_transaction(name: "Expense Type Entry", amount: 100, account: @account)
    income = create_transaction(name: "Income Type Entry", amount: -100, account: @account)

    get account_url(@account, q: { types: [ "income" ] })

    assert_response :success
    assert_match income.name, response.body
    assert_no_match expense.name, response.body
  end

  test "remembers selected per_page across account navigation" do
    other_account = accounts(:credit_card)

    get account_url(@account, per_page: 50)
    assert_response :success
    assert_select "select[name='per_page'] option[value='50'][selected]"

    get account_url(other_account)
    assert_response :success
    assert_select "select[name='per_page'] option[value='50'][selected]"
  end

  test "shares remembered per_page with the global transactions page" do
    get transactions_url(per_page: 100)
    assert_response :success

    get account_url(@account)
    assert_response :success
    assert_select "select[name='per_page'] option[value='100'][selected]"
  end

  test "shares account per_page preference with the global transactions page" do
    get account_url(@account, per_page: 50)
    assert_response :success

    get transactions_url
    assert_response :redirect
    follow_redirect!
    assert_response :success
    assert_select "select[name='per_page'] option[value='50'][selected]"
  end

  test "falls back to default per_page when nothing was stored yet" do
    get account_url(@account)
    assert_response :success
    assert_select "select[name='per_page'] option[value='10'][selected]"
  end

  test "account activity constrains long category labels before the amount on wide screens" do
    category = categories(:food_and_drink)
    category.update!(name: "Super Long Category Name That Should Stop Before The Amount On Wide Screens Too")

    entry = @account.entries.create!(
      name: "Wide category verification",
      date: Date.current,
      amount: 187.65,
      currency: @account.currency,
      entryable: Transaction.new(category: category)
    )

    get account_url(@account)

    assert_response :success
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")}"
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")}.min-w-0"
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")}.overflow-hidden"
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")} button.block"
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")} button.w-full"
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")} button.overflow-hidden"
    assert_select "##{dom_id(entry.entryable, "category_menu_desktop")} [data-testid='category-name']"
    assert_select "div.hidden.md\\:flex.min-w-0"
  end

  test "should sync account" do
    post sync_account_url(@account)
    assert_redirected_to account_url(@account)
  end

  test "should get sparkline" do
    get sparkline_account_url(@account)
    assert_response :success
  end

  test "sparkline stays fresh when another account syncs" do
    get sparkline_account_url(@account)
    etag = response.headers["ETag"]

    @account.family.touch(:latest_sync_completed_at)
    get sparkline_account_url(@account), headers: { "If-None-Match" => etag }

    assert_response :not_modified
  end

  test "sparkline is re-rendered when the account's balances change" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    get sparkline_account_url(@account)
    etag = response.headers["ETag"]
    before = response.body

    travel 1.minute do
      @account.balances.create!(date: 3.days.ago.to_date, balance: 1234, start_cash_balance: 1234, currency: @account.currency)
      get sparkline_account_url(@account), headers: { "If-None-Match" => etag }
    end

    assert_response :success
    assert_not_equal before, response.body
  end

  test "sparkline is re-rendered after the account's own sync completes" do
    get sparkline_account_url(@account)
    etag = response.headers["ETag"]

    travel 1.minute do
      @account.syncs.create!(status: "completed", completed_at: Time.current)
      get sparkline_account_url(@account), headers: { "If-None-Match" => etag }
    end

    assert_response :success
  end

  # AccountProvider rows don't touch the account, and swapping one keeps it linked.
  test "sparkline is re-rendered when the account's provider link changes" do
    AccountProvider.create!(account: @account, provider: create_enable_banking_account(item: enable_banking_items(:one)))
    get sparkline_account_url(@account)
    etag = response.headers["ETag"]

    travel 1.minute do
      @account.account_providers.destroy_all
      other = create_enable_banking_account(item: enable_banking_items(:one), name: "Swapped", currency: "USD", current_balance: 1)
      AccountProvider.create!(account: @account, provider: other)
      get sparkline_account_url(@account), headers: { "If-None-Match" => etag }
    end

    assert_response :success
  end

  test "sidebar sparkline URLs carry a version the browser may reuse" do
    get account_url(@account)

    [ sidebar_sparkline_src(dom_id(@account, :sparkline)), sidebar_sparkline_src("depository_sparkline") ].each do |src|
      assert_match(/[?&]v=\h{16}\z/, src)
      get src
      assert_response :success
      assert_includes response.headers["Cache-Control"], "max-age=86400"
    end
  end

  test "a sparkline URL with an outdated version must be revalidated" do
    get sparkline_account_url(@account, v: "outdated")
    assert_response :success
    assert_includes response.headers["Cache-Control"], "max-age=0"

    get accountable_sparkline_url("depository", v: "outdated")
    assert_response :success
    assert_includes response.headers["Cache-Control"], "max-age=0"
  end

  test "a sidebar sparkline URL changes when the account's balances do" do
    get account_url(@account)
    before = sidebar_sparkline_src(dom_id(@account, :sparkline))

    travel 1.minute do
      @account.balances.create!(date: 40.days.ago.to_date, balance: 1, currency: @account.currency)
      get account_url(@account)
    end

    assert_not_equal before, sidebar_sparkline_src(dom_id(@account, :sparkline))
  end

  test "sidebar sparkline URLs change the next day" do
    get account_url(@account)
    before = [ sidebar_sparkline_src(dom_id(@account, :sparkline)), sidebar_sparkline_src("depository_sparkline") ]

    travel 1.day do
      get account_url(@account)
      after = [ sidebar_sparkline_src(dom_id(@account, :sparkline)), sidebar_sparkline_src("depository_sparkline") ]

      assert_not_equal before[0], after[0]
      assert_not_equal before[1], after[1]
    end
  end

  test "sparkline renders an empty series without a trend" do
    empty_series = Series.new(
      start_date: 1.day.ago.to_date,
      end_date: Date.current,
      interval: "1 day",
      values: []
    )
    Account.any_instance.expects(:sparkline_series).returns(empty_series)

    get sparkline_account_url(@account)

    assert_response :success
    assert_select "p.font-mono", count: 0
  end

  test "sparkline does not trigger auto-sync" do
    Sync.destroy_all
    Family.any_instance.expects(:sync_later).never

    get sparkline_account_url(@account)

    assert_response :success
  end

  test "destroys account" do
    delete account_url(@account)
    assert_redirected_to accounts_path
    assert_enqueued_with job: DestroyJob
    assert_equal "Depository account scheduled for deletion", flash[:notice]
  end

  test "destroy reports failure and keeps the account listed when the enqueue raises" do
    DestroyJob.queue_adapter.stubs(:enqueue).raises(RedisClient::CannotConnectError, "Connection refused")

    delete account_url(@account)

    assert_redirected_to accounts_path
    assert_equal I18n.t("accounts.destroy.failed"), flash[:alert]
    assert_equal "active", @account.reload.status

    get accounts_url
    assert_select "turbo-frame##{dom_id(@account)}"
  end

  test "destroy reports failure when the enqueue is rejected" do
    DestroyJob.queue_adapter.stubs(:enqueue).raises(ActiveJob::EnqueueError, "rejected")

    delete account_url(@account)

    assert_redirected_to accounts_path
    assert_equal I18n.t("accounts.destroy.failed"), flash[:alert]
    assert_nil flash[:notice]
    assert_equal "active", @account.reload.status
  end

  # The second request of a double submit finds the account already pending
  # deletion. It reports failure rather than erroring, enqueues nothing more,
  # and leaves the first request's mark in place.
  test "a second destroy of an account pending deletion reports failure" do
    delete account_url(@account)
    assert_equal "pending_deletion", @account.reload.status

    assert_no_enqueued_jobs(only: DestroyJob) do
      delete account_url(@account)
    end

    assert_redirected_to accounts_path
    assert_equal I18n.t("accounts.destroy.failed"), flash[:alert]
    assert_equal "pending_deletion", @account.reload.status
  end

  test "syncing linked account triggers sync for all provider items" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    # Reload to ensure the account has the provider association loaded
    @account.reload

    # Mock at the class level since controller loads account from DB
    Account.any_instance.expects(:syncing?).returns(false)
    EnableBankingItem.any_instance.expects(:syncing?).returns(false)
    EnableBankingItem.any_instance.expects(:sync_later).once

    post sync_account_url(@account)
    assert_redirected_to account_url(@account)
  end

  test "syncing unlinked account calls account sync_later" do
    Account.any_instance.expects(:syncing?).returns(false)
    Account.any_instance.expects(:sync_later).once

    post sync_account_url(@account)
    assert_redirected_to account_url(@account)
  end

  test "confirms unlink for linked account" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    get confirm_unlink_account_url(@account)
    assert_response :success
  end

  test "redirects when confirming unlink for unlinked account" do
    get confirm_unlink_account_url(@account)
    assert_redirected_to account_url(@account)
    assert_equal "Account is not linked to a provider", flash[:alert]
  end

  test "unlinks linked account successfully with new system" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)
    @account.reload

    assert @account.linked?

    delete unlink_account_url(@account)
    @account.reload

    assert_not @account.linked?
    assert_redirected_to accounts_path
    assert_equal "Account unlinked successfully. It is now a manual account.", flash[:notice]
  end

  test "redirects when unlinking unlinked account" do
    delete unlink_account_url(@account)
    assert_redirected_to account_url(@account)
    assert_equal "Account is not linked to a provider", flash[:alert]
  end

  test "unlinked account can be deleted" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)
    @account.reload

    # Cannot delete while linked
    delete account_url(@account)
    assert_redirected_to account_url(@account)
    assert_equal "Cannot delete a linked account. Please unlink it first.", flash[:alert]

    # Unlink the account
    delete unlink_account_url(@account)
    @account.reload

    # Now can delete
    delete account_url(@account)
    assert_redirected_to accounts_path
    assert_enqueued_with job: DestroyJob
    assert_equal "Depository account scheduled for deletion", flash[:notice]
  end

  test "disabling an account keeps it visible on index" do
    @account.disable!

    get accounts_path

    assert_response :success
    assert_includes @response.body, @account.name
  end

  test "toggle_active disables and re-enables an account" do
    patch toggle_active_account_url(@account)
    assert_redirected_to accounts_path
    @account.reload
    assert @account.disabled?

    patch toggle_active_account_url(@account)
    assert_redirected_to accounts_path
    @account.reload
    assert @account.active?
  end

  test "toggle_exclude_from_reports toggles the flag on an account" do
    assert_not @account.exclude_from_reports?

    patch toggle_exclude_from_reports_account_url(@account)
    assert_redirected_to accounts_path
    @account.reload
    assert @account.exclude_from_reports?

    patch toggle_exclude_from_reports_account_url(@account)
    assert_redirected_to accounts_path
    @account.reload
    assert_not @account.exclude_from_reports?
  end

  test "toggle_exclude_from_reports requires write permission" do
    sign_in users(:family_member)

    patch toggle_exclude_from_reports_account_url(accounts(:credit_card))
    assert_redirected_to account_url(accounts(:credit_card))
  end

  test "logo_options shows the icons found and Brandfetch inside the logo frame without saving" do
    Setting.stubs(:brand_fetch_client_id).returns("test-client-id")
    @account.update!(institution_domain: "krungsri.com")
    @account.logo.attach(io: file_fixture("square-placeholder.png").open, filename: "krungsri.com.png",
                         metadata: { "logo_source" => "yandex", "logo_key" => "yandex", "logo_auto" => true })
    icons = [ logo_icon("appstore:123", "appstore", 512, name: "krungsri"),
              logo_icon("yandex", "yandex", 120, body: file_fixture("square-placeholder.png").binread) ]
    Account::LogoFetcher.any_instance.stubs(:candidates).returns(icons)

    get logo_options_account_url(@account), headers: { "Turbo-Frame" => dom_id(@account, :logo_field) }

    assert_response :success
    assert_select "turbo-frame##{dom_id(@account, :logo_field)}"
    assert_select "button[type=button][data-account-logo-picker-choice-param='appstore:123'][title=krungsri]"
    assert_select "button[type=button][data-account-logo-picker-choice-param=brandfetch]"
    assert_select "button[type=button][data-account-logo-picker-choice-param]", 2, "the current icon only resets the choice"
    assert_select "button[type=submit]:not([form])", 0, "choosing an icon saves nothing"
    assert_select "img[src^='data:image/png;base64,']", 2
  end

  test "logo_options searches the domain typed in the form without saving it" do
    @account.update!(institution_domain: "tbank.ru")
    Account::LogoFetcher.expects(:new).with { |account| account.institution_domain == "krungsri.com" && account.institution_name == "Krungsri" }
      .returns(stub(candidates: []))

    get logo_options_account_url(@account), params: { institution_domain: "https://www.krungsri.com/", institution_name: "Krungsri" },
                                            headers: { "Turbo-Frame" => dom_id(@account, :logo_field) }

    assert_response :success
    assert_equal "tbank.ru", @account.reload.institution_domain
  end

  test "logo_options keeps an icon selectable when its source now serves a different image" do
    @account.update!(institution_domain: "krungsri.com")
    @account.logo.attach(io: file_fixture("square-placeholder.png").open, filename: "krungsri.com.png",
                         metadata: { "logo_source" => "yandex", "logo_key" => "yandex", "logo_auto" => true })
    Account::LogoFetcher.any_instance.stubs(:candidates).returns([ logo_icon("yandex", "yandex", 120) ])

    get logo_options_account_url(@account), headers: { "Turbo-Frame" => dom_id(@account, :logo_field) }

    assert_select "button[data-account-logo-picker-choice-param=yandex]"
  end

  test "logo_options outside the frame goes to the account" do
    get logo_options_account_url(@account)

    assert_redirected_to account_url(@account)
  end

  test "logo_options requires write permission" do
    sign_in users(:family_member)

    get logo_options_account_url(accounts(:credit_card))
    assert_redirected_to account_url(accounts(:credit_card))
  end

  test "select_provider shows available providers" do
    get select_provider_account_url(@account)
    assert_response :success
  end

  test "select_provider redirects for already linked account" do
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: @account, provider: bank_account)

    get select_provider_account_url(@account)
    assert_redirected_to account_url(@account)
    assert_equal "Account is already linked to a provider", flash[:alert]
  end

  # Regression for #2516: the account sidebar fragment cache renders DS::* view
  # components, which Rails' ERB dependency tracker mis-parses as a bogus "Ds/D"
  # template dependency. With automatic digesting enabled that logged
  # "Couldn't find template for digesting: Ds/D" on every cache miss. The
  # fragment is manually versioned and opts out of digesting via skip_digest.
  test "sidebar fragment cache does not log a bogus template digest error" do
    log = StringIO.new
    logger = ActiveSupport::Logger.new(log)

    original_perform_caching = ActionController::Base.perform_caching
    original_view_logger = ActionView::Base.logger
    original_rails_logger = Rails.logger

    ActionController::Base.perform_caching = true
    ActionView::Base.logger = logger
    Rails.logger = logger

    get accounts_path
    assert_response :success
    assert_no_match(/Couldn't find template for digesting/, log.string)
  ensure
    ActionController::Base.perform_caching = original_perform_caching
    ActionView::Base.logger = original_view_logger
    Rails.logger = original_rails_logger
  end

  # --- member-owned connections (issue #3579) ------------------------------

  test "an owner is not shown a connection carrying an account they cannot see" do
    # Ownership must not widen exposure: the card renders the item's accounts
    # unfiltered (and is re-rendered by a viewer-less broadcast), so the whole
    # card is withheld rather than shown with a filtered list.
    member = users(:family_member)
    family = families(:dylan_family)
    item = create_enable_banking_item(family: family)
    hidden = Account.create!(
      family: family, owner: users(:family_admin), name: "Not Shared With Member",
      balance: 100, currency: "USD", accountable: Depository.new
    )
    hidden.account_shares.destroy_all
    bank_account = create_enable_banking_account(item: item, name: "Hidden Feed", currency: "USD", current_balance: 100)
    AccountProvider.create!(account: hidden, provider: bank_account)

    sign_in member
    get accounts_url

    assert_response :success
    assert_select "##{ActionView::RecordIdentifier.dom_id(item)}", count: 0
    assert_no_match(/Not Shared With Member/, response.body)
  end

  test "reorder saves the manual order of one account group" do
    # Same shape as the sidebar's sortable-list: group in the URL, ids in the body.
    patch reorder_accounts_url(group: "depository"), params: { account_ids: [ accounts(:connected).id, @account.id ] }, as: :json

    assert_response :success
    assert_equal [ accounts(:connected).id, @account.id ], @user.reload.manual_account_order["depository"]
  end

  test "reorder drops accounts from another family" do
    foreign = families(:empty).accounts.create!(name: "Foreign", currency: "USD", balance: 0, accountable: Depository.new, owner: users(:empty))

    patch reorder_accounts_url, params: { group: "depository", account_ids: [ foreign.id, @account.id ] }, as: :json

    assert_response :success
    assert_equal [ @account.id ], @user.reload.manual_account_order["depository"]
  end

  test "reorder rejects an unknown group" do
    patch reorder_accounts_url, params: { group: "not_a_type", account_ids: [ @account.id ] }, as: :json

    assert_response :unprocessable_entity
    assert_nil @user.reload.manual_account_order["not_a_type"]
  end

  test "sidebar shows drag handles only with the manual account order" do
    get account_url(@account)
    assert_select "[data-controller~='sortable-list']", count: 0

    @user.update!(default_account_order: "manual")
    get account_url(@account)
    assert_select "[data-controller~='sortable-list'][data-sortable-list-url-value=?]", reorder_accounts_path(group: "depository")
    assert_select "[data-sortable-list-target='item'][data-sortable-list-id=?]", @account.id
  end

  test "clear_filter keeps the chart's range" do
    delete clear_filter_account_url(@account), params: {
      q: { start_date: "2026-01-05", end_date: "2026-02-10" },
      start_date: "2026-01-05", end_date: "2026-02-10",
      param_key: "start_date",
      param_value: "2026-01-05"
    }

    assert_redirected_to account_url(@account, q: { end_date: "2026-02-10" },
                                               start_date: "2026-01-05", end_date: "2026-02-10")
  end

  private
    # A manual (unsynced) account with no entries, so counts stay exact.
    def create_manual_account
      @user.family.accounts.create!(
        name: "Manual test account",
        balance: 100,
        currency: "USD",
        accountable: Depository.new
      )
    end

    def sidebar_sparkline_src(frame_id)
      css_select("turbo-frame##{frame_id}").first["src"]
    end

    def logo_icon(key, source, size, name: nil, body: "\x89PNG".b)
      Account::LogoFetcher::Icon.new(key:, source:, name:, body:, size:, content_type: "image/png", extension: "png")
    end

    # Stored statements printing the given closing balance on each close date.
    def store_card_statements(account, closing_balances)
      closing_balances.each do |close, printed|
        statement = AccountStatement.new(
          family: account.family, account: account, period_start_on: close - 28, period_end_on: close,
          closing_balance: printed, currency: "USD", upload_status: "stored"
        )
        statement.original_file.attach(io: StringIO.new("%PDF-1.4 #{SecureRandom.hex(8)}"), filename: "statement.pdf", content_type: "application/pdf")
        statement.save!
      end
    end

    # The Overview reads the account's balance records, which sync builds from
    # the entries. Tests build them after creating entries directly.
    def materialize_balances(account)
      Balance::Materializer.new(account, strategy: :forward).materialize_balances
    end

    # Lucide SVGs carry no icon-name class, so an icon is identified by its path data.
    def eye_off_icon_paths
      Nokogiri::HTML::DocumentFragment.parse(ApplicationController.helpers.icon("eye-off")).css("path").map { |path| path["d"] }
    end

    # Links a shared and an unshared account to +item+ and returns them in that
    # order. Shares are reset first so the member's access is exactly the one
    # granted here.
    def link_two_accounts_to(item)
      admin = users(:family_admin)
      member = users(:family_member)
      shared = accounts(:depository)
      unshared = accounts(:savings)
      unshared.update!(name: "Unshared Account 235")

      [ shared, unshared ].each do |account|
        account.update!(owner: admin)
        account.account_shares.destroy_all
        link_enable_banking_account(account, item: item)
      end
      shared.account_shares.create!(user: member, permission: "read_only")

      [ shared, unshared ]
    end
end
