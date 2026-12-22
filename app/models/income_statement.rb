require "digest/md5"

class IncomeStatement
  attr_reader :family, :user

  def initialize(family, user: nil)
    @family = family
    @user = user || Current.user
  end

  def expense_totals(period: Period.current_month)
    key = period_cache_key(period)
    @expense_totals_by_period ||= {}
    return @expense_totals_by_period[key] if @expense_totals_by_period.key?(key)
    @expense_totals_by_period[key] = build_period_total(classification: "expense", period: period)
  end

  def income_totals(period: Period.current_month)
    key = period_cache_key(period)
    @income_totals_by_period ||= {}
    return @income_totals_by_period[key] if @income_totals_by_period.key?(key)
    @income_totals_by_period[key] = build_period_total(classification: "income", period: period)
  end

  def net_category_totals(period: Period.current_month)
    key = period_cache_key(period)
    @net_category_totals_by_period ||= {}
    return @net_category_totals_by_period[key] if @net_category_totals_by_period.key?(key)

    expense = expense_totals(period: period)
    income = income_totals(period: period)

    # Use a stable key for each category: id for persisted, invariant token for synthetic
    cat_key = ->(ct) {
      ct.category.uncategorized? ? :uncategorized : ct.category.id
    }

    expense_by_cat = expense.category_totals.reject { |ct| ct.category.subcategory? }.index_by { |ct| cat_key.call(ct) }
    income_by_cat = income.category_totals.reject { |ct| ct.category.subcategory? }.index_by { |ct| cat_key.call(ct) }

    all_keys = (expense_by_cat.keys + income_by_cat.keys).uniq
    raw_expense_categories = []
    raw_income_categories = []

    all_keys.each do |cat|
      exp_ct = expense_by_cat[cat]
      inc_ct = income_by_cat[cat]
      exp_total = exp_ct&.total || 0
      inc_total = inc_ct&.total || 0
      net = exp_total - inc_total
      category = exp_ct&.category || inc_ct&.category

      if net > 0
        raw_expense_categories << { category: category, total: net }
      elsif net < 0
        raw_income_categories << { category: category, total: net.abs }
      end
    end

    total_net_expense = raw_expense_categories.sum { |r| r[:total] }
    total_net_income = raw_income_categories.sum { |r| r[:total] }

    net_expense_categories = raw_expense_categories.map do |r|
      weight = total_net_expense.zero? ? 0 : (r[:total].to_f / total_net_expense) * 100
      CategoryTotal.new(category: r[:category], total: r[:total], currency: family.currency, weight: weight)
    end

    net_income_categories = raw_income_categories.map do |r|
      weight = total_net_income.zero? ? 0 : (r[:total].to_f / total_net_income) * 100
      CategoryTotal.new(category: r[:category], total: r[:total], currency: family.currency, weight: weight)
    end

    @net_category_totals_by_period[key] = NetCategoryTotals.new(
      net_expense_categories: net_expense_categories,
      net_income_categories: net_income_categories,
      total_net_expense: total_net_expense,
      total_net_income: total_net_income,
      currency: family.currency
    )
  end

  # The accounts these reports count; nil means every family account.
  def included_account_ids
    @included_account_ids ||= user&.finance_accounts&.pluck(:id)
  end

  private
    PeriodTotal = Data.define(:classification, :total, :currency, :category_totals)
    CategoryTotal = Data.define(:category, :total, :currency, :weight)
    NetCategoryTotals = Data.define(:net_expense_categories, :net_income_categories, :total_net_expense, :total_net_income, :currency)

    def categories
      # Keep Category#subcategory?'s parent-based orphan semantics without lazy loads.
      @categories ||= family.categories.includes(:parent).to_a
    end

    def period_cache_key(period)
      [ period.start_date, period.end_date ]
    end

    def build_period_total(classification:, period:)
      totals = totals_for_period(period).select { |t| t.classification == classification }
      classification_total = totals.sum(&:total)

      uncategorized_category = family.categories.uncategorized

      category_totals = [ *categories, uncategorized_category ].map do |category|
        parent_category_total = if category.uncategorized?
          totals.select { |t| t.category_id.nil? }&.sum(&:total) || 0
        else
          totals.select { |t| t.category_id == category.id }&.sum(&:total) || 0
        end

        children_totals = if category.uncategorized?
          0
        else
          totals.select { |t| t.parent_category_id == category.id }&.sum(&:total) || 0
        end

        category_total = parent_category_total + children_totals

        weight = (category_total.zero? ? 0 : category_total.to_f / classification_total) * 100

        CategoryTotal.new(
          category: category,
          total: category_total,
          currency: family.currency,
          weight: weight,
        )
      end

      PeriodTotal.new(
        classification: classification,
        total: category_totals.reject { |ct| ct.category.subcategory? }.sum(&:total),
        currency: family.currency,
        category_totals: category_totals
      )
    end

    def period_transactions(period)
      family.transactions.visible.excluding_pending.merge(Entry.excluding_scheduled).in_period(period)
    end

    def totals_for_period(period)
      @totals_for_period ||= {}
      @totals_for_period[period_cache_key(period)] ||=
        totals_query(transactions_scope: period_transactions(period), date_range: period.date_range)
    end

    def included_account_ids_hash
      @included_account_ids_hash ||= included_account_ids ? Digest::MD5.hexdigest(included_account_ids.sort.join(",")) : nil
    end

    def cache_freshness_key
      @cache_freshness_key ||= [
        Date.current,
        family.entries_cache_version,
        family.accounts_status_version,
        family.currency,
        ExchangeRate.updated_at_version
      ]
    end

    def totals_query(transactions_scope:, date_range:)
      sql_hash = Digest::MD5.hexdigest(transactions_scope.to_sql)

      Rails.cache.fetch([
        "income_statement", "totals_query", Totals::CACHE_VERSION, ExchangeRate::CONVERSION_CACHE_VERSION, family.id, user&.id, included_account_ids_hash, sql_hash, date_range.begin, date_range.end, *cache_freshness_key
      ]) { Totals.new(family, transactions_scope: transactions_scope, date_range: date_range, included_account_ids: included_account_ids).call }
    end
end
