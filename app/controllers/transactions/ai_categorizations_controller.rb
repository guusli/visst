class Transactions::AiCategorizationsController < ApplicationController
  # Queues AI over every uncategorized transaction the user may annotate. The
  # categories appear as the job's batches land.
  def create
    return back_with(alert: t(".not_configured")) unless Provider::Openai.configured?
    return back_with(alert: t(".turned_off")) unless Current.user.ai_enabled?
    return back_with(alert: t(".no_categories")) if Current.family.categories.none?

    count = Current.family.auto_categorize_entries_later(Current.annotatable_entries)
    back_with(notice: count.zero? ? t(".none") : t(".queued", count: count))
  end

  private
    def back_with(**flash)
      redirect_back_or_to transactions_path, **flash
    end
end
