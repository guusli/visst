class Family < ApplicationRecord
  include Syncable, AutoTransferMatchable, EnableBankingConnectable
  include Categorizable

  DATE_FORMATS = [
    [ "MM-DD-YYYY", "%m-%d-%Y" ],
    [ "DD.MM.YYYY", "%d.%m.%Y" ],
    [ "DD-MM-YYYY", "%d-%m-%Y" ],
    [ "YYYY-MM-DD", "%Y-%m-%d" ],
    [ "DD/MM/YYYY", "%d/%m/%Y" ],
    [ "YYYY/MM/DD", "%Y/%m/%d" ],
    [ "MM/DD/YYYY", "%m/%d/%Y" ],
    [ "D/MM/YYYY", "%e/%m/%Y" ],
    [ "YYYY.MM.DD", "%Y.%m.%d" ],
    [ "YYYYMMDD", "%Y%m%d" ],
    [ "DD MMM YYYY", "%d %b %Y" ]
  ].freeze

  MONIKERS = [ "Family", "Group" ].freeze
  SHARING_DEFAULTS = %w[shared private].freeze

  has_many :users, dependent: :destroy
  has_many :accounts, dependent: :destroy
  has_many :invitations, dependent: :destroy

  has_many :entries, through: :accounts
  has_many :transactions, through: :accounts

  has_many :tags, dependent: :destroy
  has_many :categories, dependent: :destroy
  has_many :merchants, dependent: :destroy, class_name: "FamilyMerchant"

  validates :date_format, inclusion: { in: DATE_FORMATS.map(&:last) }
  validates :month_start_day, inclusion: { in: 1..28 }
  validates :moniker, inclusion: { in: MONIKERS }
  validates :default_account_sharing, inclusion: { in: SHARING_DEFAULTS }
  validates :auto_generate_transaction_names, inclusion: { in: [ true, false ] }
  validates :manual_reconciliation, inclusion: { in: [ true, false ] }
  validates :categories_locked, inclusion: { in: [ true, false ] }
  # The searchable timezone select submits "" while no zone is saved yet;
  # store nil so provider date parsing keeps its default instead of raising.
  # Rails' friendly names (e.g. "Pacific Time (US & Canada)") are stored as
  # their IANA identifier, the value the timezone select offers.
  normalizes :timezone, with: ->(timezone) {
    timezone = timezone.strip
    ActiveSupport::TimeZone::MAPPING[timezone] || timezone.presence
  }
  validate :timezone_must_be_a_known_zone, if: :timezone_changed?
  validate :currency_must_be_known, if: :currency_changed?

  before_validation :normalize_currency
  before_validation :normalize_enabled_currencies!

  def primary_currency_code
    self.class.normalize_currency_code(currency) || "USD"
  end

  def default_currency_for_country
    self.class.default_currency_for_country(country)
  end

  def self.default_currency_for_country(country)
    country_currency = ISO3166::Country.new(country.to_s.upcase)&.currency_code
    normalize_currency_code(country_currency) || "USD"
  end

  def self.default_currency_by_country
    RegionsHelper::COUNTRY_MAPPING.keys.index_with { |country| default_currency_for_country(country) }
  end

  def self.normalize_currency_code(value)
    return if value.blank?

    Money::Currency.new(value).iso_code
  rescue Money::Currency::UnknownCurrencyError, ArgumentError
    nil
  end

  def custom_enabled_currencies?
    enabled_currencies.present?
  end

  def enabled_currency_codes(extra: [])
    selected_codes = if custom_enabled_currencies?
      [ primary_currency_code, *Array(enabled_currencies) ]
    else
      Money::Currency.as_options.map(&:iso_code)
    end

    normalize_currency_codes([ *selected_codes, *Array(extra) ])
  end

  def enabled_currency_objects(extra: [])
    enabled_currency_codes(extra:).map { |code| Money::Currency.new(code) }
  end

  def secondary_enabled_currency_objects(extra: [])
    enabled_currency_objects(extra:).reject { |currency| currency.iso_code == primary_currency_code }
  end



  def moniker_label
    case moniker.presence
    when nil, "Family"
      I18n.t("shared.family_moniker.singular", default: "Family")
    when "Group"
      I18n.t("shared.family_moniker.group_singular", default: "Group")
    else
      moniker
    end
  end

  def moniker_label_plural
    case moniker.presence
    when nil, "Family"
      I18n.t("shared.family_moniker.plural", default: "Families")
    when "Group"
      I18n.t("shared.family_moniker.group_plural", default: "Groups")
    else
      "#{moniker}s"
    end
  end

  def share_all_by_default?
    default_account_sharing == "shared"
  end

  # Shares every existing account in this family (except ones the user already
  # owns) with the given user, honoring the family's default sharing policy and
  # the user's role. Guests receive read_only; members/admins receive read_write.
  #
  # This is the single entry point for "a member just joined, give them the
  # accounts the family shares by default." It self-guards on the sharing policy
  # and family membership so every membership path (SSO JIT sign-up, token
  # registration, mobile SSO) can call it without reintroducing
  # the "member joined but sees nothing" bug. No-op when sharing is disabled or
  # there is nothing to share, and idempotent on re-run.
  def auto_share_existing_accounts_with(user)
    return unless share_all_by_default?
    # Load-bearing security guard: insert_all below bypasses AccountShare's
    # user_in_same_family / cannot_share_with_owner validations, so this
    # membership check is the ONLY thing preventing cross-family sharing.
    # Do not drop it when refactoring.
    return unless user&.persisted? && user.family_id == id

    permission = user.guest? ? "read_only" : "read_write"
    records = accounts.where.not(owner_id: user.id).pluck(:id).map do |account_id|
      { account_id: account_id, user_id: user.id, permission: permission,
        include_in_finances: true, created_at: Time.current, updated_at: Time.current }
    end

    AccountShare.insert_all(records, unique_by: %i[account_id user_id]) if records.any?
  end

  # The calendar date `time` falls on where the family lives. A background job
  # runs in the app's zone (UTC unless configured), so a sync that dates what it
  # finds by `Date.current` can land a day off the user's calendar. A blank or
  # unknown zone falls back to the app's, as Localize#resolved_timezone does.
  def local_date(time = Time.current)
    zone = timezone.present? ? ActiveSupport::TimeZone[timezone] : nil
    time.in_time_zone(zone || Time.zone).to_date
  end

  def uses_custom_month_start?
    month_start_day != 1
  end

  def custom_month_start_for(date)
    if date.day >= month_start_day
      Date.new(date.year, date.month, month_start_day)
    else
      previous_month = date - 1.month
      Date.new(previous_month.year, previous_month.month, month_start_day)
    end
  end

  def custom_month_end_for(date)
    start_date = custom_month_start_for(date)
    next_month_start = start_date + 1.month
    next_month_start - 1.day
  end

  def current_custom_month_period
    start_date = custom_month_start_for(Date.current)
    end_date = custom_month_end_for(Date.current)
    Period.custom(start_date: start_date, end_date: end_date)
  end

  def assigned_merchants
    merchant_ids = transactions.where.not(merchant_id: nil).pluck(:merchant_id).uniq
    Merchant.where(id: merchant_ids)
  end

  # Generates missing Brandfetch logos for provider merchants that have a
  # website, so records that got their website before Brandfetch was configured
  # self-heal (issue #2925). Returns the number of logos generated.
  #
  # Logos are cosmetic: a failure here must not fail the callers (post-sync
  # rule application).
  def backfill_provider_merchant_logos
    ProviderMerchant.where(id: transactions.select(:merchant_id)).backfill_logos
  rescue StandardError => e
    Rails.logger.error("Failed to backfill provider merchant logos for family #{id}: #{e.message}")
    0
  end

  def available_merchants
    assigned_ids = transactions.where.not(merchant_id: nil).pluck(:merchant_id).uniq
    recently_unlinked_ids = FamilyMerchantAssociation
      .where(family: self)
      .recently_unlinked
      .pluck(:merchant_id)
    family_merchant_ids = merchants.pluck(:id)
    Merchant.where(id: (assigned_ids + recently_unlinked_ids + family_merchant_ids).uniq)
  end

  # Merchant names already associated with this family (via any provider, or a
  # manually created FamilyMerchant) -- used to recognize a merchant embedded in
  # noisy provider text (e.g. Enable Banking's remittance lines) without
  # inventing a new one from scratch. Deliberately excludes recently-unlinked
  # merchants (unlike available_merchants), since those were explicitly removed.
  def known_merchant_names
    (assigned_merchants.pluck(:name) + merchants.pluck(:name)).uniq
  end

  def assigned_merchants_for(user)
    merchant_ids = Transaction.joins(:entry)
      .where(entries: { account_id: accounts.accessible_by(user).select(:id) })
      .where.not(merchant_id: nil)
      .distinct
      .pluck(:merchant_id)
    Merchant.where(id: merchant_ids)
  end

  def available_merchants_for(user)
    assigned_ids = Transaction.joins(:entry)
      .where(entries: { account_id: accounts.accessible_by(user).select(:id) })
      .where.not(merchant_id: nil)
      .distinct
      .pluck(:merchant_id)
    recently_unlinked_ids = FamilyMerchantAssociation
      .where(family: self)
      .recently_unlinked
      .pluck(:merchant_id)
    family_merchant_ids = merchants.pluck(:id)
    Merchant.where(id: (assigned_ids + recently_unlinked_ids + family_merchant_ids).uniq)
  end

  # Memoized per user: the layout renders the account sidebar on every page
  # (mobile + desktop, each with 3 tabs), so a single request can ask for the
  # balance sheet many times. Rebuilding it repeats the account/sync/exchange-
  # rate queries it depends on.
  def balance_sheet(user: Current.user)
    @balance_sheets ||= {}
    @balance_sheets[user&.id] ||= BalanceSheet.new(self, user: user)
  end

  def income_statement(user: Current.user, accounts: nil)
    IncomeStatement.new(self, user: user, accounts: accounts)
  end

  def eu?
    country != "US" && country != "CA"
  end

  def requires_exchange_rates_data_provider?
    # If family has any accounts not denominated in the family's currency, they need a provider for historical exchange rates
    return true if accounts.where.not(currency: self.currency).any?

    # If family has any entries in different currencies, they need a provider for historical exchange rates
    uniq_currencies = entries.pluck(:currency).uniq
    return true if uniq_currencies.count > 1
    return true if uniq_currencies.count > 0 && uniq_currencies.first != self.currency

    false
  end

  def missing_data_provider?
    (requires_exchange_rates_data_provider? && ExchangeRate.provider.nil?)
  end

  # Currencies the family's accounts, entries or holdings use that have no
  # stored exchange rate into the family currency on any date. Totals built on
  # #rate_sql leave amounts in them out rather than counting them at 1;
  # totals built on #rates_for include them only if the provider supplies a
  # rate, which is then stored. The pages that show those totals say so.
  #
  # Pass the viewer's accounts so the note covers the totals they see: only
  # visible accounts count, and a member is not told about the currency of an
  # account shared with someone else.
  def currencies_without_exchange_rate(accounts: self.accounts)
    ExchangeRate.currencies_without_rate(currencies_in_use(accounts), to: currency)
  end

  # Currencies today's totals convert whose newest rate into the family
  # currency is too old to count as today's, mapped to that rate's date. Today's
  # totals use it, and the same pages say so. Only balances and current holdings
  # count: a currency only old entries use is converted at its own date's rate,
  # so an old newest rate is not out of date for it.
  def stale_exchange_rate_dates(accounts: self.accounts)
    ExchangeRate.stale_rate_dates(currencies_held_now(accounts), to: currency)
  end

  def oldest_entry_date
    entries.order(:date).first&.date || Date.current
  end

  # Earliest transaction date: the family's first real activity.
  # Unlike oldest_entry_date (any entry type), valuations and opening balances don't count here, so a
  # single old valuation can't stretch All-range charts back for years (#4007).
  # Returns nil when the family has no transactions yet.
  def earliest_activity_date
    entries.where(entryable_type: "Transaction").minimum(:date)
  end

  # Used for invalidating family / balance sheet related aggregation queries
  def build_cache_key(key, invalidate_on_data_updates: false)
    # Our data sync process updates this timestamp whenever any family account successfully completes a data update.
    # By including it in the cache key, we can expire caches every time family account data changes.
    data_invalidation_key = invalidate_on_data_updates ? latest_sync_completed_at : nil

    [
      id,
      currency,
      key,
      data_invalidation_key,
      accounts_status_version
    ].compact.join("_")
  end

  # Used for invalidating entry related aggregation queries
  def entries_cache_version
    count, max_at = entries_count_and_max_updated_at
    "#{count}-#{max_at&.to_f || 0}-#{categories_version}"
  end

  # Used for caches keyed on entries (e.g. the transactions index's
  # uncategorized count). Counts capture deletions, and full-precision
  # timestamps distinguish updates within the same second.
  def entries_version
    count, max_at = entries_count_and_max_updated_at
    "#{count}-#{max_at&.to_f}-#{categories_version}"
  end

  # Category deletion can nullify a late assignment without touching its
  # entry; category metadata also affects cached entry results.
  def categories_version
    count, max_at = categories.pick(Arel.sql("count(*)"), Arel.sql('max("categories"."updated_at")'))
    "#{count}-#{max_at&.to_f || 0}"
  end

  # Tag changes write taggings without touching their entries, so caches
  # whose results depend on tag membership key on this too. The tag count
  # catches a merge or a deletion, which moves or drops taggings without
  # adding one.
  def tags_version
    tag_count, tag_max_at = tags.pick(Arel.sql("count(*)"), Arel.sql('max("tags"."updated_at")'))
    tagging_count, tagging_max_at = Tagging.joins(:tag).where(tags: { family_id: id })
      .pick(Arel.sql("count(*)"), Arel.sql('max("taggings"."updated_at")'))
    "#{tag_count}-#{tag_max_at&.to_f}-#{tagging_count}-#{tagging_max_at&.to_f}"
  end

  # Used for invalidating caches whose results depend on which accounts are
  # active/draft vs. disabled (e.g. AccountsController#toggle_active changes
  # nothing on entries, but changes which entries `uncategorized_transactions`
  # considers accessible).
  def accounts_status_version
    count, max_at = accounts.pick(Arel.sql("count(*)"), Arel.sql('max("accounts"."updated_at")'))
    "#{count}-#{max_at&.to_f}"
  end

  def self_hoster?
    Rails.application.config.app_mode.self_hosted?
  end

  # The family's timezone, validated and with a safe fallback -- used both by
  # `Localize#switch_timezone` (request path) and `Sync#perform` (background
  # path), so a scheduled entry's "has it arrived yet?" check (Entry#scheduled?)
  # agrees with the family's own clock in both places instead of silently
  # defaulting to the app's zone (UTC) only in the background.
  #
  # `timezone` is a free-text IANA name (e.g. from an older DB dump, or a zone
  # the tzdata maintainers later renamed, like the historical "Europe/Kiev" ->
  # "Europe/Kyiv" switch), so this re-validates rather than trusting the
  # column -- see `timezone_must_be_a_known_zone` below.
  def resolved_time_zone
    return Time.zone if timezone.blank?

    zone = ActiveSupport::TimeZone[timezone]
    return zone if zone.present?

    log_invalid_timezone_once
    Time.zone
  end

  # How often to write a DebugLogEntry for the same (family, bad value)
  # pair. `resolved_time_zone` runs on every request and every sync, so
  # without this an affected family would write one row per call forever.
  INVALID_TIMEZONE_LOG_INTERVAL = 1.day
  private_constant :INVALID_TIMEZONE_LOG_INTERVAL

  private
    # One scan of the family's entries instead of two separate aggregates.
    def entries_count_and_max_updated_at
      entries.pick(Arel.sql("count(*)"), Arel.sql('max("entries"."updated_at")'))
    end

    # Currencies of the given visible accounts' balances. Cached; see
    # #exchange_rate_currencies_cache_key.
    def currencies_held_now(scope)
      account_ids = self.accounts.visible.where(id: scope.select(:id)).pluck(:id).sort
      Rails.cache.fetch(exchange_rate_currencies_cache_key("currencies_held_now", account_ids), expires_in: 24.hours) do
        Account.where(id: account_ids).distinct.pluck(:currency)
      end
    end

    # Currencies used by the given accounts that are visible and by their
    # entries. Memoised per scope, so repeated reads in
    # one render share one set of queries, and cached across requests; see
    # #exchange_rate_currencies_cache_key.
    def currencies_in_use(scope)
      account_ids = self.accounts.visible.where(id: scope.select(:id)).pluck(:id).sort
      @currencies_in_use ||= {}
      @currencies_in_use[account_ids] ||= Rails.cache.fetch(exchange_rate_currencies_cache_key("currencies_in_use", account_ids), expires_in: 24.hours) do
        (
          Account.where(id: account_ids).distinct.pluck(:currency) +
            Entry.where(account_id: account_ids).distinct.pluck(:currency)
        ).compact.uniq
      end
    end

    # The lists change when entries or accounts do. Entries
    # change through syncs, so the key moves on any sync activity,
    # not only completion: a sync that fails still lets a newly used currency
    # through. build_cache_key adds account changes, and the account ids keep
    # members who see different accounts apart. Each move leaves the old key
    # behind; the 24-hour expiry bounds how long such a key lives, not how
    # many there are.
    def exchange_rate_currencies_cache_key(name, account_ids)
      build_cache_key("#{name}_#{latest_sync_activity_at&.to_f}_#{Digest::SHA256.hexdigest(account_ids.join(","))}")
    end

    def log_invalid_timezone_once
      cache_key = [ "invalid_family_timezone", id, timezone ]

      # `fetch` is read-then-write, not atomic -- two concurrent
      # requests/jobs could both see a miss and both log. `write(unless_exist:
      # true)` maps to Redis's atomic SET NX in production, so only one ever
      # wins the lease and logs.
      lease_acquired = Rails.cache.write(cache_key, true, expires_in: INVALID_TIMEZONE_LOG_INTERVAL, unless_exist: true)
      return unless lease_acquired

      DebugLogEntry.capture(
        category: "other",
        level: "warn",
        message: "Invalid family timezone #{timezone.inspect}, falling back to #{Time.zone.name}",
        source: "Family#resolved_time_zone",
        family: self
      )
    end

    def normalize_enabled_currencies!
      if enabled_currencies.blank?
        self.enabled_currencies = nil
        return
      end

      normalized_codes = normalize_currency_codes([ primary_currency_code, *Array(enabled_currencies) ])
      all_codes = Money::Currency.as_options.map(&:iso_code)
      all_selected = normalized_codes.size == all_codes.size && (normalized_codes - all_codes).empty?
      self.enabled_currencies = all_selected ? nil : normalized_codes
    end

    def normalize_currency
      self.currency = self.class.normalize_currency_code(currency) || currency
    end

    def currency_must_be_known
      errors.add(:currency, :invalid) if self.class.normalize_currency_code(currency).nil?
    end

    def normalize_currency_codes(values)
      Array(values).filter_map { |value| self.class.normalize_currency_code(value) }.uniq
    end

    # Not a plain `inclusion: { in: ActiveSupport::TimeZone.all.map(&:name) }`
    # on purpose: the settings form submits `tz.tzinfo.identifier` (e.g.
    # "America/New_York"), not `tz.name` (e.g. "Eastern Time (US & Canada)")
    # -- see RegionsHelper#timezone_options. For every zone Rails ships,
    # those two differ, so an inclusion check against `.name` would reject
    # every legitimate value the form actually submits. `ActiveSupport::TimeZone[]`
    # resolves both forms, and is the same lookup `Localize#resolved_timezone`
    # uses at request time, so "valid at save time" and "valid when rendering"
    # can't drift apart.
    #
    # Only runs when timezone is actually being changed (see the `if:` on the
    # `validate` call above). A family that already has a stale value from
    # before this validation existed (the exact case in #390) must still be
    # able to save unrelated changes -- e.g. a settings update, or any
    # background job touching the record -- without being blocked by a field
    # nobody is currently trying to set. That value still can't crash a
    # request either way, since Localize#resolved_timezone falls back safely
    # regardless of whether this validation ever ran.
    def timezone_must_be_a_known_zone
      return if timezone.blank?

      errors.add(:timezone, :invalid) if ActiveSupport::TimeZone[timezone].blank?
    end
end
