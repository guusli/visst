# The bank reports a purchase as pending and again when it's booked. Mostly the
# sync joins the two; this is for when it couldn't tell.
class Api::V1::TransactionDuplicatesController < Api::V1::BaseController
  include Api::V1::TransactionJson

  before_action :require_write_permission, except: :index

  def index
    entries = mergeable? ? entry.transaction.merge_candidates.includes(entryable: INCLUDES) : []
    render json: { transactions: entries.map { |candidate| transaction_json(candidate.transaction) } }
  end

  def create
    posted_entry = entry.transaction.merge_candidates.unscope(:limit).find_by(id: text_param(:into_id))
    return render_error(:unprocessable_entity, t("api.errors.merge.not_possible")) unless mergeable? && posted_entry
    return render_error(:unprocessable_entity, t("api.errors.merge.failed")) unless entry.transaction.merge_into!(posted_entry)

    render_details(posted_entry.id)
  rescue ActiveRecord::RecordNotDestroyed
    render_error :unprocessable_entity, t("api.errors.merge.failed")
  end

  def dismiss
    return render_error(:unprocessable_entity, t("api.errors.merge.no_suggestion")) unless entry.transaction.dismiss_duplicate_suggestion!

    render_details
  end

  private
    def require_write_permission
      render_error(:forbidden, t("accounts.not_authorized")) unless AccountPolicy.new(Current.user, entry.account).update?
    end
end
