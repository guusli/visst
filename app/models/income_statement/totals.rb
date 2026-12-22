class IncomeStatement::Totals
  # Bump when TotalsRow changes: persisted rows must deserialize with this shape.
  CACHE_VERSION = "v5"

  include IncomeStatement::ScopedTransactionsQuery

  def initialize(family, transactions_scope:, date_range:, included_account_ids: nil, group_by_month: false)
    @family = family
    @transactions_scope = transactions_scope
    @date_range = date_range
    @included_account_ids = included_account_ids
    @group_by_month = group_by_month

    validate_date_range!
  end

  def call
    # No finance accounts means no transactions to report
    return [] if @included_account_ids&.empty?

    ActiveRecord::Base.connection.select_all(query_sql).map do |row|
      # The query's total is NULL when no entry in the group had an exchange
      # rate to the family currency, as opposed to a recorded 0.
      total = row["total"]

      TotalsRow.new(
        parent_category_id: row["parent_category_id"],
        category_id: row["category_id"],
        classification: row["classification"],
        total: total || BigDecimal("0"),
        transactions_count: row["transactions_count"],
        any_converted: !total.nil?,
        month: row["month"]&.to_date
      )
    end
  end

  # Currencies of the entries that add to these totals, with or without a rate.
  def currencies
    return [] if @included_account_ids&.empty?

    ActiveRecord::Base.connection.select_values(ActiveRecord::Base.sanitize_sql_array([
      "SELECT DISTINCT ae.currency FROM (#{@transactions_scope.to_sql}) at #{entries_join_sql('at')} #{accounts_join_sql} WHERE #{reportable_conditions_sql('at')} AND ae.amount <> 0",
      sql_params
    ]))
  end

  def reportable_transactions
    sql = ActiveRecord::Base.sanitize_sql_array([
      "SELECT at.id FROM (#{@transactions_scope.to_sql}) at #{entries_join_sql('at')} #{accounts_join_sql} WHERE #{reportable_conditions_sql('at')}",
      sql_params
    ])
    @family.transactions.where("transactions.id IN (#{sql})")
  end

  private
    # any_converted is false when no entry in the group had an exchange rate to
    # the family currency, so its total of 0 is not a recorded 0.
    TotalsRow = Data.define(:parent_category_id, :category_id, :classification, :total, :transactions_count, :any_converted, :month) do
      def initialize(month: nil, **rest) = super
    end

    def query_sql
      ActiveRecord::Base.sanitize_sql_array([
        totals_query_sql,
        sql_params
      ])
    end

    def totals_query_sql
      month_sql = "date_trunc('month', ae.date)::date"

      <<~SQL
        SELECT
          c.id as category_id,
          c.parent_id as parent_category_id,
          #{classification_sql("at")} as classification,
          #{"#{month_sql} as month," if @group_by_month}
          ABS(SUM(#{converted_amount_sql("at")})) as total,
          COUNT(ae.id) as transactions_count
        FROM (#{@transactions_scope.to_sql}) at
        #{entries_join_sql("at")}
        #{accounts_join_sql}
        LEFT JOIN categories c ON c.id = at.category_id
        WHERE #{reportable_conditions_sql("at")}
        GROUP BY c.id, c.parent_id, #{classification_sql("at")}#{", #{month_sql}" if @group_by_month}
      SQL
    end

    def sql_params
      params = base_sql_params(start_date: @date_range.begin, end_date: @date_range.end)

      # Add included account IDs for per-user finance scoping
      params[:included_account_ids] = @included_account_ids if @included_account_ids

      params
    end
end
