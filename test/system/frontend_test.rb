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
    totals = @user.family.income_statement.net_category_totals(period: Period.for_family(@user.default_period, @user.family))
    { "Earned" => totals.total_net_income, "Spent" => totals.total_net_expense, "Left over" => totals.total_net_income - totals.total_net_expense }.each do |label, amount|
      assert_selector "section", text: /\A(#{label}\s+)?#{Regexp.escape(Money.new(amount, "USD").format)}(\s+#{label})?\z/
    end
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

  test "a transaction can be split, changed and put back together" do
    sign_in @user
    visit "/next/transactions"
    click_button "Rent"

    within("dialog") do
      click_button "Split into parts"
      find("input[aria-label='Name of part 1']").set("Flat")
      find("input[aria-label='Amount of part 1']").set("250.5")
      assert_button "Save split", disabled: true
      find("input[aria-label='Name of part 2']").set("Parking")
      find("select[aria-label='Category of part 2']").select(@food.name)
      click_button "Adjust the last part"
      assert_text "Adds up"
      click_button "Save split"
      assert_text "Split into"

      click_button "Parking"
      assert_text "Part of Rent"
      click_button "Change split"
      find("input[aria-label='Amount of part 1']").set("200")
      find("input[aria-label='Amount of part 2']").set("60")
      click_button "Add part"
      find("input[aria-label='Name of part 3']").set("Water")
      click_button "Save split"
      assert_text "Water"
    end
    assert_equal [ [ "Flat", 200 ], [ "Parking", 60 ], [ "Water", 40 ] ], Transaction::Split.new(@rent).parts.pluck(:name, :amount)
    find("dialog").send_keys(:escape)
    assert_text "Parking"
    assert_no_button "Rent"

    click_button "Water"
    accept_confirm { within("dialog") { click_button "Remove split" } }
    within("dialog") { assert_button "Split into parts" }
    find("dialog").send_keys(:escape)
    assert_button "Rent"
    assert_no_text "Parking"
  end

  test "an edited bank transaction is handed back to bank sync" do
    @rent.update!(external_id: "bank-1", source: "enable_banking", user_modified: true)
    sign_in @user
    visit "/next/transactions"
    click_button "Rent", exact: true

    accept_confirm { within("dialog") { click_button "Let bank sync update it" } }
    within("dialog") { assert_no_text "Your changes are kept" }
    assert_not @rent.reload.protected_from_sync?
  end

  test "a likely transfer is linked and unlinked" do
    received = create_transaction(account: accounts(:depository), name: "Rent received", amount: -300)
    sign_in @user
    visit "/next/transactions"
    # Two are the fixtures' own suggested match.
    assert_text "Transfer?", count: 4
    click_button "Rent", exact: true

    within("dialog") do
      click_button "Show matches"
      click_button "Rent received"
      assert_button "Unlink"
      assert_text accounts(:depository).name
    end
    assert_equal received.transaction, @rent.transaction.reload.transfer.inflow_transaction

    accept_confirm { within("dialog") { click_button "Unlink" } }
    within("dialog") { assert_button "Link as a transfer" }
    find("dialog").send_keys(:escape)
    assert_text "Transfer?", count: 2
  end

  test "the missing side of a transfer is added" do
    sign_in @user
    visit "/next/transactions"
    click_button "Rent", exact: true

    within("dialog") do
      click_button "Link as a transfer"
      assert_text "No transaction of the opposite amount"
      select accounts(:depository).name, from: "To account"
      click_button "Add the other side"
      assert_button "Unlink"
      assert_text "Transfer to #{accounts(:depository).name}"
    end
    assert @rent.transaction.reload.transfer.confirmed?
  end

  test "a pending transaction is merged into the booked one" do
    pending = create_transaction(account: accounts(:depository), name: "PENDING SHOP", amount: 100)
    pending.transaction.update!(extra: { "enable_banking" => { "pending" => true } })
    sign_in @user
    visit "/next/transactions"
    click_button "PENDING SHOP"

    within("dialog") { click_button "Merge with the booked copy" }
    accept_confirm { within("dialog") { click_button "Groceries" } }
    within("dialog") do
      assert_no_button "Merge with the booked copy"
      assert_field "Name", with: "Groceries"
    end
    find("dialog").send_keys(:escape)
    assert_no_text "PENDING SHOP"
    assert_not Entry.exists?(pending.id)
  end

  test "a receipt is attached and deleted" do
    sign_in @user
    visit "/next/transactions"
    click_button "Rent", exact: true

    within("dialog") do
      attach_file "Add images or PDFs", file_fixture("profile_image.png"), make_visible: true
      assert_link "profile_image.png"
    end
    assert_equal [ "profile_image.png" ], @rent.transaction.reload.attachments.map { |file| file.filename.to_s }

    accept_confirm { within("dialog") { find("button[aria-label='Delete profile_image.png']").click } }
    within("dialog") { assert_no_link "profile_image.png" }
    assert_empty @rent.transaction.reload.attachments
  end

  test "transactions are categorized a group at a time" do
    @user.family.transactions.where(category_id: nil).update_all(category_id: @food.id)
    cafes = [ 3, 4, 5 ].map { |amount| create_transaction(account: accounts(:depository), name: "Cafe", amount: amount) }
    bus = create_transaction(account: accounts(:depository), name: "Bus", amount: 2)
    sign_in @user
    visit "/next/transactions"
    click_link "Categorize"

    assert_text "4 left"
    assert_selector "h2", text: "Cafe"
    first("input[type=checkbox]").uncheck
    click_button @food.name, exact: true
    assert_text "2 transactions set to #{@food.name}."
    assert_text "2 left"

    click_button "Skip"
    click_button "Skip"
    assert_text "That was the last group"
    click_button "Start over"
    2.times do |index|
      assert_text "#{2 - index} left"
      find("input[type=checkbox]").check
      click_button @food.name, exact: true
    end
    assert_text "Everything has a category."
    assert_equal [ @food.id ], [ *cafes, bus ].map { |entry| entry.transaction.reload.category_id }.uniq
  end

  test "an account's page shows its own transactions, and edits are saved" do
    account = accounts(:savings)
    sign_in @user
    visit "/next/accounts"
    click_link account.name

    assert_text "Rent"
    assert_no_text "Salary"

    click_button "Edit", exact: true
    within("dialog") do
      fill_in "Name", with: "Buffer\n"
      select "Money Market", from: "Type"
      find("textarea").click.send_keys("For a new roof", :escape)
    end

    assert_no_selector "dialog"
    assert_selector "h1", text: "Buffer"
    wait_until { account.reload.notes == "For a new roof" }
    assert_equal [ "Buffer", "money_market", "For a new roof" ], [ account.name, account.subtype, account.notes ]
  end

  test "a balance can be set, corrected and deleted" do
    account = accounts(:savings)
    sign_in @user
    visit "/next/accounts/#{account.id}"
    find("summary", text: "Balance updates").click

    click_button "Set balance"
    within("dialog") do
      fill_in "Balance (USD)", with: "1234.5"
      click_button "Save"
    end
    assert_no_selector "dialog"
    assert_text "$1,234.50"

    find("button[aria-label^='Edit balance on']").click
    within("dialog") do
      fill_in "Balance (USD)", with: "2000"
      click_button "Save"
    end
    assert_no_selector "dialog"
    assert_text "$2,000.00"

    find("button[aria-label^='Edit balance on']").click
    accept_confirm { within("dialog") { click_button "Delete" } }
    assert_no_selector "button[aria-label^='Edit balance on']"
    assert_empty account.entries.valuations
  end

  test "an account can be shared with a member" do
    account = accounts(:savings)
    member = users(:family_member)
    sign_in @user
    visit "/next/accounts/#{account.id}"

    click_button "Sharing"
    select "Can view", from: member.display_name

    wait_until { account.account_shares.exists?(user: member, permission: "read_only") }
    assert account.shared_with?(member)
  end

  test "a member who may only view an account can't edit it" do
    sign_in users(:family_member)
    visit "/next/accounts/#{accounts(:credit_card).id}"

    assert_selector "h1", text: accounts(:credit_card).name
    assert_no_button "Sharing"
    assert_no_button "Set balance"
    click_button "Edit", exact: true
    within("dialog") do
      assert_text "Count in my totals"
      assert_no_field "Name"
    end
  end

  test "a category change is saved" do
    sign_in @user
    visit "/next/transactions"

    find("select[aria-label='Category for Rent']", visible: :all).select(@food.name)

    within("li", text: "Rent") { assert_selector "span", text: @food.name }
    wait_until { @rent.transaction.reload.category == @food }
    assert_equal @food, @rent.transaction.category
  end

  test "details are saved field by field, and closing saves the last one" do
    sign_in @user
    visit "/next/transactions"
    click_button "Rent"

    within("dialog") do
      fill_in "Name", with: "Rent for May\n"
      select merchants(:amazon).name, from: "Merchant"
      find("summary", text: "Tags").click
      check tags(:one).name
      assert_selector "li", text: tags(:one).name
      find("textarea").click.send_keys("Paid late", :escape)
    end

    assert_no_selector "dialog"
    assert_button "Rent for May"
    wait_until { @rent.reload.notes == "Paid late" }
    assert_equal [ "Rent for May", "Paid late" ], [ @rent.name, @rent.notes ]
    assert_equal [ merchants(:amazon), [ tags(:one) ] ], [ @rent.transaction.merchant, @rent.transaction.tags.to_a ]
  end

  test "a refused change shows why" do
    sign_in @user
    visit "/next/transactions?transaction=#{@rent.id}"

    within("dialog") do
      page.execute_script("arguments[0].value = '1900-01-01'", find("input[type=date]"))
      find("input[type=date]").send_keys(:enter)
      assert_selector "[role=alert]"
    end
    assert_not_equal Date.new(1900, 1, 1), @rent.reload.date
  end

  test "a transaction can be deleted" do
    sign_in @user
    visit "/next/transactions?transaction=#{@rent.id}"

    accept_confirm { within("dialog") { click_button "Delete" } }

    assert_no_selector "dialog"
    assert_no_button "Rent"
    assert_not Entry.exists?(@rent.id)
  end

  test "selected transactions are changed together" do
    sign_in @user
    visit "/next/transactions"
    [ "Rent", "Groceries" ].each { |name| find("input[aria-label='Select #{name}']").click }
    within("[role=toolbar]") { click_button "Edit" }

    within("dialog") do
      select categories(:income).name, from: "Category"
      click_button "Save"
    end

    assert_text "Updated 2 transactions."
    assert_no_selector "[role=toolbar]"
    assert_equal [ categories(:income) ] * 2, [ @rent, @groceries ].map { |entry| entry.reload.transaction.category }
  end

  test "a category is added, changed and deleted" do
    sign_in @user
    visit "/next/transactions"
    click_link "Edit categories"
    click_button "New category"
    within("dialog") do
      fill_in "Name", with: "Coffee"
      select @food.name, from: "Part of"
      click_button "Save"
    end
    assert_no_selector "dialog"
    category = @user.family.categories.find_by!(name: "Coffee")
    assert_equal [ @food, "coffee" ], [ category.parent, category.lucide_icon ]

    click_button @food.name
    within("dialog") do
      assert_no_field "Part of"
      fill_in "Name", with: "Eating"
      find("input[aria-label='#7fcb7f']").click
      find("input[aria-label='pizza']", visible: :all).find(:xpath, "..").click
      click_button "Save"
    end
    assert_button "Eating"
    assert_equal [ "Eating", "#7fcb7f", "pizza" ], [ @food.reload.name, @food.color, @food.lucide_icon ]

    click_button "Eating"
    accept_confirm do
      within("dialog") do
        select categories(:income).name, from: "When deleting, give its transactions"
        click_button "Delete category"
      end
    end
    assert_no_button "Eating"
    assert_equal categories(:income), @groceries.transaction.reload.category
  end

  test "tags are added and a refused one says why" do
    sign_in @user
    visit "/next/tags"
    click_button "New tag"
    within("dialog") do
      fill_in "Name", with: tags(:one).name
      click_button "Save"
      assert_selector "[role=alert]", text: "taken"
      fill_in "Name", with: "Holiday"
      click_button "Save"
    end
    assert_button "Holiday"
  end

  test "merchants get a logo and are merged" do
    shop = ProviderMerchant.create!(name: "SHOP 123", source: "enable_banking")
    @groceries.transaction.update!(merchant: shop)
    sign_in @user
    visit "/next/settings"
    click_link "Merchants"
    click_button merchants(:amazon).name
    within("dialog") do
      attach_file "Logo", file_fixture("profile_image.png")
      click_button "Save"
    end
    assert_selector "button img"
    assert merchants(:amazon).reload.logo.attached?

    click_button "Merge"
    within("dialog") do
      select merchants(:amazon).name, from: "Keep"
      check shop.name
    end
    accept_confirm { within("dialog") { find("button[type=submit]").click } }
    assert_no_text shop.name
    assert_equal merchants(:amazon), @groceries.transaction.reload.merchant
  end

  test "the profile, theme and password are changed" do
    sign_in @user
    visit "/next"
    click_link "Settings"

    fill_in "First name", with: "Robert\n"
    wait_until { @user.reload.first_name == "Robert" }
    select "Dark", from: "Theme"
    assert_selector "html[data-theme=dark]"
    assert_equal "dark", evaluate_script("localStorage.theme")

    fill_in "Current password", with: user_password_test
    fill_in "New password, at least", with: "Another1password!"
    fill_in "New password again", with: "Another1password?"
    click_button "Change password"
    assert_selector "[role=alert]", text: "aren't the same"
    fill_in "New password again", with: "Another1password!"
    click_button "Change password"
    assert_text "Password changed."
    assert @user.reload.authenticate("Another1password!")

    click_button "Sign out"
    assert_current_path new_session_path
  end

  test "someone is invited and a member is removed" do
    member = users(:family_member)
    sign_in @user
    visit "/next/settings/household"

    fill_in "Email of the one to invite", with: "wife@example.com"
    select "Admin", from: "Role", match: :first
    click_button "Invite"
    assert_text "Invited as admin"
    assert_equal "admin", @user.family.invitations.find_by!(email: "wife@example.com").role

    accept_confirm { find("button[aria-label='Remove #{member.display_name}']").click }
    assert_no_text member.email
    assert_not User.exists?(member.id)
  end

  test "server settings are only offered to the server's admin" do
    sign_in @user
    visit "/next/settings/server"
    assert_current_path "/next/settings"
    assert_no_link "Server"

    @user.update!(role: :super_admin)
    with_self_hosting do
      visit "/next/settings/server"
      fill_in "Model, required for another provider", with: "local"
      within("section", text: "Model, required") { click_button "Save" }
      assert_text "Saved."
      assert_equal "local", Setting.openai_model
      select "Nobody", from: "Who can make a new user"
      wait_until { Setting.onboarding_state == "closed" }
    end
  end

  test "a bank is connected and its accounts are set up" do
    EnableBankingItem.destroy_all
    provider = mock
    provider.stubs(:get_aspsps).returns(aspsps: [ { name: "Nordea" }, { name: "Swedbank" } ])
    # The bank's page sends the user straight back.
    provider.define_singleton_method(:start_authorization) do |redirect_url:, state:, **|
      { url: "#{redirect_url}?code=x&state=#{state}", authorization_id: "auth" }
    end
    provider.stubs(:create_session).returns(session_id: "session", access: { valid_until: 90.days.from_now.iso8601 }, accounts: [
      { uid: SecureRandom.uuid, identification_hash: "a", name: "Salary", currency: "USD", cash_account_type: "CACC" },
      { uid: SecureRandom.uuid, identification_hash: "b", name: "Shared", currency: "USD", cash_account_type: "CACC" },
      { uid: SecureRandom.uuid, identification_hash: "c", name: "Old one", currency: "USD", cash_account_type: "SVGS" }
    ])
    Provider::EnableBanking.stubs(:new).returns(provider)
    Api::V1::BankConnectionsController.any_instance.stubs(:trusted_provider_url?).returns(true)
    manual = @user.family.accounts.create!(name: "By hand", balance: 10, currency: "USD", accountable: Depository.new, owner: @user)

    sign_in @user
    visit "/next/settings"
    click_link "Banks"
    select "Sweden (SE)", from: "Country"
    fill_in "Application id", with: "my-application"
    fill_in "Private key", with: OpenSSL::PKey::RSA.new(2048).to_pem
    click_button "Save"

    click_button "Choose a bank"
    fill_in "Search", with: "nord"
    assert_no_button "Swedbank"
    click_button "Nordea"

    # Reading the page while the browser leaves it fails, so the address comes first.
    assert_current_path "/next/settings/banks?result=connected"
    assert_text "Connected. Choose below"
    item = @user.family.enable_banking_items.sole
    select "By hand (USD)", from: "Shared · USD"
    select "Leave it out", from: "Old one · USD"
    click_button "Save and sync"

    assert_text "Left out (1)"
    assert_link "By hand"
    click_link "Salary"
    assert_selector "h1", text: "Salary"
    linked = item.enable_banking_accounts.index_by(&:name)
    assert_equal [ manual, true, "checking" ], [ linked["Shared"].account, linked["Old one"].ignored?, linked["Salary"].account.subtype ]

    visit "/next/accounts/#{manual.id}"
    click_button "Edit"
    accept_confirm { click_button "Unlink from bank" }
    assert_button "Delete"
    assert_not manual.reload.linked?
  end

  test "a bank that needs a new sign-in says so, and a sync can be stopped" do
    item = enable_banking_items(:one)
    sign_in @user
    visit "/next/settings/banks"
    click_button "Sync now"
    click_button "Stop syncing"
    assert_button "Sync now"

    item.update!(session_expires_at: 1.day.ago)
    item.syncs.create!(status: :failed, error: "Session has ended")
    visit "/next/settings/banks?result=denied"
    assert_selector "[role=alert]", text: "cancelled or refused"
    assert_text "Access has ended"
    assert_text "Session has ended"
    assert_button "Sign in to the bank"
    assert_no_button "Sync now"

    accept_confirm { click_button "Remove" }
    assert_text "Connect your banks"
  end

  test "everything is synced from the accounts page" do
    sign_in @user
    visit "/next/accounts"
    click_button "Sync"
    click_button "Stop"
    assert_button "Sync"
    assert @user.family.syncs.ordered.first.cancel_requested_at
  end

  test "a visitor without a session is sent to sign in" do
    visit "/next/transactions"

    assert_current_path new_session_path
  end
end
