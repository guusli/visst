# SQL building blocks for IncomeStatement::Totals: which rows count as
# reportable transactions and how amounts convert to the family currency.
#
# Fragments are parameterized by `t`, the alias the calling query gives its
# transactions table or scope subquery, and assume the entry and account
# aliases (`ae`, `a`). The including class must set `@family`.
module IncomeStatement::ScopedTransactionsQuery
  private
    # Loan payments are cash outflows whatever their sign, so they classify as
    # expense; other negative amounts classify as income.
    def classification_sql(t)
      "CASE WHEN #{t}.kind = 'loan_payment' THEN 'expense' WHEN ae.amount < 0 THEN 'income' ELSE 'expense' END"
    end

    # Entry amount converted to the family currency (see ExchangeRate.rate_sql).
    # Loan-payment outflows are flipped positive so they add to
    # expense totals. NULL for a currency with no rate at all, so the entry is
    # left out of a SUM rather than counted at 1.
    def converted_amount_sql(t)
      rate = ExchangeRate.rate_sql(from: "ae.currency", to: ":target_currency", on: "ae.date")
      "CASE WHEN #{t}.kind = 'loan_payment' THEN ABS(ae.amount * #{rate}) ELSE ae.amount * #{rate} END"
    end

    def entries_join_sql(t)
      "JOIN entries ae ON ae.entryable_id = #{t}.id AND ae.entryable_type = 'Transaction'"
    end

    def accounts_join_sql
      "JOIN accounts a ON a.id = ae.account_id"
    end

    def budget_excluded_kinds_sql
      @budget_excluded_kinds_sql ||= Transaction::BUDGET_EXCLUDED_KINDS.map { |k| "'#{k}'" }.join(", ")
    end

    def reportable_conditions_sql(t)
      <<~SQL
        #{t}.kind NOT IN (#{budget_excluded_kinds_sql})
        AND ae.excluded = false
        AND a.family_id = :family_id
        AND a.status IN ('draft', 'active')
        AND a.exclude_from_reports = false
        #{include_finance_accounts_sql}
      SQL
    end

    # Named-parameter account scoping, for queries bound with sql_params.
    def include_finance_accounts_sql
      return "" if @included_account_ids.nil?
      "AND a.id IN (:included_account_ids)"
    end

    def base_sql_params(extra = {})
      { target_currency: @family.currency, family_id: @family.id }.merge(extra)
    end

    def validate_date_range!
      unless @date_range.is_a?(Range)
        raise ArgumentError, "date_range must be a Range, got #{@date_range.class}"
      end

      unless @date_range.begin.respond_to?(:to_date) && @date_range.end.respond_to?(:to_date)
        raise ArgumentError, "date_range must contain date-like objects"
      end
    end
end
