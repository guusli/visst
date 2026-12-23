# Quick categorizing: one group of alike transactions at a time.
class Api::V1::UncategorizedTransactionsController < Api::V1::BaseController
  include Api::V1::TransactionJson

  # As many as POST /transactions/bulk_update takes. The rest come next.
  GROUP_SIZE = User::TRANSACTIONS_PER_PAGE_OPTIONS.max

  def show
    skip = params[:skip] == "0" ? 0 : positive_integer_param(:skip, default: 0)
    group = Transaction::Grouper.strategy.call(uncategorized, limit: 1, offset: skip).first

    render json: {
      remaining: uncategorized.uncategorized_transactions.count,
      can_auto_categorize: auto_categorize_refusal.nil?,
      group: group && group_json(group)
    }
  end

  def auto_categorize
    return render_error(:unprocessable_entity, t("transactions.ai_categorizations.create.#{auto_categorize_refusal}")) if auto_categorize_refusal

    render json: { count: Current.family.auto_categorize_entries_later(Current.annotatable_entries) }, status: :accepted
  end

  private
    def uncategorized
      Current.annotatable_entries.excluding_split_parents
    end

    def auto_categorize_refusal
      return "not_configured" unless Provider::Openai.configured?
      return "turned_off" unless Current.user.ai_enabled?
      "no_categories" if Current.family.categories.none?
    end

    def group_json(group)
      ids = group.entries.first(GROUP_SIZE).map(&:entryable_id)
      transactions = Transaction.where(id: ids).includes(INCLUDES).index_by(&:id)

      {
        name: group.display_name,
        type: group.transaction_type,
        count: group.entries.size,
        transactions: ids.filter_map { |id| transactions[id] }.map { |transaction| transaction_json(transaction) }
      }
    end
end
