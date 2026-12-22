require "test_helper"

class FamilyTest < ActiveSupport::TestCase
  include SyncableInterfaceTest
  include SqlQueryCapture

  def setup
    @syncable = families(:dylan_family)
  end

  test "local_date is the date in the family's zone" do
    family = families(:dylan_family)
    evening_utc = Time.utc(2026, 1, 15, 19, 0, 0)

    family.update!(timezone: "Australia/Sydney")
    assert_equal Date.new(2026, 1, 16), family.local_date(evening_utc)

    family.update!(timezone: "America/New_York")
    assert_equal Date.new(2026, 1, 15), family.local_date(Time.utc(2026, 1, 16, 3, 0, 0))
  end

  test "local_date falls back to the app's zone for a blank or unknown zone" do
    family = families(:dylan_family)
    evening_utc = Time.utc(2026, 1, 15, 19, 0, 0)

    family.update_column(:timezone, nil)
    assert_equal evening_utc.in_time_zone(Time.zone).to_date, family.local_date(evening_utc)

    family.update_column(:timezone, "Mars/Olympus_Mons")
    assert_equal evening_utc.in_time_zone(Time.zone).to_date, family.local_date(evening_utc)
  end

  test "moniker helpers return expected singular and plural labels" do
    family = families(:dylan_family)

    family.update!(moniker: "Family")
    assert_equal "Family", family.moniker_label
    assert_equal "Families", family.moniker_label_plural

    family.update!(moniker: "Group")
    assert_equal "Group", family.moniker_label
    assert_equal "Groups", family.moniker_label_plural
  end

  test "tags_version changes when tags are added, removed, merged or deleted" do
    family = families(:dylan_family)
    tag = family.tags.create!(name: "Version tag")
    other = family.tags.create!(name: "Other version tag")
    transaction = family.transactions.first

    assert_tags_version_changes(family) { transaction.toggle_tag!(tag) }
    assert_tags_version_changes(family) { transaction.toggle_tag!(tag) }
    assert_tags_version_changes(family) { transaction.toggle_tag!(other) }
    assert_tags_version_changes(family) { other.replace_and_destroy!(tag) }
    assert_tags_version_changes(family) { tag.destroy! }
  end

  test "entries_cache_version changes when an older entry is destroyed" do
    family = families(:dylan_family)
    newer_entry = entries(:transaction)
    older_entry = Entry.create!(
      account: accounts(:depository),
      entryable: Transaction.create!(category: categories(:food_and_drink)),
      date: Date.current,
      name: "Older duplicate",
      amount: 42,
      currency: "USD",
      created_at: 2.days.ago,
      updated_at: 2.days.ago
    )

    newer_entry.update!(updated_at: 1.day.ago)

    before_destroy = family.reload.entries_cache_version
    older_entry.destroy!

    assert_not_equal before_destroy, family.reload.entries_cache_version
  end

  test "build_cache_key changes when family currency changes" do
    family = families(:empty)
    before = family.build_cache_key("test_key")
    family.update!(currency: "EUR")
    after = family.reload.build_cache_key("test_key")

    assert_not_equal before, after
  end

  test "build_cache_key changes through the account deletion lifecycle and does not revert" do
    family = families(:dylan_family)
    newer_account = accounts(:credit_card)
    older_account = accounts(:depository)

    newer_account.touch
    k0 = family.build_cache_key("test_key")

    older_account.mark_for_deletion!
    k1 = family.reload.build_cache_key("test_key")

    older_account.destroy!
    k2 = family.reload.build_cache_key("test_key")

    assert_not_equal k0, k1
    assert_not_equal k1, k2
    # Regression assertion for #4200: ensure key does not revert to pre-deletion state (k0)
    assert_not_equal k0, k2
  end

  test "build_cache_key remains unchanged when nothing relevant has changed" do
    family = families(:dylan_family)
    key1 = family.build_cache_key("test_key", invalidate_on_data_updates: true)
    key2 = family.reload.build_cache_key("test_key", invalidate_on_data_updates: true)

    assert_equal key1, key2
  end

  test "accounts_status_version fetches count and max updated_at in a single query" do
    family = families(:dylan_family)
    queries = capture_sql_queries do
      family.accounts_status_version
    end

    account_queries = queries.grep(/FROM "accounts"/i)
    assert_equal 1, account_queries.size, "accounts_status_version should execute only one query"
  end

  test "default currency comes from country ISO data" do
    assert_equal "CAD", Family.default_currency_for_country("CA")
    assert_equal "EUR", Family.default_currency_for_country("DE")
    assert_equal "BRL", Family.default_currency_for_country("BR")
    assert_equal "USD", Family.default_currency_for_country("unknown")
  end

  test "available_merchants includes family merchants without transactions" do
    family = families(:dylan_family)

    new_merchant = family.merchants.create!(name: "New Test Merchant")

    assert_includes family.available_merchants, new_merchant
  end

  test "known_merchant_names includes assigned and family-owned merchant names, deduplicates matching names, and excludes recently-unlinked merchants" do
    family = families(:dylan_family)

    provider_merchant = ProviderMerchant.create!(name: "Known Provider Merchant", source: "enable_banking")
    transactions(:one).update!(merchant: provider_merchant)

    # Same name as the assigned provider merchant, but a distinct record -- proves
    # the result is deduplicated by name value, not just by record identity.
    family.merchants.create!(name: "Known Provider Merchant")

    unassigned_family_merchant = family.merchants.create!(name: "Unassigned Family Merchant")

    # Assign then unlink a merchant -- available_merchants deliberately keeps
    # recently-unlinked merchants around (so the UI can offer a quick undo);
    # known_merchant_names must NOT, since it's used to auto-match/auto-assign new
    # transactions and re-surfacing a deliberately-removed association would undo
    # the user's action silently.
    unlinked_merchant = ProviderMerchant.create!(name: "Recently Unlinked Merchant", source: "enable_banking")
    transactions(:one).update!(merchant: unlinked_merchant)
    unlinked_merchant.unlink_from_family(family)
    transactions(:one).update!(merchant: provider_merchant)

    names = family.known_merchant_names

    assert_equal 1, names.count("Known Provider Merchant")
    assert_includes names, unassigned_family_merchant.name
    assert_not_includes names, "Recently Unlinked Merchant"
    assert_includes family.available_merchants.map(&:name), "Recently Unlinked Merchant"
  end

  test "enabled currencies always include the base currency" do
    family = families(:dylan_family)
    family.update!(currency: "SGD", enabled_currencies: [ "USD" ])

    family.update!(enabled_currencies: [ "USD" ])

    assert_equal [ "SGD", "USD" ], family.reload.enabled_currency_codes
  end

  test "currency is saved as its ISO code" do
    family = families(:dylan_family)
    family.update!(currency: "eur")

    assert_equal "EUR", family.reload.currency
  end

  test "an existing lowercase currency is saved as its ISO code" do
    family = families(:dylan_family)
    family.update_column(:currency, "eur")

    family.update!(name: "Renamed family")

    assert_equal "EUR", family.reload.currency
  end

  test "rejects a blank or unknown currency" do
    family = families(:dylan_family)

    [ "", nil, "XYZ" ].each do |value|
      assert_not family.update(currency: value)
      assert family.errors.of_kind?(:currency, :invalid)
    end
    assert_equal "USD", family.reload.currency
  end

  test "an existing unknown currency does not block unrelated updates" do
    family = families(:dylan_family)
    family.update_column(:currency, "XYZ")

    assert family.update(name: "Renamed family")
  end

  test "empty enabled currencies keeps all currencies available" do
    family = families(:dylan_family)
    family.update!(enabled_currencies: [])

    assert_nil family.reload.enabled_currencies
    assert_equal Money::Currency.as_options.map(&:iso_code), family.reload.enabled_currency_codes
  end

  test "enabled currencies are normalized and deduplicated" do
    family = families(:dylan_family)
    family.update!(currency: "SGD", enabled_currencies: [ "USD", "usd", "SGD" ])

    assert_equal [ "SGD", "USD" ], family.reload.enabled_currencies
    assert_equal [ "SGD", "USD" ], family.reload.enabled_currency_codes
  end

  test "all selected currencies collapse to default behavior" do
    family = families(:dylan_family)
    family.update!(enabled_currencies: Money::Currency.as_options.map(&:iso_code))

    assert_nil family.reload.enabled_currencies
    assert_equal Money::Currency.as_options.map(&:iso_code), family.reload.enabled_currency_codes
  end

  # auto_share_existing_accounts_with -----------------------------------------

  test "auto_share_existing_accounts_with shares existing family accounts read_write when sharing is default" do
    family = families(:dylan_family)
    family.update!(default_account_sharing: "shared")
    newcomer = users(:empty)
    newcomer.update_columns(family_id: family.id, role: "member")

    expected_ids = family.accounts.where.not(owner_id: newcomer.id).pluck(:id).sort
    assert expected_ids.any?, "fixture family must have shareable accounts"

    family.auto_share_existing_accounts_with(newcomer)

    shares = AccountShare.where(user: newcomer)
    assert_equal expected_ids, shares.pluck(:account_id).sort
    assert shares.all?(&:read_write?), "shares must grant read_write"
    assert shares.all?(&:include_in_finances?), "shares must be included in finances"
  end

  test "auto_share_existing_accounts_with shares existing family accounts read_only for guests" do
    family = families(:dylan_family)
    family.update!(default_account_sharing: "shared")
    newcomer = users(:empty)
    newcomer.update_columns(family_id: family.id, role: "guest")

    expected_ids = family.accounts.where.not(owner_id: newcomer.id).pluck(:id).sort
    assert expected_ids.any?, "fixture family must have shareable accounts"

    family.auto_share_existing_accounts_with(newcomer)

    shares = AccountShare.where(user: newcomer)
    assert_equal expected_ids, shares.pluck(:account_id).sort
    assert shares.all?(&:read_only?), "guest shares must grant read_only"
    assert shares.all?(&:include_in_finances?), "shares must be included in finances"
  end

  test "auto_share_existing_accounts_with is a no-op when family sharing is private" do
    family = families(:dylan_family)
    family.update!(default_account_sharing: "private")
    newcomer = users(:empty)
    newcomer.update_columns(family_id: family.id, role: "member")

    assert_no_difference "AccountShare.count" do
      family.auto_share_existing_accounts_with(newcomer)
    end
  end

  test "auto_share_existing_accounts_with does not share with a user outside the family" do
    family = families(:dylan_family)
    family.update!(default_account_sharing: "shared")
    outsider = users(:empty)
    outsider.update_columns(family_id: families(:empty).id, role: "member")

    assert_no_difference "AccountShare.count" do
      family.auto_share_existing_accounts_with(outsider)
    end
  end

  test "auto_share_existing_accounts_with never shares a user's own account and is idempotent" do
    family = families(:dylan_family)
    family.update!(default_account_sharing: "shared")
    newcomer = users(:empty)
    newcomer.update_columns(family_id: family.id, role: "member")
    owned = family.accounts.first
    owned.update!(owner: newcomer)

    family.auto_share_existing_accounts_with(newcomer)
    count_after_first = AccountShare.where(user: newcomer).count

    assert_not AccountShare.exists?(user: newcomer, account: owned),
      "must not share a user's own account with themselves"

    family.auto_share_existing_accounts_with(newcomer) # re-run

    assert_equal count_after_first, AccountShare.where(user: newcomer).count,
      "re-running must not create duplicate shares"
  end

  test "rejects a timezone ActiveSupport::TimeZone doesn't recognize" do
    family = families(:dylan_family)
    family.timezone = "Invalid/Timezone"

    assert_not family.valid?
    assert_includes family.errors[:timezone], "is invalid"
  end

  test "accepts a timezone identifier, the form the settings dropdown actually submits" do
    family = families(:dylan_family)
    # LanguagesHelper#timezone_options submits tz.tzinfo.identifier (e.g.
    # "America/New_York"), not tz.name (e.g. "Eastern Time (US & Canada)") --
    # these differ for every zone Rails ships, so this is the case that
    # actually matters, not just the display name.
    family.timezone = "America/New_York"

    assert family.valid?
  end

  test "allows a blank timezone" do
    family = families(:dylan_family)
    family.timezone = nil

    assert family.valid?
  end

  test "stores an empty timezone from the settings form as nil" do
    family = families(:dylan_family)
    family.update!(timezone: "")

    assert_nil family.reload.timezone
  end

  test "stores a Rails zone name as its IANA identifier" do
    family = families(:dylan_family)
    family.update!(timezone: " Pacific Time (US & Canada) ")

    assert_equal "America/Los_Angeles", family.reload.timezone
  end

  test "does not re-validate an existing invalid timezone when saving unrelated changes" do
    family = families(:dylan_family)
    # Bypasses validations, simulating data that predates this validation --
    # e.g. the exact #390 scenario (a stale/renamed IANA zone already sitting
    # in the DB).
    family.update_column(:timezone, "Invalid/Timezone")

    family.name = "Updated name, timezone untouched"

    assert family.valid?, "an unrelated change must not be blocked by a pre-existing bad timezone"
    assert family.save
  end

  test "resolved_time_zone returns the family's zone" do
    family = families(:dylan_family)
    family.update_column(:timezone, "America/New_York")

    assert_equal "America/New_York", family.resolved_time_zone.name
  end

  test "resolved_time_zone falls back to the app default and logs once for a stale/invalid zone" do
    family = families(:dylan_family)
    family.update_column(:timezone, "Invalid/Timezone")

    original_cache = Rails.cache
    Rails.cache = ActiveSupport::Cache::MemoryStore.new

    assert_difference "DebugLogEntry.count", 1 do
      2.times { assert_equal Time.zone, family.resolved_time_zone }
    end

    entry = DebugLogEntry.order(:created_at).last
    assert_equal "warn", entry.level
    assert_includes entry.message, "Invalid/Timezone"
    assert_equal family, entry.family
  ensure
    Rails.cache = original_cache
  end

  test "resolved_time_zone falls back to the app default for a blank timezone" do
    family = families(:dylan_family)
    family.update_column(:timezone, nil)

    assert_equal Time.zone, family.resolved_time_zone
  end

  test "balance_sheet memoizes per user for the same family instance" do
    family = families(:dylan_family)
    admin = users(:family_admin)
    member = users(:family_member)

    first_call_for_admin = family.balance_sheet(user: admin)

    assert_same first_call_for_admin, family.balance_sheet(user: admin),
      "repeated calls for the same user must reuse the same BalanceSheet instance"

    refute_same first_call_for_admin, family.balance_sheet(user: member),
      "different users must not share a memoized BalanceSheet (family sharing scoping)"
  end

  # The host's AI variables, and the settings that take their defaults from them at boot, cleared
  # first, so the host's own configuration can't change the plan.
  def with_ai_env(env, &)
    Ai::LegacyEnvConfig::SETTING_FIELDS.each { Setting.stubs(_1).returns(nil) }
    with_env_overrides(AiLegacySetups::CONTROLLED.index_with { nil }.merge(env), &)
  end

  # A path RubyLLM's judge can't reach (only …/v1/systemone and …/alpha/decisions are), which
  # JEV_ENDPOINT can set without passing the settings form.
  UNSUPPORTED_JEV_ENV = {
    "JEV_API_KEY" => "test_api_key",
    "JEV_ENDPOINT" => "https://internal-gateway.example.com/v1/jev",
    "CATEGORIZATION_PROVIDER" => "jev"
  }.freeze

  # The currencies whose amounts every converted total leaves out (#3640).
  test "currencies_without_exchange_rate names used currencies with no rate on any date" do
    family = families(:empty)
    family.accounts.create!(name: "JPY", balance: 1, currency: "JPY", accountable: Depository.new)
    family.accounts.create!(name: "KRW", balance: 1, currency: "KRW", accountable: Depository.new)
    family.accounts.create!(name: "Home", balance: 1, currency: family.currency, accountable: Depository.new)
    ExchangeRate.create!(from_currency: "JPY", to_currency: family.currency, date: 400.days.ago.to_date, rate: 0.009)

    assert_equal %w[KRW], family.currencies_without_exchange_rate
  end

  test "stale_exchange_rate_dates names used currencies whose newest rate is out of date" do
    family = families(:empty)
    family.accounts.create!(name: "JPY", balance: 1, currency: "JPY", accountable: Depository.new)
    family.accounts.create!(name: "CAD", balance: 1, currency: "CAD", accountable: Depository.new)
    ExchangeRate.create!(from_currency: "JPY", to_currency: family.currency, date: 30.days.ago.to_date, rate: 0.0067)
    ExchangeRate.create!(from_currency: "CAD", to_currency: family.currency, date: Date.current, rate: 0.73)

    assert_equal({ "JPY" => 30.days.ago.to_date }, family.stale_exchange_rate_dates)
  end

  # The stale note says today's totals use the old rate, so it names only
  # currencies today's totals convert: account balances and current holdings.
  # A trip's yen spending from long ago still has an old newest rate, but
  # nothing converts it today.
  test "stale_exchange_rate_dates ignores a currency only old entries use" do
    family = families(:empty)
    home = family.accounts.create!(name: "Home", balance: 1, currency: family.currency, accountable: Depository.new)
    home.entries.create!(name: "Tokyo dinner", date: 400.days.ago.to_date, amount: 5_000, currency: "JPY",
                         entryable: Transaction.new)
    ExchangeRate.create!(from_currency: "JPY", to_currency: family.currency, date: 400.days.ago.to_date, rate: 0.0067)

    assert_empty family.stale_exchange_rate_dates
  end

  test "a disabled account's currency is not named" do
    family = families(:empty)
    family.accounts.create!(name: "Old KRW", balance: 1, currency: "KRW", accountable: Depository.new, status: "disabled")

    assert_empty family.currencies_without_exchange_rate
  end

  # The pages pass the viewer's accounts, so a member is not told about an
  # account they cannot see, and the note matches the totals they get.
  test "currencies_without_exchange_rate names only the given accounts' currencies" do
    family = families(:empty)
    home = family.accounts.create!(name: "Home", balance: 1, currency: family.currency, accountable: Depository.new)
    family.accounts.create!(name: "KRW", balance: 1, currency: "KRW", accountable: Depository.new)

    assert_equal %w[KRW], family.currencies_without_exchange_rate
    assert_empty family.currencies_without_exchange_rate(accounts: family.accounts.where(id: home.id))
  end

  # A failed sync never moves latest_sync_completed_at, so the cache keys on
  # sync activity instead.
  test "currencies_without_exchange_rate names a new currency after a failed sync" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    family = families(:empty)
    home = family.accounts.create!(name: "Home", balance: 1, currency: family.currency, accountable: Depository.new)
    assert_empty Family.find(family.id).currencies_without_exchange_rate

    home.entries.create!(name: "Toronto dinner", date: Date.current, amount: 50, currency: "CAD", entryable: Transaction.new)
    sync = home.syncs.create!
    sync.start!
    sync.fail!

    assert_equal %w[CAD], Family.find(family.id).currencies_without_exchange_rate
  end

  test "members who see different accounts get different notes from a warm cache" do
    Rails.stubs(:cache).returns(ActiveSupport::Cache::MemoryStore.new)
    family = families(:dylan_family)
    admin = users(:family_admin)
    member = users(:family_member)
    family.accounts.create!(name: "Admin KRW", owner: admin, balance: 1, currency: "KRW", accountable: Depository.new)
    family.accounts.create!(name: "Admin JPY", owner: admin, balance: 1, currency: "JPY", accountable: Depository.new)
    ExchangeRate.create!(from_currency: "JPY", to_currency: family.currency, date: 30.days.ago.to_date, rate: 0.0067)

    assert_includes Family.find(family.id).currencies_without_exchange_rate(accounts: admin.accessible_accounts), "KRW"
    assert_includes Family.find(family.id).stale_exchange_rate_dates(accounts: admin.accessible_accounts), "JPY"

    assert_not_includes Family.find(family.id).currencies_without_exchange_rate(accounts: member.accessible_accounts), "KRW"
    assert_not_includes Family.find(family.id).stale_exchange_rate_dates(accounts: member.accessible_accounts), "JPY"
  end

  private
    def assert_tags_version_changes(family)
      before = family.tags_version
      yield
      assert_not_equal before, family.reload.tags_version
    end

    def assert_holdings_version_changes(family)
      before = family.holdings_version
      yield
      assert_not_equal before, family.holdings_version
    end

    def set_preview_features(user, enabled)
      user.update!(preferences: (user.preferences || {}).merge("preview_features_enabled" => enabled))
    end
end
