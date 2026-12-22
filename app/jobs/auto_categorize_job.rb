# Categorizes a family's transactions with AI, one batch per job, so categories appear as they're
# answered and a retry only repeats its own batch.
class AutoCategorizeJob < ApplicationJob
  queue_as :low_priority

  # A bad key, a missing model or an unusable answer won't pass on its own.
  discard_on(Provider::Openai::Error) { |job, error| job.log_failure(error) }
  # Declared last, so it's checked before the parent class above.
  retry_on Provider::Openai::RetryableError, wait: :polynomially_longer, attempts: 5 do |job, error|
    job.log_failure(error)
  end

  def perform(family, transaction_ids)
    batch, rest = transaction_ids.partition.with_index { |_, index| index < Provider::Openai.items_per_call }

    Family::AutoCategorizer.new(family, transaction_ids: batch).auto_categorize
    self.class.perform_later(family, rest) if rest.any?
  end

  def log_failure(error)
    family, transaction_ids = arguments
    DebugLogEntry.capture(
      category: "auto_categorization", level: "error", message: "AI categorization failed: #{error.message}",
      source: self.class.name, family:, metadata: { error_class: error.class.name, outstanding: transaction_ids.size }
    )
  end
end
