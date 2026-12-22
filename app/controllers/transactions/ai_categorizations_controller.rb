class Transactions::AiCategorizationsController < ApplicationController
  include AiFeatureGuard

  requires_ai :categorize, only: :create

  # Queues AI over every uncategorized transaction the user may annotate. The
  # categories appear as the job's batches land.
  def create
    if Current.family.categories.none?
      return redirect_back_or_to transactions_path, alert: t(".no_categories")
    end

    count = Current.family.auto_categorize_entries_later(Current.annotatable_entries)
    notice = count.zero? ? t(".none") : t(".queued", count: count)
    redirect_back_or_to transactions_path, notice: notice
  end
end
