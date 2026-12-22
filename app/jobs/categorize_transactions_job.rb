# Categorizes what a sync brought in (Family::Categorizable).
class CategorizeTransactionsJob < ApplicationJob
  queue_as :medium_priority

  def perform(family)
    family.categorize_new_transactions
  end
end
