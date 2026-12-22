require "test_helper"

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

    documented = SPEC["paths"].flat_map { |path, operations| operations.keys.map { |verb| [ verb.upcase, path ] } }
    routed = Rails.application.routes.routes.filter_map do |route|
      path = route.path.spec.to_s.delete_suffix("(.:format)")
      [ route.verb, path.delete_prefix("/api/v1").gsub(/:(\w+)/, '{\1}') ] if path.start_with?("/api/v1/") && route.verb != "PUT"
    end

    assert_equal documented.sort, routed.sort
  end

  test "every endpoint refuses a request without a session" do
    delete session_url(Current.session)
    cookies.delete("session_token")

    %w[/me /accounts /categories /dashboard /transactions].each { |path| api_get path, expect: 401 }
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

  test "a write needs the token from me" do
    with_forgery_protection do
      api_patch @entry, { category_id: nil }, expect: 403

      token = api_get("/me")["csrf_token"]
      api_patch @entry, { category_id: nil }, headers: { "X-CSRF-Token" => token }
    end
  end

  private
    def create_loan_payment
      outflow = create_transaction(account: accounts(:depository), amount: 500, kind: "loan_payment", category: categories(:income))
      inflow = create_transaction(account: accounts(:loan), amount: -500, kind: "funds_movement")
      Transfer.create!(outflow_transaction: outflow.transaction, inflow_transaction: inflow.transaction, status: "confirmed")
      [ outflow, inflow ]
    end

    def api_get(path, expect: 200, **params)
      get "/api/v1#{path}", params: params
      assert_contract("get", path, expect)
    end

    def api_patch(entry, body, expect: 200, headers: {})
      patch "/api/v1/transactions/#{entry.id}", params: body, headers: headers, as: :json
      assert_contract("patch", "/transactions/{id}", expect)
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
