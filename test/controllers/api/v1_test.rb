require "test_helper"
require "webauthn/fake_client"

# Checks every response against docs/api/openapi.yml, so the contract can't
# drift from what the API answers.
class Api::V1Test < ActionDispatch::IntegrationTest
  include EntriesTestHelper

  SPEC = YAML.load_file(Rails.root.join("docs/api/openapi.yml"))
  CONTRACT = JSONSchemer.openapi(SPEC)

  setup do
    @admin = users(:family_admin)
    @entry = entries(:transaction)
    sign_in @admin
  end

  test "the contract is valid and lists exactly the API's routes" do
    assert_empty CONTRACT.validate.map { |error| error["error"] }

    documented = SPEC["paths"].flat_map { |path, operations| (operations.keys - [ "parameters" ]).map { |verb| [ verb.upcase, path ] } }
    routed = Rails.application.routes.routes.filter_map do |route|
      # Rails adds a PUT next to the PATCH of every update.
      next if route.verb == "PUT" && route.defaults[:action] == "update"

      path = route.path.spec.to_s.delete_suffix("(.:format)")
      [ route.verb, path.delete_prefix("/api/v1").gsub(/:(\w+)/, '{\1}') ] if path.start_with?("/api/v1/")
    end

    assert_equal documented.sort, routed.sort
  end

  test "every endpoint refuses a request without a session" do
    delete session_url(Current.session)
    cookies.delete("session_token")

    %w[/me /accounts /categories /merchants /tags /dashboard /transactions].each { |path| api_get path, expect: 401 }
    api_patch @entry, { category_id: nil }, expect: 401
  end

  test "me describes the signed-in user" do
    body = api_get("/me")

    assert_equal [ @admin.id, @admin.email, @admin.family.currency ], [ body["id"], body["email"], body["family"]["currency"] ]
  end

  test "accounts lists only what the user can see" do
    ids = api_get("/accounts")["accounts"].pluck("id")
    assert_equal @admin.accessible_accounts.visible.pluck(:id).sort, ids.sort

    sign_in users(:family_member)
    ids = api_get("/accounts")["accounts"].pluck("id")
    assert_equal [ accounts(:depository).id, accounts(:credit_card).id ].sort, ids.sort
  end

  test "accounts sends balances as exact decimals" do
    accounts(:depository).update_columns(balance: "1234567890.1234")

    account = api_get("/accounts")["accounts"].find { |row| row["id"] == accounts(:depository).id }
    assert_equal "1234567890.1234", account["balance"]
  end

  test "categories lists the family's own" do
    assert_equal @admin.family.categories.pluck(:id).sort, api_get("/categories")["categories"].pluck("id").sort
  end

  test "dashboard returns the period's cash flow and outflows" do
    create_transaction(account: accounts(:depository), amount: 40, category: nil)
    create_transaction(account: accounts(:depository), amount: -500, category: categories(:income))

    body = api_get("/dashboard", start_date: 7.days.ago.to_date, end_date: Date.current)

    assert_nil body["period"]["key"]
    amounts = body["outflows"]["categories"].to_h { |row| [ row["category_id"], row["amount"] ] }
    assert_equal 40, amounts["uncategorized"]
    assert_equal 10, amounts[categories(:food_and_drink).id]
    assert_equal 50, body["outflows"]["total"]
    node_ids = body["cashflow"]["nodes"].pluck("category_id")
    assert_includes node_ids, categories(:income).id
    assert body["cashflow"]["links"].all? { |link| [ link["source"], link["target"] ].max < node_ids.size }
  end

  test "dashboard uses the default period and never changes it" do
    @admin.update!(default_period: "last_7_days")

    assert_equal "last_7_days", api_get("/dashboard")["period"]["key"]
    assert_equal "current_month", api_get("/dashboard", period: "current_month")["period"]["key"]
    assert_equal "last_7_days", @admin.reload.default_period
  end

  test "dashboard refuses a bad period" do
    api_get "/dashboard", period: "nope", expect: 422
    api_get "/dashboard", start_date: "2026-01-01", expect: 422
    api_get "/dashboard", start_date: "2026-02-01", end_date: "2026-01-01", expect: 422
    api_get "/dashboard", start_date: "2026-02-31", end_date: "2026-03-01", expect: 422
  end

  test "transactions are listed newest first and paged" do
    11.times { |n| create_transaction(account: accounts(:depository), date: n.days.ago.to_date) }

    first = api_get("/transactions", per_page: 10)
    assert_equal 10, first["transactions"].size
    assert_equal first["transactions"].pluck("date").sort.reverse, first["transactions"].pluck("date")

    last = api_get("/transactions", per_page: 10, page: 99)
    assert_equal last["pagination"]["total_pages"], last["pagination"]["page"]
    assert_empty first["transactions"].pluck("id") & last["transactions"].pluck("id")
  end

  test "transactions can be filtered" do
    # The transfer fixtures' kinds aren't real ones.
    Transaction.where(id: [ transactions(:transfer_in).id, transactions(:transfer_out).id ]).update_all(kind: "funds_movement")
    uncategorized = create_transaction(account: accounts(:savings), name: "Rent", amount: 900, date: 40.days.ago.to_date)

    assert_equal [ uncategorized.id ], transaction_ids(search: "rent")
    assert_equal [ uncategorized.id ], transaction_ids(account_ids: [ accounts(:savings).id ])
    assert_equal [ uncategorized.id ], transaction_ids(category_ids: [ "uncategorized" ])
    assert_equal [ @entry.id ], transaction_ids(category_ids: [ categories(:food_and_drink).id ])
    assert_equal [ uncategorized.id ], transaction_ids(end_date: 30.days.ago.to_date)
    assert_equal [ entries(:transfer_in).id, entries(:transfer_out).id ].sort, transaction_ids(types: [ "transfer" ]).sort
    assert_empty transaction_ids(status: [ "pending" ])
  end

  test "transactions refuses filters it can't apply" do
    {
      start_date: "yesterday", types: [ "nope" ], status: "pending", category_ids: [ SecureRandom.uuid ],
      page: 0, per_page: 1000, search: { a: 1 }
    }.each { |name, value| api_get "/transactions", name => value, expect: 422 }
  end

  test "transactions does not query per row" do
    create_transaction(account: accounts(:depository), category: categories(:food_and_drink), merchant: merchants(:amazon))
    create_loan_payment
    before = capture_sql_queries { api_get "/transactions" }.size
    5.times { create_transaction(account: accounts(:depository), category: categories(:food_and_drink), merchant: merchants(:amazon)) }

    3.times { create_loan_payment }
    after = capture_sql_queries { api_get "/transactions" }.size
    assert_operator before, :>, 0
    assert_operator after, :<=, before
  end

  test "a member sees shared accounts only, and can categorize where allowed" do
    hidden = create_transaction(account: accounts(:savings))
    sign_in users(:family_member)

    rows = api_get("/transactions")["transactions"].index_by { |row| row["id"] }

    assert_not rows.key?(hidden.id)
    assert rows[@entry.id]["can_categorize"]
    assert_not rows[entries(:transfer_in).id]["can_categorize"]
    api_patch hidden, { category_id: nil }, expect: 404
    api_patch entries(:transfer_in), { category_id: nil }, expect: 403
  end

  test "changing a category saves and locks it" do
    body = api_patch(@entry, { category_id: categories(:income).id })

    assert_equal categories(:income).id, body["transaction"]["category"]["id"]
    assert_equal categories(:income), @entry.transaction.reload.category
    assert @entry.transaction.locked?(:category_id)
    assert_not_nil categories(:income).reload.last_used_at

    assert_nil api_patch(@entry, { category_id: nil })["transaction"]["category"]
  end

  test "changing a category refuses unknown and foreign ones" do
    foreign = families(:empty).categories.create!(name: "Theirs", color: "#000000", lucide_icon: "shapes")

    [ { category_id: foreign.id }, { category_id: "nope" }, {} ].each { |body| api_patch @entry, body, expect: 422 }
    assert_equal categories(:food_and_drink), @entry.transaction.reload.category
  end

  test "the receiving side of a transfer shows the sending side's category and can't change it" do
    _outflow, inflow = create_loan_payment

    row = api_get("/transactions")["transactions"].find { |item| item["id"] == inflow.id }

    assert_equal categories(:income).id, row["category"]["id"]
    assert_not row["can_categorize"]
    api_patch inflow, { category_id: nil }, expect: 422
  end

  test "merchants and tags list the family's own" do
    foreign = families(:empty).tags.create!(name: "Theirs", color: "#000000")

    assert_includes api_get("/merchants")["merchants"].pluck("id"), merchants(:amazon).id
    ids = api_get("/tags")["tags"].pluck("id")
    assert_includes ids, tags(:one).id
    assert_not_includes ids, foreign.id
  end

  test "a transaction's fields can be changed one by one" do
    entry = create_transaction(account: accounts(:depository), amount: 10, date: 5.days.ago.to_date)
    assert_equal Transaction::UserEdit::FIELDS.map(&:to_s).sort, api_details(entry)["details"]["editable_fields"].sort

    assert_enqueued_with(job: SyncJob) { api_patch entry, { amount: "-25.5", date: "2026-01-31" } }
    api_patch entry, { name: "Lunch", notes: "with Ada", excluded: true, one_time: true, merchant_id: merchants(:amazon).id }
    body = api_patch(entry, { add_tag_ids: [ tags(:one).id ] })

    assert_equal [ "Lunch", "2026-01-31", "-25.5000", true ], body["transaction"].values_at("name", "date", "amount", "excluded")
    assert_equal merchants(:amazon).id, body["transaction"]["merchant"]["id"]
    assert_equal [ "with Ada", true, [ tags(:one).id ] ], [ *body["details"].values_at("notes", "one_time"), body["details"]["tags"].pluck("id") ]
    entry.reload
    assert entry.user_modified?
    assert entry.locked?(:amount)
    assert entry.transaction.locked?(:tag_ids)

    body = api_patch(entry, { remove_tag_ids: [ tags(:one).id ], one_time: false })
    assert_equal [ [], false ], body["details"].values_at("tags", "one_time")
  end

  test "changing only the category leaves the entry open to bank updates" do
    api_patch @entry, { category_id: categories(:income).id }

    assert_not @entry.reload.user_modified?
  end

  test "values that make no sense are refused" do
    foreign_tag = families(:empty).tags.create!(name: "Theirs", color: "#000000")

    [
      { name: " " }, { name: nil }, { date: nil }, { date: "2026-02-31" }, { date: "1900-01-01" }, { amount: "abc" }, { amount: "1e9" },
      { excluded: "yes" }, { notes: nil }, { merchant_id: SecureRandom.uuid }, { add_tag_ids: [ foreign_tag.id ] }, { unknown: 1 }
    ].each { |body| api_patch @entry, body, expect: 422 }
  end

  test "a synced transaction keeps the bank's date and amount" do
    @entry.update!(external_id: "bank-1", source: "enable_banking")

    assert_empty api_details(@entry)["details"]["editable_fields"] & %w[date amount]
    api_patch @entry, { amount: "1" }, expect: 422
    api_patch @entry, { name: "Mine" }
  end

  test "a transfer keeps its amount, kind, merchant and tags" do
    outflow, _inflow = create_loan_payment

    assert_equal %w[name date notes excluded category_id].sort, api_details(outflow)["details"]["editable_fields"].sort
    api_patch outflow, { one_time: true }, expect: 422
  end

  test "what a member may change follows the account's sharing" do
    hidden = create_transaction(account: accounts(:savings))
    shared = create_transaction(account: accounts(:depository))
    read_only = create_transaction(account: accounts(:credit_card))
    account_shares(:depository_shared_with_member).update!(permission: "read_write")
    sign_in users(:family_member)

    details = api_details(shared)["details"]
    assert_equal %w[category_id merchant_id notes tag_ids], details["editable_fields"].sort
    assert_not details["can_delete"]
    api_patch shared, { name: "Mine" }, expect: 422
    api_delete shared, expect: 403
    assert_empty api_details(read_only)["details"]["editable_fields"]
    api_details hidden, expect: 404
    api_delete hidden, expect: 404

    assert_equal 1, api_bulk("bulk_update", [ shared, read_only, hidden ], notes: "seen", name: "Mine")["count"]
    assert_equal [ "seen", false ], [ shared.reload.notes, shared.name == "Mine" ]
    assert_equal 0, api_bulk("bulk_delete", [ shared, read_only, hidden ])["count"]
  end

  test "a transaction can be deleted" do
    entry = create_transaction(account: accounts(:depository))

    assert_enqueued_with(job: SyncJob) { api_delete entry }
    assert_not Entry.exists?(entry.id)
  end

  test "many transactions can be changed and deleted at once" do
    entries = Array.new(2) { create_transaction(account: accounts(:depository)) }

    assert_equal 2, api_bulk("bulk_update", entries, category_id: categories(:income).id, tag_ids: [ tags(:one).id ])["count"]
    entries.each { |entry| assert_equal [ categories(:income), [ tags(:one) ] ], [ entry.reload.transaction.category, entry.transaction.tags.to_a ] }

    assert_equal 2, api_bulk("bulk_delete", entries)["count"]
    assert_empty Entry.where(id: entries.map(&:id))
  end

  test "bulk changes refuse an empty or unusable request" do
    api_bulk "bulk_update", [ @entry ], expect: 422
    api_bulk "bulk_update", [ @entry ], category_id: nil, expect: 422
    api_bulk "bulk_update", [ @entry ], category_id: SecureRandom.uuid, expect: 422
    api_bulk "bulk_update", [], notes: "x", expect: 422
    api_bulk "bulk_delete", [], expect: 422
    # Only transactions, never another kind of entry.
    assert_equal 0, api_bulk("bulk_delete", [ entries(:valuation) ])["count"]
  end

  test "a transaction can be split, changed and put back together" do
    food = categories(:food_and_drink)
    @entry.update!(amount: 100)
    @entry.transaction.update!(merchant: merchants(:amazon), tags: [ tags(:one) ])
    assert_enqueued_with(job: SyncJob) { api_split(@entry, [ "Food", "70", food ], [ "Soap", "30", nil ]) }
    body = api_details(@entry)

    assert_equal [ @entry.id, "100.0000" ], body["details"]["split"]["original"].values_at("id", "amount")
    assert_equal [ [ "Food", "70.0000", food.id ], [ "Soap", "30.0000", nil ] ],
                 body["details"]["split"]["parts"].map { |part| [ part["name"], part["amount"], part.dig("category", "id") ] }
    rows = api_get("/transactions")["transactions"]
    assert_not_includes rows.pluck("id"), @entry.id
    assert_equal %w[Food Soap], rows.select { |row| row["split_part"] }.pluck("name").sort

    kept, removed = body["details"]["split"]["parts"].pluck("id")
    part = Entry.find(kept)
    assert_equal [ merchants(:amazon), [ tags(:one) ] ], [ part.transaction.merchant, part.transaction.tags.to_a ]
    part.update!(notes: "Keep me")

    body = api_split(part, [ "Food", "60", food, kept ], [ "Toys", "40", nil ])
    assert_equal @entry.id, body["transaction"]["id"]
    assert_equal %w[Food Toys], body["details"]["split"]["parts"].pluck("name")
    assert_equal [ 60, "Keep me" ], [ part.reload.amount, part.notes ]
    assert_not Entry.exists?(removed)

    body = api_unsplit(part)
    assert_nil body["details"]["split"]
    assert_not body["transaction"]["excluded"]
    assert_empty @entry.child_entries.reload
  end

  test "a split that doesn't add up or can't be made changes nothing" do
    @entry.update!(amount: 100)
    api_split(@entry, [ "A", "70", nil ], [ "B", "20", nil ], expect: 422)
    api_split(@entry, [ "A", "100", nil ], expect: 422)
    api_split(@entry, [ "A", "100", nil ], [ "B", "0", nil ], expect: 422)
    api_split(@entry, [ " ", "70", nil ], [ "B", "30", nil ], expect: 422)
    api_split(@entry, [ "A", "70", nil, @entry.id ], [ "B", "30", nil ], expect: 422)
    foreign = families(:empty).categories.create!(name: "Theirs", color: "#000000", lucide_icon: "shapes")
    api_split(@entry, [ "A", "70", foreign ], [ "B", "30", nil ], expect: 422)
    api_unsplit(@entry, expect: 422)

    @entry.update!(excluded: true)
    assert_not api_details(@entry)["details"]["can_split"]
    api_split(@entry, [ "A", "70", nil ], [ "B", "30", nil ], expect: 422)
    assert_empty @entry.child_entries
  end

  test "splitting needs the right to change the transaction" do
    sign_in users(:family_member)
    entry = create_transaction(account: accounts(:credit_card), amount: 100)

    assert_not api_details(entry)["details"]["can_split"]
    api_split(entry, [ "A", "70", nil ], [ "B", "30", nil ], expect: 403)
    api_unsplit(entry, expect: 403)
  end

  test "accounts can include those turned off" do
    accounts(:savings).disable!

    assert_not_includes api_get("/accounts")["accounts"].pluck("id"), accounts(:savings).id
    row = api_get("/accounts", include_inactive: true)["accounts"].find { |account| account["id"] == accounts(:savings).id }
    assert_not row["active"]
  end

  test "accounts does not query per row" do
    before = capture_sql_queries { api_get "/accounts" }.size
    3.times { |n| @admin.family.accounts.create!(name: "Extra #{n}", balance: 0, currency: "USD", owner: @admin, accountable: Depository.new) }

    assert_operator capture_sql_queries { api_get "/accounts" }.size, :<=, before
  end

  test "an account's fields can be changed" do
    account = accounts(:savings)
    body = api_account(:patch, account, name: "Buffer", subtype: "savings", notes: "for rent", institution_domain: "https://www.bank.se/x", exclude_from_reports: true, active: false)

    assert_equal [ "Buffer", "Savings", false ], body["account"].values_at("name", "type_label", "active")
    assert_equal [ "for rent", "bank.se", true ], body["details"].values_at("notes", "institution_domain", "exclude_from_reports")
    assert account.reload.locked?(:name)

    assert api_account(:patch, account, active: true)["account"]["active"]
  end

  test "setting an account's balance works its history out again" do
    assert_enqueued_with(job: SyncJob) do
      assert_equal "123.4500", api_account(:patch, accounts(:savings), balance: "123.45")["account"]["balance"]
    end

    link accounts(:savings)
    api_account :patch, accounts(:savings), balance: "1", expect: 422
  end

  test "account values that make no sense are refused, and nothing is saved" do
    [
      {}, { name: "" }, { subtype: "nope" }, { active: "yes" }, { balance: "a lot" }, { available_credit: "10" }, { include_in_finances: true }
    ].each { |body| api_account :patch, accounts(:savings), **body, expect: 422 }
    api_account :patch, accounts(:credit_card), available_credit: "999999999999", expect: 422
    assert_equal "2500.0000", api_account(:patch, accounts(:credit_card), available_credit: "2500")["details"]["available_credit"]

    Account.any_instance.stubs(:save).returns(false)
    api_account :patch, accounts(:savings), name: "Half", balance: "1", expect: 422
    Account.any_instance.unstub(:save)
    assert_equal [ "Savings Account", 10000 ], [ accounts(:savings).reload.name, accounts(:savings).balance ]
  end

  test "an account can be deleted by its owner, unless it is linked" do
    link accounts(:savings)
    api_account :delete, accounts(:savings), expect: 422

    assert_enqueued_with(job: DestroyJob) { api_account :delete, accounts(:loan), expect: 204 }
    api_account :get, accounts(:loan), expect: 404
  end

  test "a member may change a shared account only as far as it was shared" do
    sign_in users(:family_member)

    assert_equal [ true, false, true ], api_account(:get, accounts(:depository))["details"].values_at("can_edit", "owned", "include_in_finances")
    api_account :patch, accounts(:depository), name: "Ours"
    api_account :delete, accounts(:depository), expect: 403
    api_account :patch, accounts(:credit_card), name: "Ours", expect: 403
    assert_equal false, api_account(:patch, accounts(:credit_card), include_in_finances: false)["details"]["include_in_finances"]
    api_account :get, accounts(:savings), expect: 404
    api_sharing :get, accounts(:depository), expect: 403
    api_sharing :patch, accounts(:depository), user_id: users(:family_member).id, permission: nil, expect: 403
    api_balance_updates :post, accounts(:credit_card), date: Date.current, amount: "1", expect: 403
  end

  test "the owner decides who sees an account" do
    member = users(:family_member)
    permission = ->(body) { body["members"].find { |row| row["id"] == member.id }["permission"] }

    assert_nil permission.(api_sharing(:get, accounts(:savings)))
    assert_equal "read_only", permission.(api_sharing(:patch, accounts(:savings), user_id: member.id, permission: "read_only"))
    assert_equal "read_write", permission.(api_sharing(:patch, accounts(:savings), user_id: member.id, permission: "read_write"))
    2.times { assert_nil permission.(api_sharing(:patch, accounts(:savings), user_id: member.id, permission: nil)) }

    api_sharing :patch, accounts(:savings), user_id: member.id, permission: "owner", expect: 422
    api_sharing :patch, accounts(:savings), user_id: member.id, expect: 422
    [ @admin, users(:empty) ].each { |user| api_sharing :patch, accounts(:savings), user_id: user.id, permission: "read_only", expect: 422 }
  end

  test "balances returns a series for the period" do
    account = accounts(:savings)
    [ 2, 1, 0 ].each { |days| account.balances.create!(date: days.days.ago.to_date, balance: 100 + days, currency: "USD", start_cash_balance: 100 + days, flows_factor: 1) }

    get "/api/v1/accounts/#{account.id}/balances", params: { period: "last_7_days" }
    body = assert_contract("get", "/accounts/{id}/balances", 200)

    assert_equal "last_7_days", body["period"]["key"]
    assert_not_empty body["balances"]
    assert_equal body["balances"].pluck("date").sort, body["balances"].pluck("date")
    get "/api/v1/accounts/#{account.id}/balances", params: { period: "nope" }
    assert_contract("get", "/accounts/{id}/balances", 422)
  end

  test "balance updates can be added, corrected and removed" do
    account = accounts(:savings)

    assert_enqueued_with(job: SyncJob) { api_balance_updates(:post, account, date: 3.days.ago.to_date, amount: "900", expect: 201) }
    added = api_balance_updates(:get, account)["balance_updates"].sole
    assert_equal [ 3.days.ago.to_date.to_s, "900.0000", false ], added.values_at("date", "amount", "opening")
    # The same date again replaces it.
    api_balance_updates(:post, account, date: 3.days.ago.to_date, amount: "950", expect: 201)
    assert_equal "950.0000", api_balance_updates(:get, account)["balance_updates"].sole["amount"]

    body = api_balance_update(:patch, added["id"], date: 2.days.ago.to_date, notes: "from the app")
    assert_equal [ 2.days.ago.to_date.to_s, "950.0000", "from the app" ], body["balance_update"].values_at("date", "amount", "notes")
    api_balance_updates :post, account, date: Date.current + 2, amount: "1", expect: 422
    api_balance_updates :post, account, date: Date.current, amount: "x", expect: 422

    api_balance_update :delete, added["id"], expect: 204
    assert_empty api_balance_updates(:get, account)["balance_updates"]
  end

  test "the opening balance can be corrected but not removed" do
    accounts(:savings).set_opening_anchor_balance(balance: 50)
    opening = api_balance_updates(:get, accounts(:savings))["balance_updates"].sole

    assert opening["opening"]
    assert_equal "75.0000", api_balance_update(:patch, opening["id"], amount: "75")["balance_update"]["amount"]
    api_balance_update :delete, opening["id"], expect: 422
  end

  test "a synced account's balance can't be set by hand" do
    link accounts(:savings)
    api_balance_updates :post, accounts(:savings), date: Date.current, amount: "1", expect: 422
  end

  test "balance updates never reach a transaction" do
    api_balance_update :delete, @entry.id, expect: 404
    assert Entry.exists?(@entry.id)
  end

  test "a write needs the token from me" do
    with_forgery_protection do
      api_patch @entry, { category_id: nil }, expect: 403

      token = api_get("/me")["csrf_token"]
      api_patch @entry, { category_id: nil }, headers: { "X-CSRF-Token" => token }
    end
  end

  test "an edited bank transaction can be handed back to bank sync" do
    @entry.update!(external_id: "bank-1", source: "enable_banking")
    assert_not api_details(@entry)["details"]["can_unlock"]

    api_patch @entry, { name: "Mine" }
    assert api_details(@entry)["details"]["can_unlock"]
    assert_not api_request(:post, "/transactions/{id}/unlock", @entry.id, 200, {})["details"]["can_unlock"]
    assert_not @entry.reload.protected_from_sync?
    assert_empty @entry.locked_field_names

    api_patch @entry, { name: "Mine again" }
    account_shares(:depository_shared_with_member).update!(permission: "read_only")
    sign_in users(:family_member)
    assert_not api_details(@entry)["details"]["can_unlock"]
    api_request(:post, "/transactions/{id}/unlock", @entry.id, 403, {})
    assert @entry.reload.protected_from_sync?
  end

  test "two transactions are linked as a transfer and unlinked again" do
    outflow, inflow = create_sides
    other = create_transaction(account: accounts(:credit_card), amount: -250, date: 10.days.ago.to_date)

    body = api_transfer_candidates(outflow)
    assert_equal [ inflow.id, other.id ], body["transactions"].pluck("id")
    assert_not_includes body["accounts"].pluck("id"), outflow.account_id
    assert api_details(outflow)["details"]["can_link_transfer"]

    details = api_transfer(:put, outflow, transaction_id: inflow.id)["details"]
    assert_equal [ inflow.id, false, true ], [ details["transfer"]["other"]["id"], details["transfer"]["suggested"], details["transfer"]["can_unlink"] ]
    assert_not details["can_link_transfer"]
    assert_equal %w[funds_movement funds_movement], [ outflow, inflow ].map { |entry| entry.transaction.reload.kind }
    api_transfer(:put, outflow, transaction_id: other.id, expect: 422)

    assert_nil api_transfer(:delete, inflow)["details"]["transfer"]
    assert_equal %w[standard standard], [ outflow, inflow ].map { |entry| entry.transaction.reload.kind }
    assert RejectedTransfer.exists?(inflow_transaction: inflow.transaction, outflow_transaction: outflow.transaction)
    api_transfer(:delete, inflow, expect: 422)
  end

  test "a suggested transfer is confirmed or turned down" do
    outflow, inflow = create_sides
    suggest = -> { Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction) }
    transfer = suggest.call

    assert api_get("/transactions")["transactions"].find { |row| row["id"] == outflow.id }["transfer_suggested"]
    details = api_details(outflow)["details"]["transfer"]
    assert_equal [ true, true, true ], details.values_at("suggested", "can_confirm", "can_unlink")
    api_transfer(:put, outflow, transaction_id: @entry.id, expect: 422)

    api_transfer(:put, outflow, transaction_id: inflow.id)
    assert transfer.reload.confirmed?
    assert_equal "funds_movement", outflow.transaction.reload.kind

    transfer.destroy!
    [ outflow, inflow ].each(&:reload)
    suggest.call
    assert_nil api_transfer(:delete, outflow)["details"]["transfer"]
    assert_equal 0, Transfer.where(outflow_transaction: outflow.transaction).count
  end

  test "a likely transfer is hinted at until it's turned down" do
    outflow, inflow = create_sides

    assert_equal [ outflow.id, inflow.id ].sort, api_get("/transactions")["transfer_hints"].sort
    assert api_details(outflow)["details"]["transfer_hint"]

    assert_not api_transfer(:delete, outflow)["details"]["transfer_hint"]
    assert_empty api_get("/transactions")["transfer_hints"]
  end

  test "the missing side of a transfer is added to an account" do
    entry = create_transaction(account: accounts(:depository), amount: 250)

    assert_difference -> { accounts(:savings).entries.count }, 1 do
      other = api_transfer(:put, entry, account_id: accounts(:savings).id)["details"]["transfer"]["other"]
      assert_equal [ "-250.0000", accounts(:savings).id ], [ other["amount"], other["account"]["id"] ]
    end
    api_transfer(:put, @entry, account_id: @entry.account_id, expect: 404)
    api_transfer(:put, @entry, expect: 422)
    api_transfer(:put, @entry, account_id: accounts(:savings).id, transaction_id: entry.id, expect: 422)
  end

  test "part of a split can't be linked as a transfer" do
    @entry.update!(amount: 100)
    api_split(@entry, [ "One", "50" ], [ "Two", "50" ])
    part = @entry.child_entries.first

    [ @entry, part ].each do |entry|
      assert_not api_details(entry)["details"]["can_link_transfer"]
      assert_empty api_transfer_candidates(entry)["accounts"]
      api_transfer(:put, entry, account_id: accounts(:savings).id, expect: 422)
    end
  end

  test "transfers follow what the user may do on each account" do
    outflow, inflow = create_sides
    Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction)
    sign_in users(:family_member)
    share(accounts(:depository), "full_control")

    # The savings account isn't shared, so the other side stays unnamed.
    transfer = api_details(outflow)["details"]["transfer"]
    assert_equal [ nil, false, true ], transfer.values_at("other", "can_confirm", "can_unlink")
    api_transfer(:put, outflow, transaction_id: inflow.id, expect: 422)
    api_transfer(:delete, inflow, expect: 404)

    share(accounts(:depository), "read_only")
    api_transfer(:put, outflow, transaction_id: inflow.id, expect: 403)
    api_transfer(:delete, outflow, expect: 403)

    share(accounts(:depository), "full_control")
    api_transfer(:delete, outflow)
    # Not offered: the user can't change the other account.
    assert_empty api_transfer_candidates(outflow)["transactions"]
    api_transfer(:put, outflow, transaction_id: inflow.id, expect: 422)
    api_transfer(:put, outflow, account_id: accounts(:savings).id, expect: 404)
  end

  test "undoing a transfer with a fee on someone else's account is refused" do
    transfer = create_transfer(from_account: accounts(:depository), to_account: accounts(:savings), amount: 50)
    transfer.fee_transactions << create_transaction(account: accounts(:savings), amount: 2).transaction
    outflow = transfer.outflow_transaction.entry
    assert api_details(outflow)["details"]["transfer"]["has_fees"]

    sign_in users(:family_member)
    share(accounts(:depository), "full_control")
    assert_not api_details(outflow)["details"]["transfer"]["can_unlink"]
    api_transfer(:delete, outflow, expect: 403)

    sign_in @admin
    assert_difference "Entry.count", -1 do
      api_transfer(:delete, outflow)
    end
  end

  test "a pending transaction is merged into its booked copy" do
    pending, booked = create_pending_and_booked
    api_patch pending, { notes: "Lunch" }
    suggest_duplicate(pending, booked)

    assert api_get("/transactions")["transactions"].find { |row| row["id"] == pending.id }["possible_duplicate"]
    details = api_details(pending)["details"]
    assert_equal [ true, booked.id ], [ details["can_merge"], details["possible_duplicate"]["id"] ]
    assert_includes api_duplicate_candidates(pending).pluck("id"), booked.id

    body = api_duplicate(:merge, pending, into_id: booked.id)
    assert_equal [ booked.id, "Lunch", false ], [ body["transaction"]["id"], body["details"]["notes"], body["details"]["can_merge"] ]
    assert_not Entry.exists?(pending.id)
  end

  test "a suggested duplicate is dismissed" do
    pending, booked = create_pending_and_booked
    suggest_duplicate(pending, booked)

    assert_nil api_duplicate(:dismiss_duplicate, pending)["details"]["possible_duplicate"]
    assert_equal booked, Entry.find(booked.id)
    api_duplicate(:dismiss_duplicate, booked, expect: 422)
  end

  test "only a pending transaction is merged, and only into a booked one on its account" do
    pending, booked = create_pending_and_booked
    elsewhere = create_transaction(account: accounts(:savings), amount: 30)
    another_pending, = create_pending_and_booked

    assert_empty api_duplicate_candidates(booked)
    [ [ booked, elsewhere ], [ pending, elsewhere ], [ pending, another_pending ], [ pending, pending ] ].each do |from, into|
      assert_no_difference("Entry.count") { api_duplicate(:merge, from, into_id: into.id, expect: 422) }
    end
    assert_not pending.transaction.reload.has_potential_duplicate?

    sign_in users(:family_member)
    share(accounts(:depository), "read_only")
    assert_empty api_duplicate_candidates(pending)
    api_duplicate(:merge, pending, into_id: booked.id, expect: 403)
    api_duplicate(:dismiss_duplicate, pending, expect: 403)
  end

  test "a refused merge leaves both transactions as they were" do
    pending, booked = create_pending_and_booked
    Transaction.any_instance.stubs(:merge_with_duplicate!).returns(false)

    assert_no_difference("Entry.count") { api_duplicate(:merge, pending, into_id: booked.id, expect: 422) }
    assert_not pending.transaction.reload.has_potential_duplicate?
  end

  test "files are attached, opened and deleted" do
    body = api_attach(@entry, "profile_image.png", "square-placeholder.png")
    attachments = body["details"]["attachments"]
    assert_equal [ %w[profile_image.png image/png], %w[square-placeholder.png image/png] ], attachments.map { |file| file.values_at("filename", "content_type") }

    # The same file again changes nothing.
    assert_equal 2, api_attach(@entry, "profile_image.png")["details"]["attachments"].size

    path = "/api/v1/transactions/#{@entry.id}/attachments/#{attachments.first["id"]}"
    get path, params: { download: true }
    assert_response :found
    assert_includes response.location, "disposition=attachment"
    get path
    assert_includes response.location, "disposition=inline"

    delete path
    body = assert_contract("delete", "/transactions/{id}/attachments/{attachment_id}", 200)
    assert_equal [ "square-placeholder.png" ], body["details"]["attachments"].pluck("filename")
    delete path
    assert_contract("delete", "/transactions/{id}/attachments/{attachment_id}", 404)
  end

  test "files of the wrong type, none and too many are refused" do
    assert_match "unsupported format", api_attach(@entry, "test.txt", expect: 422)["error"]
    api_attach(@entry, expect: 422)
    post "/api/v1/transactions/#{@entry.id}/attachments", params: { attachments: [ "text" ] }
    assert_contract("post", "/transactions/{id}/attachments", 422)

    api_attach(@entry, *Array.new(21, "profile_image.png"), expect: 422)
    assert_empty api_details(@entry)["details"]["attachments"]
  end

  test "attachments follow what the user may do on the account" do
    id = api_attach(@entry, "profile_image.png")["details"]["attachments"].first["id"]
    elsewhere = create_transaction(account: accounts(:savings), amount: 5)
    hidden_id = api_attach(elsewhere, "profile_image.png")["details"]["attachments"].first["id"]
    path = "/transactions/{id}/attachments/{attachment_id}"
    sign_in users(:family_member)

    share(accounts(:depository), "read_only")
    details = api_details(@entry)["details"]
    assert_equal [ 1, false, false ], [ details["attachments"].size, details["can_attach"], details["can_delete_attachments"] ]
    api_attach(@entry, "square-placeholder.png", expect: 403)
    get "/api/v1/transactions/#{@entry.id}/attachments/#{id}"
    assert_response :found

    share(accounts(:depository), "read_write")
    api_attach(@entry, "square-placeholder.png")
    delete "/api/v1/transactions/#{@entry.id}/attachments/#{id}"
    assert_contract("delete", path, 403)

    [ elsewhere, @entry ].each do |entry|
      get "/api/v1/transactions/#{entry.id}/attachments/#{hidden_id}"
      assert_contract("get", path, 404)
    end
  end

  test "uncategorized transactions come in groups, the largest first" do
    categorize_everything
    cafe = [ 3, 4 ].map { |amount| create_transaction(account: accounts(:depository), name: "Cafe", amount: amount) }
    refund = create_transaction(account: accounts(:depository), name: "Cafe", amount: -3)

    body = api_get("/transactions/uncategorized")
    assert_equal [ 3, "Cafe", "expense", 2 ], [ body["remaining"], *body["group"].values_at("name", "type", "count") ]
    assert_equal cafe.map(&:id).sort, body["group"]["transactions"].pluck("id").sort
    assert_equal [ refund.id ], api_get("/transactions/uncategorized", skip: 1)["group"]["transactions"].pluck("id")
    assert_nil api_get("/transactions/uncategorized", skip: 2)["group"]
    api_get("/transactions/uncategorized", skip: "-1", expect: 422)

    api_bulk(:bulk_update, cafe, category_id: categories(:food_and_drink).id)
    body = api_get("/transactions/uncategorized", skip: 0)
    assert_equal [ 1, "income" ], [ body["remaining"], body["group"]["type"] ]
  end

  test "only transactions the user may categorize are offered" do
    categorize_everything
    create_transaction(account: accounts(:depository), name: "Cafe", amount: 3)
    sign_in users(:family_member)

    share(accounts(:depository), "read_only")
    assert_equal [ 0, nil ], api_get("/transactions/uncategorized").values_at("remaining", "group")
    share(accounts(:depository), "read_write")
    assert_equal 1, api_get("/transactions/uncategorized")["remaining"]
  end

  test "AI is started only when it's set up and turned on" do
    categorize_everything
    create_transaction(account: accounts(:depository), name: "Cafe", amount: 3)
    start = ->(expect) { api_request(:post, "/transactions/auto_categorize", nil, expect, {}) }

    Provider::Openai.stubs(:configured?).returns(false)
    assert_not api_get("/transactions/uncategorized")["can_auto_categorize"]
    assert_no_enqueued_jobs(only: AutoCategorizeJob) { start.call(422) }

    Provider::Openai.stubs(:configured?).returns(true)
    @admin.update!(ai_enabled: false)
    start.call(422)

    @admin.update!(ai_enabled: true)
    assert api_get("/transactions/uncategorized")["can_auto_categorize"]
    assert_enqueued_with(job: AutoCategorizeJob) { assert_equal 1, start.call(202)["count"] }
  end

  test "a category is added, changed and deleted" do
    category = api_label(:post, "categories", name: " Coffee ", expect: 201)
    assert_equal [ "Coffee", "coffee" ], category.values_at("name", "icon")
    assert_includes Category::COLORS, category["color"]

    id = category["id"]
    parent = categories(:income)
    changed = api_label(:patch, "categories", id:, name: "Espresso", icon: "cake", parent_id: parent.id)
    assert_equal [ "Espresso", "cake", parent.id, parent.color ], changed.values_at("name", "icon", "parent_id", "color")
    assert_nil api_label(:patch, "categories", id:, parent_id: nil)["parent_id"]

    @entry.transaction.update!(category_id: id)
    api_label(:delete, "categories", id:, replacement_id: parent.id, expect: 204)
    assert_equal parent, @entry.transaction.reload.category

    api_label(:delete, "categories", id: parent.id, expect: 204)
    assert_nil @entry.transaction.reload.category
    api_label(:delete, "categories", id: parent.id, expect: 404)
  end

  test "categories that make no sense are refused" do
    food, restaurants, income = categories(:food_and_drink), categories(:subcategory), categories(:income)
    foreign = families(:empty).categories.create!(name: "Theirs", color: "#000000", lucide_icon: "tag")

    [ {}, { name: "" }, { name: income.name }, { name: "A", color: "red" }, { name: "A", icon: "nope" },
      { name: "A", parent_id: foreign.id }, { name: "A", parent_id: restaurants.id } ].each do |body|
      api_label(:post, "categories", expect: 422, **body)
    end
    [ { parent_id: food.id }, { parent_id: income.id }, { name: nil } ].each do |body|
      api_label(:patch, "categories", id: food.id, expect: 422, **body)
    end
    [ food.id, foreign.id ].each { |id| api_label(:delete, "categories", id: food.id, replacement_id: id, expect: 422) }
    api_label(:patch, "categories", id: foreign.id, name: "Mine", expect: 404)
    assert Category.exists?(food.id)
  end

  test "categories are merged into one" do
    food, income = categories(:food_and_drink), categories(:income)
    @entry.transaction.update!(category: food)

    api_merge("categories", categories(:subcategory), [ food ], expect: 422)
    api_merge("categories", income, [ income ], expect: 422)
    api_merge("categories", income, [], expect: 422)

    assert_equal 1, api_merge("categories", income, [ food ])["count"]
    assert_equal income, @entry.transaction.reload.category
    assert_equal income, categories(:subcategory).reload.parent
    assert_not Category.exists?(food.id)
  end

  test "the usual categories are added, but not while adding is locked" do
    @admin.family.update!(categories_locked: true)
    post "/api/v1/categories/defaults"
    assert_contract("post", "/categories/defaults", 422)
    api_label(:post, "categories", name: "Coffee", expect: 422)
    assert api_get("/categories")["locked"]
    api_label(:patch, "categories", id: categories(:income).id, name: "Pay")

    @admin.family.update!(categories_locked: false)
    post "/api/v1/categories/defaults"
    assert_includes assert_contract("post", "/categories/defaults", 200)["categories"].pluck("name"), "Groceries"
  end

  test "a tag is added, changed and deleted" do
    id = api_label(:post, "tags", name: "Holiday", color: "#123456", expect: 201)["id"]
    assert_equal [ "Summer", "#123456" ], api_label(:patch, "tags", id:, name: "Summer").values_at("name", "color")
    api_label(:post, "tags", name: "Summer", expect: 422)
    api_label(:patch, "tags", id:, color: "red", expect: 422)

    @entry.transaction.update!(tag_ids: [ id ])
    api_label(:delete, "tags", id:, replacement_id: id, expect: 422)
    api_label(:delete, "tags", id:, replacement_id: tags(:one).id, expect: 204)
    assert_equal [ tags(:one) ], @entry.transaction.reload.tags.to_a
  end

  test "an own merchant is added, changed and deleted" do
    merchant = api_label(:post, "merchants", name: "Corner shop", website_url: "corner.example", expect: 201)
    id = merchant["id"]
    assert_equal [ true, "corner.example" ], merchant.values_at("own", "website_url")
    assert_nil api_label(:patch, "merchants", id:, website_url: nil)["website_url"]
    api_label(:patch, "merchants", id:, name: merchants(:amazon).name, expect: 422)

    @entry.transaction.update!(merchant_id: id)
    api_label(:delete, "merchants", id:, expect: 204)
    assert_nil @entry.transaction.reload.merchant
  end

  test "changing a bank's merchant makes an own copy" do
    shop = create_provider_merchant
    theirs = create_transaction(account: families(:empty).accounts.create!(name: "Theirs", balance: 0, currency: "USD", accountable: Depository.new))
    theirs.transaction.update!(merchant: shop)

    assert_equal shop.id, api_label(:patch, "merchants", id: shop.id, name: shop.name, website_url: nil)["id"]

    copy = api_label(:patch, "merchants", id: shop.id, name: "Shop")
    assert copy["own"]
    assert_equal copy["id"], @entry.transaction.reload.merchant_id
    assert_equal shop, theirs.transaction.reload.merchant
    assert_equal "SHOP 123", shop.reload.name
  end

  test "a removed bank merchant can still be picked but not changed" do
    shop = create_provider_merchant
    api_label(:delete, "merchants", id: shop.id, expect: 204)

    assert_nil @entry.transaction.reload.merchant
    list = api_get("/merchants")
    assert_equal [ shop.id ], list["removed_ids"]
    assert_includes list["merchants"].pluck("id"), shop.id
    api_label(:patch, "merchants", id: shop.id, name: "Shop", expect: 404)
  end

  test "merchants are merged into one" do
    shop, amazon = create_provider_merchant, merchants(:amazon)
    foreign = families(:empty).merchants.create!(name: "Theirs")

    api_merge("merchants", amazon, [ shop, foreign ], expect: 422)
    assert_equal 2, api_merge("merchants", amazon, [ shop, merchants(:netflix) ])["count"]
    assert_equal amazon, @entry.transaction.reload.merchant
    assert Merchant.exists?(shop.id)
    assert_not Merchant.exists?(merchants(:netflix).id)
  end

  test "an own merchant's logo is uploaded and removed" do
    amazon = merchants(:amazon)
    assert api_logo(amazon, "profile_image.png")["uploaded_logo"]
    api_logo(amazon, "test.txt", expect: 422)
    api_logo(create_provider_merchant, "profile_image.png", expect: 422)
    put "/api/v1/merchants/#{amazon.id}/logo", params: { logo: "text" }
    assert_contract("put", "/merchants/{id}/logo", 422)
    assert amazon.reload.logo.attached?

    assert_not api_request(:delete, "/merchants/{id}/logo", amazon.id, 200, nil)["uploaded_logo"]
    assert_not amazon.reload.logo.attached?
  end

  test "guests can't change categories, tags or merchants" do
    users(:family_member).update!(role: :guest)
    sign_in users(:family_member)

    { "categories" => categories(:income), "tags" => tags(:one), "merchants" => merchants(:amazon) }.each do |kind, record|
      api_get "/#{kind}"
      api_label(:post, kind, name: "New", expect: 403)
      api_label(:patch, kind, id: record.id, name: "New", expect: 403)
      api_label(:delete, kind, id: record.id, expect: 403)
      assert record.class.exists?(record.id)
    end
    api_merge("categories", categories(:income), [ categories(:food_and_drink) ], expect: 403)
    api_merge("merchants", merchants(:amazon), [ merchants(:netflix) ], expect: 403)
    api_logo(merchants(:amazon), "profile_image.png", expect: 403)
    api_request(:delete, "/merchants/{id}/logo", merchants(:amazon).id, 403, nil)
    post "/api/v1/categories/defaults"
    assert_contract("post", "/categories/defaults", 403)
  end

  test "the profile and preferences can be changed" do
    body = api_json(:patch, "/me", first_name: "Robert", last_name: "", theme: "dark", default_period: "last_7_days", ai_enabled: false)
    assert_equal [ "Robert", "Robert", nil, "dark", "last_7_days", false ], body.values_at("name", "first_name", "last_name", "theme", "default_period", "ai_enabled")

    [ { theme: "pink" }, { default_period: "never" }, { ai_enabled: "yes" }, { first_name: nil }, { email: "nope" }, { email: users(:family_member).email } ].each do |changes|
      with_email_confirmation(false) { api_json(:patch, "/me", expect: 422, **changes) }
    end
    assert_equal "Robert", @admin.reload.first_name
  end

  test "a new email is used at once or once confirmed" do
    with_email_confirmation(true) do
      assert_enqueued_emails(1) { api_json(:patch, "/me", email: "new@bobdylan.com") }
      body = api_get("/me")
      assert_equal [ "bob@bobdylan.com", "new@bobdylan.com" ], body.values_at("email", "unconfirmed_email")
    end
    with_email_confirmation(false) do
      assert_equal "other@bobdylan.com", api_json(:patch, "/me", email: " Other@bobdylan.com ")["email"]
    end
  end

  test "the picture is uploaded and removed" do
    put "/api/v1/me/picture", params: { picture: fixture_file_upload("profile_image.png") }
    assert_match %r{\A/}, assert_contract("put", "/me/picture", 200)["picture_url"]
    put "/api/v1/me/picture", params: { picture: "text" }
    assert_contract("put", "/me/picture", 422)
    assert_nil api_json(:delete, "/me/picture")["picture_url"]
    put "/api/v1/me/picture", params: { picture: fixture_file_upload("test.txt") }
    assert_contract("put", "/me/picture", 422)
  end

  test "changing the password takes the current one and signs out other devices" do
    other = @admin.sessions.create!
    changed = "Another1password!"

    [ [ changed, "wrong" ], [ "short", user_password_test ], [ "", user_password_test ] ].each do |password, current_password|
      api_json(:put, "/me/password", password:, current_password:, expect: 422)
    end
    api_json(:put, "/me/password", password: changed, expect: 422)
    assert Session.exists?(other.id)

    assert_difference -> { SecurityAuditLog.count }, 1 do
      api_json(:put, "/me/password", password: changed, current_password: user_password_test, expect: 204)
    end
    assert @admin.reload.authenticate(changed)
    assert_not Session.exists?(other.id)
    api_get "/me"
  end

  test "guessing the password is limited" do
    Api::V1::MeController.cache_store.stubs(:increment).returns(11)
    api_json(:put, "/me/password", password: "Another1password!", current_password: "guess", expect: 429)
    api_json(:post, "/me/passkeys/options", password: "guess", expect: 429)
    api_json(:post, "/me/passkeys", password: "guess", credential: {}, expect: 429)
  end

  test "a passkey is added with the password and removed" do
    client = WebAuthn::FakeClient.new("http://www.example.com")
    api_json(:post, "/me/passkeys/options", password: "wrong", expect: 422)

    options = api_json(:post, "/me/passkeys/options", password: user_password_test)["options"]
    assert_equal "required", options.dig("authenticatorSelection", "residentKey")
    credential = client.create(challenge: options["challenge"], rp_id: "www.example.com", user_verified: true)
    api_json(:post, "/me/passkeys", password: "wrong", credential:, expect: 422)

    passkeys = api_json(:post, "/me/passkeys", password: user_password_test, name: "Phone", credential:, expect: 201)["passkeys"]
    assert_equal [ "Phone" ], passkeys.pluck("name")
    # Each challenge works once.
    api_json(:post, "/me/passkeys", password: user_password_test, credential:, expect: 422)
    api_json(:post, "/me/passkeys/options", password: user_password_test)
    api_json(:post, "/me/passkeys", password: user_password_test, credential: { id: "x" }, expect: 422)

    foreign = users(:family_member).webauthn_credentials.create!(nickname: "Theirs", credential_id: "theirs", public_key: "key")
    api_request(:delete, "/me/passkeys/{id}", foreign.id, 404, nil)
    api_request(:delete, "/me/passkeys/{id}", passkeys.first["id"], 204, nil)
    assert_empty api_get("/me/passkeys")["passkeys"]
  end

  test "signing out ends the session" do
    api_json(:delete, "/session", expect: 204)
    api_get "/me", expect: 401
  end

  test "a user can delete themselves, but an admin not before the others" do
    api_json(:delete, "/me", expect: 422)
    assert @admin.reload.active?

    sign_in users(:family_member)
    api_json(:delete, "/me", expect: 204)
    assert_not users(:family_member).reload.active?
    api_get "/me", expect: 401
  end

  test "the family can be changed" do
    body = api_json(:patch, "/family", name: "Home", country: "SE", timezone: "Europe/Stockholm", month_start_day: 25,
      default_account_sharing: "private", auto_generate_transaction_names: true)
    assert_equal [ "Home", "SE", "Europe/Stockholm", 25, "private", true ],
      body.values_at("name", "country", "timezone", "month_start_day", "default_account_sharing", "auto_generate_transaction_names")
    assert_includes body["timezones"].pluck("value"), "Europe/Stockholm"

    [ { country: "XX" }, { timezone: "Mars" }, { month_start_day: 31 }, { month_start_day: "5" }, { default_account_sharing: "maybe" } ].each do |changes|
      api_json(:patch, "/family", expect: 422, **changes)
    end

    sign_in users(:family_member)
    api_json(:patch, "/family", month_start_day: 1)
    api_json(:patch, "/family", name: "Mine", expect: 403)
    users(:family_member).update!(role: :guest)
    api_json(:patch, "/family", month_start_day: 2, expect: 403)
  end

  test "a removed member's accounts go to an admin" do
    member = users(:family_member)
    account = accounts(:depository)
    account.update!(owner: member)

    api_request(:delete, "/family/members/{id}", @admin.id, 422, nil)
    api_request(:delete, "/family/members/{id}", users(:empty).id, 404, nil)
    api_request(:delete, "/family/members/{id}", member.id, 204, nil)

    assert_not User.exists?(member.id)
    assert_equal @admin, account.reload.owner
  end

  test "a member who can't be removed keeps their accounts" do
    member = users(:family_member)
    accounts(:depository).update!(owner: member)
    User.any_instance.stubs(:destroy).returns(false)

    api_request(:delete, "/family/members/{id}", member.id, 422, nil)
    assert_equal member, accounts(:depository).reload.owner
  end

  test "someone is invited and the invitation withdrawn" do
    invitation = api_json(:post, "/family/invitations", email: "wife@example.com", role: "admin", expect: 201)
    api_json(:post, "/family/invitations", email: "wife@example.com", role: "member", expect: 422)
    api_json(:post, "/family/invitations", email: "x@example.com", role: "super_admin", expect: 422)
    api_json(:post, "/family/invitations", email: @admin.email, role: "member", expect: 422)

    assert_includes api_get("/family")["invitations"].pluck("id"), invitation["id"]
    api_request(:delete, "/family/invitations/{id}", invitations(:other_family).id, 404, nil)
    api_request(:delete, "/family/invitations/{id}", invitation["id"], 204, nil)
    assert_not Invitation.exists?(invitation["id"])
  end

  test "only an admin on their own server gets the invitation link" do
    with_self_hosting do
      url = api_get("/family")["invitations"].first["url"]
      get url
      assert_response :success

      sign_in users(:family_member)
      assert_equal [ nil ], api_get("/family")["invitations"].pluck("url").uniq
    end
  end

  test "only an admin manages members and recalculates balances" do
    assert_enqueued_with(job: DataCacheClearJob) { post "/api/v1/family/clear_cache" }
    assert_response :accepted

    sign_in users(:family_member)
    api_json(:post, "/family/invitations", email: "x@example.com", role: "member", expect: 403)
    api_request(:delete, "/family/invitations/{id}", invitations(:one).id, 403, nil)
    api_request(:delete, "/family/members/{id}", @admin.id, 403, nil)
    api_json(:post, "/family/clear_cache", expect: 403)
  end

  test "server settings are for the server's admins" do
    api_get "/server_settings", expect: 403
    with_self_hosting do
      api_get "/server_settings", expect: 403
      assert_not api_get("/me")["manages_server"]
      api_json(:patch, "/server_settings", openai_model: "x", expect: 403)
    end
  end

  test "server settings can be changed, and all are checked before any is saved" do
    as_server_admin do
      assert api_get("/me")["manages_server"]
      AutoSyncScheduler.expects(:sync!)
      @admin.family.update!(timezone: "Europe/Stockholm")

      body = api_json(:patch, "/server_settings", auto_sync_time: "03:15", openai_access_token: " key ", openai_model: "local", openai_uri_base: "http://ai.test/v1",
        openai_json_mode: "none", llm_max_items_per_call: 5, brand_fetch_client_id: "abc", require_email_confirmation: false, onboarding_state: "closed")
      assert_equal [ "03:15", "Europe/Stockholm", true, "local", "none", 5, "closed" ],
        body.values_at("auto_sync_time", "auto_sync_timezone", "openai_access_token_set", "openai_model", "openai_json_mode", "llm_max_items_per_call", "onboarding_state")
      assert_equal "key", Setting.openai_access_token
      assert_not_includes response.body, '"key"'

      [ { auto_sync_time: "25:00" }, { openai_model: nil }, { llm_max_items_per_call: 0 }, { openai_json_mode: "x" }, { onboarding_state: "x" } ].each do |changes|
        api_json(:patch, "/server_settings", brand_fetch_client_id: "changed", expect: 422, **changes)
      end
      assert_equal "abc", Setting.brand_fetch_client_id

      body = api_json(:patch, "/server_settings", openai_access_token: nil, openai_uri_base: nil, openai_model: nil, llm_max_items_per_call: nil)
      assert_equal [ false, nil, nil ], body.values_at("openai_access_token_set", "openai_model", "llm_max_items_per_call")
    end
  end

  test "a setting from the environment can't be changed" do
    as_server_admin do
      with_env_overrides("OPENAI_MODEL" => "from-env") do
        assert_equal [ [ "openai_model" ], "from-env" ], api_get("/server_settings").values_at("locked", "openai_model")
        api_json(:patch, "/server_settings", openai_model: "mine", expect: 422)
      end
    end
  end

  test "a schedule that can't be updated is reported" do
    as_server_admin do
      AutoSyncScheduler.stubs(:sync!).raises("Redis is gone")
      assert_match "schedule", api_json(:patch, "/server_settings", auto_sync_enabled: false, expect: 422)["error"]
    end
  end

  test "only a super admin decides who can sign up" do
    with_self_hosting do
      User.any_instance.stubs(:manages_instance_settings?).returns(true)
      api_get "/server_settings"
      api_json(:patch, "/server_settings", onboarding_state: "open", expect: 403)
    end
  end

  test "a bank is connected, first with the application and later with a copy of it" do
    @admin.family.enable_banking_items.destroy_all
    key = OpenSSL::PKey::RSA.new(2048).to_pem
    api_json(:post, "/bank_connections", country: "SE", application_id: "app", private_key: "nonsense", expect: 422)
    api_json(:post, "/bank_connections", country: "XX", application_id: "app", private_key: key, expect: 422)
    first = api_json(:post, "/bank_connections", country: "SE", application_id: "app", private_key: key, expect: 201)
    assert_equal "not_connected", first["status"]
    api_request(:patch, "/bank_connections/{id}", first["id"], 200, { application_id: "second-app" })
    api_request(:post, "/bank_connections/{id}/authorize", first["id"], 422, {})

    stub_bank_sign_in
    connect_bank(first["id"], "Test Bank", "FI")
    assert_match(/\Anext-/, @sent_state)
    get callback_enable_banking_items_url, params: { code: "code", state: @sent_state }
    assert_redirected_to "/next/settings/banks?result=connected"

    body = api_get("/bank_connections")
    connection = body["connections"].sole
    assert_equal [ "Test Bank", "FI", "connected", true ], connection.values_at("bank", "country", "status", "syncing")
    assert_equal [ "Salary", "3000", nil, "depository", "checking" ], connection["accounts"].sole.values_at("name", "iban_end", "account", "suggested_type", "suggested_subtype")
    assert_not_includes response.body, "PRIVATE KEY"
    assert_not_includes response.body, "second-app"

    api_request(:patch, "/bank_connections/{id}", first["id"], 422, { application_id: "third" })
    assert_difference -> { @admin.family.enable_banking_items.count }, 1 do
      2.times { connect_bank(first["id"], "Other Bank", "SE") }
    end
    assert_equal [ "Other Bank", "second-app" ], @admin.family.enable_banking_items.ordered.first.values_at(:aspsp_name, :application_id)
  end

  test "a refused or made-up bank sign-in changes nothing" do
    { { error: "access_denied", state: "next-x" } => "denied", { code: "code", state: "next-made-up" } => "failed" }.each do |params, result|
      get callback_enable_banking_items_url, params: params
      assert_redirected_to "/next/settings/banks?result=#{result}"
    end
  end

  test "access to a bank is renewed on the same connection" do
    stub_bank_sign_in
    item = enable_banking_items(:one)
    item.update!(session_expires_at: 1.day.ago)
    assert_equal "expired", api_get("/bank_connections")["connections"].sole["status"]

    assert_no_difference -> { EnableBankingItem.count } do
      api_request(:post, "/bank_connections/{id}/authorize", item.id, 200, {})
    end
    get callback_enable_banking_items_url, params: { code: "code", state: @sent_state }
    assert item.reload.session_valid?
  end

  test "only Enable Banking's own pages are passed on, and its errors are explained" do
    item = enable_banking_items(:one)
    stub_bank_sign_in(url: "https://enablebanking.com.evil.test/")
    api_request(:post, "/bank_connections/{id}/authorize", item.id, 422, {})

    Provider::EnableBanking.new.stubs(:start_authorization).raises(Provider::EnableBanking::EnableBankingError.new("REDIRECT_URI_NOT_ALLOWED"))
    assert_match "/enable_banking_items/callback", api_request(:post, "/bank_connections/{id}/authorize", item.id, 422, {})["error"]
  end

  test "banks are listed by name with those in beta last" do
    Provider::EnableBanking.any_instance.stubs(:get_aspsps).with(country: "SE")
      .returns(aspsps: [ { name: "Alfa", beta: true }, { name: "swedbank", bic: "SWED" }, { name: "Nordea" } ])
    item = enable_banking_items(:one)
    item.update!(client_certificate: OpenSSL::PKey::RSA.new(2048).to_pem)

    get "/api/v1/bank_connections/#{item.id}/banks", params: { country: "SE" }
    assert_equal %w[Nordea swedbank Alfa], assert_contract("get", "/bank_connections/{id}/banks", 200)["banks"].pluck("name")
    get "/api/v1/bank_connections/#{item.id}/banks", params: { country: "XX" }
    assert_contract("get", "/bank_connections/{id}/banks", 422)
  end

  test "accounts at the bank are added, linked or left out" do
    AccountProvider.delete_all
    item = enable_banking_items(:one)
    added = enable_banking_accounts(:one)
    linked, ignored = %w[b c].map { |uid| item.enable_banking_accounts.create!(name: uid, uid: uid, currency: "USD") }
    manual = accounts(:depository)

    assert_enqueued_with(job: SyncJob) do
      set_up_accounts(item, [
        { id: added.id, action: "create", type: "credit_card" },
        { id: linked.id, action: "link", account_id: manual.id },
        { id: ignored.id, action: "ignore" }
      ], sync_start_date: "2026-01-01")
    end
    body = api_get("/bank_connections")["connections"].sole

    assert_equal "2026-01-01", body["sync_start_date"]
    assert_equal [ "CreditCard", 5000 ], [ added.reload.account.accountable_type, added.account.balance ]
    assert_equal manual, linked.reload.account
    assert ignored.reload.ignored?

    # Someone who left one out can still take it back.
    set_up_accounts(item, [ { id: ignored.id, action: "create", type: "depository", subtype: "savings" } ])
    assert_not ignored.reload.ignored?
  end

  test "setting up accounts is all or nothing" do
    AccountProvider.delete_all
    item = enable_banking_items(:one)
    first = enable_banking_accounts(:one)
    second = item.enable_banking_accounts.create!(name: "b", uid: "b", currency: "USD")
    add = { id: first.id, action: "create", type: "depository" }

    assert_no_difference [ "Account.count", "AccountProvider.count" ] do
      set_up_accounts(item, [ add, { id: second.id, action: "link", account_id: accounts(:loan).id } ], expect: 422)
      set_up_accounts(item, [ add, { id: second.id, action: "create", type: "depository", subtype: "mortgage" } ], expect: 422)
      set_up_accounts(item, [ add, add ], expect: 422)
      set_up_accounts(item, [ add, { id: SecureRandom.uuid, action: "ignore" } ], expect: 404)
      set_up_accounts(item, [], expect: 422)
    end

    set_up_accounts(item, [ add ])
    set_up_accounts(item, [ add ], expect: 422)
  end

  test "how often a bank syncs can be changed" do
    item = enable_banking_items(:one)
    assert_equal 60, api_request(:patch, "/bank_connections/{id}", item.id, 200, { sync_interval_minutes: 60 })["sync_interval_minutes"]
    api_request(:patch, "/bank_connections/{id}", item.id, 422, { sync_interval_minutes: 7 })
    assert_nil api_request(:patch, "/bank_connections/{id}", item.id, 200, { sync_interval_minutes: nil })["sync_interval_minutes"]
  end

  test "a disconnected bank leaves its accounts" do
    item = enable_banking_items(:one)
    account = accounts(:depository)
    AccountProvider.delete_all
    AccountProvider.create!(account:, provider: enable_banking_accounts(:one))
    EnableBankingItem.any_instance.expects(:revoke_session)

    api_request(:delete, "/bank_connections/{id}", item.id, 204, nil)
    assert_not account.reload.linked?
    assert_empty api_get("/bank_connections")["connections"]
  end

  test "a bank whose private key can't be read can still be removed" do
    api_request(:delete, "/bank_connections/{id}", enable_banking_items(:one).id, 204, nil)
    assert_nil enable_banking_items(:one).reload.session_id
  end

  test "problems in the latest sync are listed" do
    enable_banking_items(:one).syncs.create!(status: :failed, error: "Bank is down",
      sync_stats: { "tx_imported" => 3, "rate_limited" => true, "errors" => [ { "message" => "Bank is down" }, { "message" => "No access" } ] })

    connection = api_get("/bank_connections")["connections"].sole
    assert_equal [ 3, true, [ "Bank is down", "No access" ] ], connection.values_at("imported", "rate_limited", "problems")
  end

  test "syncs are started and stopped" do
    assert_not api_get("/sync")["syncing"]
    assert api_json(:post, "/sync")["syncing"]
    assert_no_difference(-> { Sync.count }) { api_json(:post, "/sync") }
    assert_not api_json(:delete, "/sync")["syncing"]

    item = enable_banking_items(:one)
    assert api_request(:post, "/bank_connections/{bank_connection_id}/sync", item.id, 200, nil)["syncing"]
    assert_not api_request(:delete, "/bank_connections/{bank_connection_id}/sync", item.id, 200, nil)["syncing"]
  end

  test "the first look at the sync each day starts one, unless the family turned that off" do
    family = @admin.family
    family.syncs.update_all(created_at: 2.days.ago)

    family.update!(auto_sync_on_login: false)
    assert_no_difference(-> { family.syncs.count }) { api_get("/sync") }

    family.update!(auto_sync_on_login: true)
    assert_no_difference(-> { family.syncs.count }) { api_json(:delete, "/sync") }
    assert_difference(-> { family.syncs.count }, 1) { 2.times { assert api_get("/sync")["syncing"] } }
  end

  test "an account syncs with its bank until it's unlinked" do
    account = accounts(:depository)
    AccountProvider.delete_all
    api_request(:delete, "/accounts/{id}/bank_link", account.id, 422, nil)
    AccountProvider.create!(account:, provider: enable_banking_accounts(:one))

    assert_difference(-> { enable_banking_items(:one).syncs.count }) { api_request(:post, "/accounts/{account_id}/sync", account.id, 200, nil) }
    details = api_request(:get, "/accounts/{id}", account.id, 200, nil)["details"]
    assert_equal [ true, false ], [ details["syncing"], details["bank"]["needs_authorization"] ]

    assert_nil api_request(:delete, "/accounts/{id}/bank_link", account.id, 200, nil)["details"]["bank"]
    assert EnableBankingAccount.exists?(enable_banking_accounts(:one).id)
  end

  test "only an admin manages banks, and only the family's own" do
    foreign = families(:empty).enable_banking_items.create!(name: "x", country_code: "SE", application_id: "x", client_certificate: "x")
    api_request(:post, "/bank_connections/{id}/authorize", foreign.id, 404, {})
    api_request(:delete, "/bank_connections/{id}", foreign.id, 404, nil)
    api_request(:post, "/bank_connections/{bank_connection_id}/sync", foreign.id, 404, nil)

    item = enable_banking_items(:one)
    sign_in users(:family_member)
    api_get "/bank_connections", expect: 403
    api_request(:delete, "/bank_connections/{id}", item.id, 403, nil)
    api_request(:post, "/bank_connections/{id}/authorize", item.id, 403, {})
    api_request(:post, "/bank_connections/{bank_connection_id}/sync", item.id, 403, nil)
    set_up_accounts(item, [ { id: enable_banking_accounts(:one).id, action: "ignore" } ], expect: 403)

    account = accounts(:depository)
    share(account, "read_only")
    api_request(:delete, "/accounts/{id}/bank_link", account.id, 403, nil)
  end

  private
    def set_up_accounts(item, accounts, expect: 200, **settings)
      api_request(:post, "/bank_connections/{id}/accounts", item.id, expect, { accounts:, **settings })
    end

    def connect_bank(id, bank, country)
      api_request(:post, "/bank_connections/{id}/authorize", id, 200, { bank:, country: })
    end

    # Keeps the state sent to the bank in @sent_state.
    def stub_bank_sign_in(url: "https://api.enablebanking.com/auth/redirect/abc")
      provider = mock
      provider.stubs(:get_aspsps).returns(aspsps: [])
      provider.stubs(:start_authorization).with { |**options| @sent_state = options[:state] }.returns(url: url, authorization_id: "auth")
      provider.stubs(:create_session).returns(session_id: "session", access: { valid_until: 90.days.from_now.iso8601 },
        accounts: [ { uid: SecureRandom.uuid, identification_hash: "hash", name: "Salary", currency: "SEK", cash_account_type: "CACC", account_id: { iban: "SE4550000000058398253000" } } ]) # pipelock:ignore IBAN
      Provider::EnableBanking.stubs(:new).returns(provider)
    end

    # Any request with a body but no id.
    def api_json(verb, path, expect: 200, **body)
      api_request(verb, path, nil, expect, body)
    end

    def with_email_confirmation(required)
      with_self_hosting do
        Setting.require_email_confirmation = required
        yield
      end
    end

    def as_server_admin(&)
      @admin.update!(role: :super_admin)
      with_self_hosting(&)
    end

    def api_label(verb, kind, id: nil, expect: 200, **body)
      api_request(verb, id ? "/#{kind}/{id}" : "/#{kind}", id, expect, body)
    end

    def api_merge(kind, target, sources, expect: 200)
      post "/api/v1/#{kind}/merge", params: { target_id: target.id, source_ids: sources.map(&:id) }, as: :json
      assert_contract("post", "/#{kind}/merge", expect)
    end

    def api_logo(merchant, filename, expect: 200)
      put "/api/v1/merchants/#{merchant.id}/logo", params: { logo: fixture_file_upload(filename) }
      assert_contract("put", "/merchants/{id}/logo", expect)
    end

    # On the entry the tests use, the way bank sync puts it there.
    def create_provider_merchant
      ProviderMerchant.create!(name: "SHOP 123", source: "enable_banking").tap { |merchant| @entry.transaction.update!(merchant:) }
    end

    def categorize_everything
      @admin.family.transactions.update_all(category_id: categories(:food_and_drink).id)
    end

    def api_attach(entry, *filenames, expect: 200)
      files = filenames.map { |filename| fixture_file_upload(filename) }
      post "/api/v1/transactions/#{entry.id}/attachments", params: { attachments: files }
      assert_contract("post", "/transactions/{id}/attachments", expect)
    end

    # Money moved from checking to savings.
    def create_sides
      [
        create_transaction(account: accounts(:depository), name: "To savings", amount: 250),
        create_transaction(account: accounts(:savings), name: "From checking", amount: -250)
      ]
    end

    def create_pending_and_booked
      pending = create_transaction(account: accounts(:depository), name: "PENDING CAFE", amount: 30)
      pending.transaction.update!(extra: { "enable_banking" => { "pending" => true } })
      [ pending, create_transaction(account: accounts(:depository), name: "Cafe", amount: 30) ]
    end

    def suggest_duplicate(pending, booked)
      match = { "entry_id" => booked.id, "reason" => "fuzzy_amount_match", "posted_amount" => booked.amount.to_s }
      pending.transaction.update!(extra: pending.transaction.reload.extra.merge("potential_posted_match" => match))
    end

    def share(account, permission)
      AccountShare.find_or_initialize_by(account: account, user: users(:family_member)).update!(permission: permission)
    end

    def api_transfer(verb, entry, expect: 200, **body)
      api_request(verb, "/transactions/{id}/transfer", entry.id, expect, body)
    end

    def api_transfer_candidates(entry)
      api_request(:get, "/transactions/{id}/transfer_candidates", entry.id, 200, {})
    end

    def api_duplicate_candidates(entry)
      api_request(:get, "/transactions/{id}/duplicate_candidates", entry.id, 200, {})["transactions"]
    end

    def api_duplicate(action, entry, expect: 200, **body)
      api_request(:post, "/transactions/{id}/#{action}", entry.id, expect, body)
    end

    def create_loan_payment
      outflow = create_transaction(account: accounts(:depository), amount: 500, kind: "loan_payment", category: categories(:income))
      inflow = create_transaction(account: accounts(:loan), amount: -500, kind: "funds_movement")
      Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction, status: "confirmed")
      [ outflow, inflow ]
    end

    # Each part is [ name, amount, category, id ].
    def api_split(entry, *parts, expect: 200)
      body = parts.map { |name, amount, category, id| { id: id, name: name, amount: amount, category_id: category&.id }.reject { |key, value| key == :id && value.nil? } }
      put "/api/v1/transactions/#{entry.id}/split", params: { parts: body }, as: :json
      assert_contract("put", "/transactions/{id}/split", expect)
    end

    def api_unsplit(entry, expect: 200)
      delete "/api/v1/transactions/#{entry.id}/split"
      assert_contract("delete", "/transactions/{id}/split", expect)
    end

    def link(account)
      item = @admin.family.enable_banking_items.create!(name: "Bank", country_code: "SE", application_id: "app", client_certificate: "cert")
      provider = item.enable_banking_accounts.create!(name: "Bank account", uid: SecureRandom.uuid, currency: "USD")
      AccountProvider.create!(account: account, provider: provider)
    end

    def api_account(verb, account, expect: 200, **body)
      api_request(verb, "/accounts/{id}", account.id, expect, body)
    end

    def api_sharing(verb, account, expect: 200, **body)
      api_request(verb, "/accounts/{account_id}/sharing", account.id, expect, body)
    end

    def api_balance_updates(verb, account, expect: 200, **body)
      api_request(verb, "/accounts/{account_id}/balance_updates", account.id, expect, body)
    end

    def api_balance_update(verb, id, expect: 200, **body)
      api_request(verb, "/balance_updates/{id}", id, expect, body)
    end

    def api_request(verb, path, id, expect, body)
      options = verb == :get ? {} : { params: body, as: :json }
      public_send(verb, "/api/v1#{path.sub(/\{\w+\}/, id.to_s)}", **options)
      expect == 204 ? assert_response(204) : assert_contract(verb.to_s, path, expect)
    end

    def api_details(entry, expect: 200)
      get "/api/v1/transactions/#{entry.id}"
      assert_contract("get", "/transactions/{id}", expect)
    end

    def api_bulk(action, entries, expect: 200, **changes)
      post "/api/v1/transactions/#{action}", params: { transaction_ids: entries.map(&:id), **changes }, as: :json
      assert_contract("post", "/transactions/#{action}", expect)
    end

    def api_get(path, expect: 200, **params)
      get "/api/v1#{path}", params: params
      assert_contract("get", path, expect)
    end

    def api_patch(entry, body, expect: 200, headers: {})
      patch "/api/v1/transactions/#{entry.id}", params: body, headers: headers, as: :json
      assert_contract("patch", "/transactions/{id}", expect)
    end

    def api_delete(entry, expect: 204)
      delete "/api/v1/transactions/#{entry.id}"
      expect == 204 ? assert_response(204) : assert_contract("delete", "/transactions/{id}", expect)
    end

    def assert_contract(verb, path, status)
      assert_response status
      response_spec = SPEC.dig("paths", path, verb, "responses", status.to_s)
      assert response_spec, "#{verb} #{path} doesn't document #{status}"

      pointer = response_spec["$ref"] || "#/paths/#{path.gsub("/", "~1").gsub("{", "%7B").gsub("}", "%7D")}/#{verb}/responses/#{status}"
      body = JSON.parse(response.body)
      errors = CONTRACT.ref("#{pointer}/content/application~1json/schema").validate(body).map { |error| error["error"] }
      assert_empty errors, "#{verb} #{path} #{status} breaks the contract"
      body
    end

    def transaction_ids(**filters)
      api_get("/transactions", **filters)["transactions"].pluck("id")
    end

    def with_forgery_protection
      ActionController::Base.allow_forgery_protection = true
      yield
    ensure
      ActionController::Base.allow_forgery_protection = false
    end
end
