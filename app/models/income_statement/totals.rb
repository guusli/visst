class IncomeStatement::Totals
  # Bump when TotalsRow changes: persisted rows must deserialize with this shape.
  CACHE_VERSION = "v6"

  include IncomeStatement::ScopedTransactionsQuery

  def initialize(family, transactions_scope:, date_range:, included_account_ids: nil)
    @family = family
    @transactions_scope = transactions_scope
    @date_range = date_range
    @included_account_ids = included_account_ids

    validate_date_range!
  end

  def call
    # No finance accounts means no transactions to report
    return [] if @included_account_ids&.empty?

    ActiveRecord::Base.connection.select_all(query_sql).map do |row|
      TotalsRow.new(
        parent_category_id: row["parent_category_id"],
        category_id: row["category_id"],
        classification: row["classification"],
        # NULL when no entry in the group had an exchange rate to the family currency.
        total: row["total"] || BigDecimal("0")
      )
    end
  end

  private
    TotalsRow = Data.define(:parent_category_id, :category_id, :classification, :total)

    def query_sql
      ActiveRecord::Base.sanitize_sql_array([
        totals_query_sql,
        sql_params
      ])
    end

    def totals_query_sql
      <<~SQL
        SELECT
          c.id as category_id,
          c.parent_id as parent_category_id,
          #{classification_sql("at")} as classification,
          ABS(SUM(#{converted_amount_sql("at")})) as total
        FROM (#{@transactions_scope.to_sql}) at
        #{entries_join_sql("at")}
        #{accounts_join_sql}
        LEFT JOIN categories c ON c.id = at.category_id
        WHERE #{reportable_conditions_sql("at")}
        GROUP BY c.id, c.parent_id, #{classification_sql("at")}
      SQL
    end

    def sql_params
      params = base_sql_params(start_date: @date_range.begin, end_date: @date_range.end)

      # Add included account IDs for per-user finance scoping
      params[:included_account_ids] = @included_account_ids if @included_account_ids

      params
    end
end
