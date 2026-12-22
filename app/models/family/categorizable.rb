# How a family's transactions get their categories without anyone picking them: from similar
# transactions, then a classifier trained on the family's own choices, then AI for what's left.
# None of them touches an attribute a person has set (Enrichable).
module Family::Categorizable
  extend ActiveSupport::Concern

  # Runs after every sync. AI needs a configured provider and the family's consent.
  def categorize_new_transactions
    fill_similar_merchants
    bayes_categorize_uncategorized
    auto_categorize_entries_later(entries) if Provider::Openai.configured? && ai_consented?
  end

  # Whether the family lets AI see its data without anyone asking for it. Families don't record
  # this, so a family admin's own AI switch stands in for it: a member's covers only what that
  # member does.
  def ai_consented?
    users.where(role: %w[admin super_admin], active: true, ai_enabled: true).exists?
  end

  # Queues AI over the uncategorized transactions among the entries that no one has locked.
  # Returns how many were queued.
  def auto_categorize_entries_later(entries)
    uncategorized = entries.uncategorized_transactions.excluding_split_parents
    ids = transactions.where(id: uncategorized.select(:entryable_id)).enrichable(:category_id).pluck(:id)
    AutoCategorizeJob.perform_later(self, ids) if ids.any?
    ids.size
  end

  def bayes_settings_object
    Family::BayesSettings.new(bayes_settings)
  end

  # Categorizes the uncategorized transactions the classifier is sure of. Transfer legs and
  # excluded transactions never belong in Uncategorized, so they're left out. Returns how many
  # got a category.
  def bayes_categorize_uncategorized(scope = categorizable_transactions)
    scope = scope.with_entry.where(entries: { excluded: false }, category_id: nil)
                 .where.not(kind: Transaction::UNCATEGORIZED_EXCLUDED_KINDS).enrichable(:category_id)
    requested = scope.count
    return 0 if requested.zero?

    result = Family::BayesCategorizer.new(self, settings: bayes_settings_object).classify_and_apply(scope.select(:id))
    DebugLogEntry.capture(
      category: "auto_categorization",
      level: "info",
      message: "Bayesian categorization categorized #{result.categorized_ids.size} of #{requested} transactions",
      source: self.class.name,
      family: self,
      metadata: { requested_count: requested, categorized_count: result.categorized_ids.size, modified_count: result.modified_count }
    )
    result.modified_count
  end

  # Copies near-duplicates' merchant to every transaction in scope without one the user hasn't
  # locked, transfers aside. Returns how many got one.
  def fill_similar_merchants(scope = categorizable_transactions)
    ids = scope.where(merchant_id: nil).where.not(kind: Transaction::TRANSFER_KINDS).enrichable(:merchant_id).pluck(:id)
    return 0 if ids.empty?

    filled = Family::SimilarMerchantFiller.new(self).fill(ids)
    DebugLogEntry.capture(
      category: "auto_categorization",
      level: "info",
      message: "Near-duplicate merchant fill gave #{filled} of #{ids.size} transactions a merchant",
      source: self.class.name,
      family: self,
      metadata: { requested_count: ids.size, filled_count: filled }
    )
    filled
  end

  private
    def categorizable_transactions
      transactions.visible.with_entry.merge(Entry.excluding_split_parents)
    end
end
