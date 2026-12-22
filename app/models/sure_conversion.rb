# Makes a database that was used with Sure safe to use here.
#
# Sure has account types, entries and bank connections this app has no classes for, and loading one
# of their rows raises. The conversion keeps every account, balance and transaction, and removes only
# what belongs to features that don't exist here. It is all or nothing, and can be run again.
class SureConversion
  # Tables of features this app doesn't have, listed by name so that a table it doesn't know is left alone.
  UNUSED_TABLES = %w[
    account_statements addresses ai_comparisons ai_generation_run_items ai_generation_runs
    akahu_accounts akahu_items api_keys archived_exports binance_accounts binance_items
    brex_accounts brex_items budget_categories budget_shares budgets chats coinbase_accounts
    coinbase_items coinspot_accounts coinspot_items coinstats_accounts coinstats_items cryptos
    eval_datasets eval_results eval_runs eval_samples family_documents family_exports
    financekit_account_lineages financekit_accounts financekit_balance_observations
    financekit_batches financekit_conflicts financekit_items financekit_transactions
    fio_accounts fio_items goal_accounts goal_pledges goals holding_lot_disposals holding_lots
    holdings ibkr_accounts ibkr_items impersonation_session_logs impersonation_sessions
    import_mappings import_rows import_sessions import_source_mappings imports
    indexa_capital_accounts indexa_capital_items insights investments kraken_accounts
    kraken_items llm_usages lunchflow_accounts lunchflow_items mercury_accounts mercury_items
    messages mobile_devices monobank_accounts monobank_items notification_deliveries
    oauth_access_grants oauth_access_tokens oauth_applications oidc_identities
    onchain_wallet_accounts onchain_wallet_items other_assets other_liabilities plaid_accounts
    plaid_items properties provider_request_counts push_deliveries push_subscriptions
    questrade_accounts questrade_items recurrence_rules recurring_allocations
    recurring_match_rejections recurring_occurrences recurring_price_changes
    recurring_transaction_suggestions recurring_transactions redbark_accounts redbark_items
    retirement_plan_accounts retirement_plan_streams retirement_plans rule_actions
    rule_conditions rule_groups rule_runs rules securities security_classification_proposals
    security_constituents security_prices security_splits sharesight_accounts sharesight_items
    simplefin_accounts simplefin_items snaptrade_accounts snaptrade_items sophtron_accounts
    sophtron_items sso_audit_logs sso_identity_blocks sso_providers subscriptions tool_calls
    trade_republic_accounts trade_republic_items trades trading212_accounts trading212_items
    truelayer_accounts truelayer_items up_accounts up_items vehicles web_push_subscriptions
    weekly_cleanup_runs wise_accounts wise_items
  ].freeze

  CONNECTION_TYPES = %w[EnableBankingAccount].freeze
  SYNCABLE_TYPES = %w[Family Account EnableBankingItem].freeze
  ENRICHABLE_TYPES = (Entryable::TYPES + Accountable::TYPES + %w[Entry Account]).freeze

  def initialize(dry_run: true)
    @dry_run = dry_run
  end

  # Returns what was changed as { description => count }. A dry run does the same work and rolls it back.
  def call
    @report = {}

    ApplicationRecord.transaction do
      pin_history_of_converted_accounts
      pin_opening_balance_of_disconnected_accounts
      convert_accounts
      convert_transactions
      remove_unusable_rows
      clear_unused_tables
      raise ActiveRecord::Rollback if @dry_run
    end

    @report
  end

  private
    attr_reader :report

    def connection = ApplicationRecord.connection

    def count(description, sql, **binds)
      rows = connection.update(ApplicationRecord.sanitize_sql([ sql, binds ]))
      report[description] = report.fetch(description, 0) + rows if rows.positive?
    end

    # An investment or property account's value doesn't follow from its transactions, so its recorded
    # balances are kept as balance updates: the last one of each month, and the latest.
    def pin_history_of_converted_accounts
      insert_valuations "Month-end balances kept for converted accounts", kind: "reconciliation", source: <<~SQL
        SELECT DISTINCT ON (balances.account_id, date_trunc('month', balances.date))
               balances.account_id, balances.date, balances.end_balance AS amount, balances.currency,
               CASE WHEN accounts.accountable_type = 'OtherLiability' THEN 'Loan' ELSE 'Depository' END AS account_type
        FROM balances
        JOIN accounts ON accounts.id = balances.account_id AND accounts.currency = balances.currency
        WHERE accounts.accountable_type NOT IN (:account_types) AND balances.date <= CURRENT_DATE
        ORDER BY balances.account_id, date_trunc('month', balances.date), balances.date DESC
      SQL
    end

    # A connected account's balances are calculated back from what the bank reports. Without the
    # connection they are calculated forward, which only gives the same history from the right start.
    def pin_opening_balance_of_disconnected_accounts
      disconnected = <<~SQL
        accounts.accountable_type IN (:account_types)
          AND EXISTS (SELECT 1 FROM account_providers WHERE account_providers.account_id = accounts.id)
          AND NOT EXISTS (SELECT 1 FROM account_providers WHERE account_providers.account_id = accounts.id
                          AND account_providers.provider_type IN (:connection_types))
      SQL

      count "Opening balances corrected", <<~SQL, **types
        UPDATE entries SET amount = balances.end_balance, updated_at = NOW()
        FROM accounts, balances, valuations
        WHERE entries.account_id = accounts.id AND entries.entryable_type = 'Valuation'
          AND valuations.id = entries.entryable_id AND valuations.kind = 'opening_anchor'
          AND balances.account_id = accounts.id AND balances.date = entries.date
          AND balances.currency = accounts.currency AND entries.currency = accounts.currency
          AND entries.amount <> balances.end_balance AND #{disconnected}
      SQL

      insert_valuations "Opening balances added", kind: "opening_anchor", source: <<~SQL
        SELECT DISTINCT ON (accounts.id)
               accounts.id AS account_id, balances.date, balances.end_balance AS amount, balances.currency,
               accounts.accountable_type AS account_type
        FROM accounts
        JOIN balances ON balances.account_id = accounts.id AND balances.currency = accounts.currency
        WHERE #{disconnected}
          AND NOT EXISTS (SELECT 1 FROM entries JOIN valuations ON valuations.id = entries.entryable_id
                          WHERE entries.account_id = accounts.id AND entries.entryable_type = 'Valuation'
                            AND valuations.kind = 'opening_anchor')
        ORDER BY accounts.id, balances.date
      SQL
    end

    # A day that already has a balance entry keeps it.
    def insert_valuations(description, kind:, source:)
      names = Accountable::TYPES.map do |type|
        "WHEN #{connection.quote(type)} THEN #{connection.quote(Valuation::Name.new(kind, type).to_s)}"
      end

      count description, <<~SQL, **types, kind: kind
        WITH source AS (#{source}),
        pinned AS (
          SELECT gen_random_uuid() AS id, source.* FROM source
          WHERE NOT EXISTS (SELECT 1 FROM entries WHERE entries.account_id = source.account_id
                            AND entries.date = source.date AND entries.entryable_type = 'Valuation')
        ),
        inserted AS (
          INSERT INTO valuations (id, kind, created_at, updated_at) SELECT id, :kind, NOW(), NOW() FROM pinned
        )
        INSERT INTO entries (account_id, entryable_id, entryable_type, date, amount, currency, name, created_at, updated_at)
        SELECT account_id, id, 'Valuation', date, amount, currency, CASE account_type #{names.join(" ")} END, NOW(), NOW()
        FROM pinned
      SQL
    end

    def convert_accounts
      { "Loan" => "= 'OtherLiability'", "Depository" => "<> 'OtherLiability'" }.each do |type, condition|
        count "Accounts turned into plain #{type.titleize.downcase} accounts", <<~SQL, **types, type: type
          WITH converted AS (
            SELECT id, gen_random_uuid() AS accountable_id FROM accounts
            WHERE accountable_type NOT IN (:account_types) AND accountable_type #{condition}
          ),
          inserted AS (
            INSERT INTO #{type.constantize.quoted_table_name} (id, created_at, updated_at)
            SELECT accountable_id, NOW(), NOW() FROM converted
          )
          UPDATE accounts SET accountable_type = :type, accountable_id = converted.accountable_id, updated_at = NOW()
          FROM converted WHERE accounts.id = converted.id
        SQL
      end
    end

    def convert_transactions
      count "Investment contributions turned into transfers", <<~SQL, kinds: Transaction.kinds.values
        UPDATE transactions SET kind = 'funds_movement', updated_at = NOW() WHERE kind NOT IN (:kinds)
      SQL
    end

    def remove_unusable_rows
      count "Trades removed (their effect stays in the balances)",
            "DELETE FROM entries WHERE entryable_type NOT IN (:entry_types)", **types
      count "Tags on removed items", "DELETE FROM taggings WHERE taggable_type <> 'Transaction'"
      count "Edit history of removed items",
            "DELETE FROM data_enrichments WHERE enrichable_type NOT IN (:enrichable_types)", **types
      count "Sync schedules of other connections",
            "DELETE FROM sync_schedules WHERE syncable_type NOT IN (:syncable_types)", **types

      # Children first, then any left whose parent goes.
      connection.update(ApplicationRecord.sanitize_sql([ <<~SQL, types ]))
        UPDATE syncs SET parent_id = NULL
        WHERE parent_id IN (SELECT id FROM syncs WHERE syncable_type NOT IN (:syncable_types))
      SQL
      count "Sync history of other connections", "DELETE FROM syncs WHERE syncable_type NOT IN (:syncable_types)", **types
    end

    def clear_unused_tables
      tables = UNUSED_TABLES & connection.tables
      release_references_to(tables)

      # A table can only be emptied after the ones that point to it, so keep going round until none are left.
      until tables.empty?
        blocked = tables.reject { |table| clear(table) }
        raise "Could not clear #{blocked.to_sentence}" if blocked == tables
        tables = blocked
      end

      count "Links to other connections", "DELETE FROM account_providers WHERE provider_type NOT IN (:connection_types)", **types
    end

    def clear(table)
      ApplicationRecord.transaction(requires_new: true) do
        count "Rows in unused tables", "DELETE FROM #{connection.quote_table_name(table)}"
      end
      true
    rescue ActiveRecord::InvalidForeignKey
      false
    end

    def release_references_to(tables)
      (connection.tables - tables).each do |table|
        connection.foreign_keys(table).select { |key| key.to_table.in?(tables) }.each do |key|
          column = connection.quote_column_name(key.column)
          connection.update("UPDATE #{connection.quote_table_name(table)} SET #{column} = NULL WHERE #{column} IS NOT NULL")
        end
      end
    end

    def types
      { account_types: Accountable::TYPES, entry_types: Entryable::TYPES, connection_types: CONNECTION_TYPES,
        syncable_types: SYNCABLE_TYPES, enrichable_types: ENRICHABLE_TYPES }
    end
end
