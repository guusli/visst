# Fills in the category of a family's uncategorized transactions with AI, never over one that's
# locked. AutoCategorizeJob runs it one batch at a time.
class Family::AutoCategorizer
  INSTRUCTIONS = <<~TEXT.freeze
    You categorize transactions for a personal finance app. You get the user's categories and a
    list of transactions, both as JSON.

    - Return one result per transaction, matched by transaction_id.
    - Use a category_name exactly as given. Prefer a subcategory over its parent.
    - Match expenses to expense categories and income to income categories.
    - Return null when you're less than 60% confident, or when the description is generic (a card
      terminal, a bank transfer, a cash withdrawal). A missing category is better than a wrong one.
    - Payment processors such as "SQ *", "PAYPAL *" or "KLARNA*" are prefixes: go by the merchant
      after them.

    Answer with only this JSON, without explanation:
    {"categorizations": [{"transaction_id": "...", "category_name": "..."}]}
  TEXT

  def initialize(family, transaction_ids:)
    @family = family
    @transaction_ids = transaction_ids
  end

  # Returns how many transactions got a category.
  def auto_categorize
    transactions = categorizable.preload(:merchant, :entry).to_a
    return 0 if transactions.empty? || categories.empty?

    provider = Provider::Openai.from_settings
    return 0 unless provider

    answer = provider.complete_json(
      instructions: INSTRUCTIONS,
      input: { categories: categories_input, transactions: transactions.map { transaction_input(_1) } }.to_json,
      schema: schema(transactions),
      schema_name: "transaction_categories"
    )
    categorized_ids = apply(decisions_from(answer))
    log(provider, asked: transactions.size, categorized_ids:)
    categorized_ids.size
  end

  private
    attr_reader :family, :transaction_ids

    # Read again when the answer is applied, so nothing changed meanwhile is overwritten.
    # Callers `preload`, not `includes`: the entries condition would turn `includes` into outer
    # joins, and Postgres refuses the apply step's FOR UPDATE on those.
    def categorizable
      family.transactions.with_entry
            .where(id: transaction_ids, category_id: nil, entries: { excluded: false })
            .where.not(kind: Transaction::UNCATEGORIZED_EXCLUDED_KINDS)
            .enrichable(:category_id)
    end

    def categories = @categories ||= family.categories.includes(:parent).to_a

    def categories_input = categories.map { { name: _1.name, parent: _1.parent&.name }.compact }

    def transaction_input(transaction)
      entry = transaction.entry
      {
        transaction_id: transaction.id,
        amount: entry.amount.abs,
        currency: entry.currency,
        type: entry.classification,
        description: [ entry.name, entry.notes ].compact_blank.join(" "),
        merchant: transaction.merchant&.name
      }.compact
    end

    def schema(transactions)
      {
        type: "object",
        properties: {
          categorizations: {
            type: "array",
            items: {
              type: "object",
              properties: {
                transaction_id: { type: "string", enum: transactions.map(&:id) },
                category_name: { type: %w[string null], enum: [ *categories.map(&:name).uniq, nil ] }
              },
              required: %w[transaction_id category_name],
              additionalProperties: false
            }
          }
        },
        required: %w[categorizations],
        additionalProperties: false
      }
    end

    # { transaction id => category id }, leaving out what doesn't name a category of the family's.
    def decisions_from(answer)
      Array(answer["categorizations"]).grep(Hash).each_with_object({}) do |item, decisions|
        category = category_named(item["category_name"])
        decisions[item["transaction_id"].to_s] = category.id if category
      end
    end

    # Small models vary case and punctuation: "food and drink" is "Food & Drink".
    def category_named(name)
      return if name.blank?

      categories.find { _1.name == name } || categories.find { normalized(_1.name) == normalized(name) }
    end

    def normalized(name) = name.to_s.downcase.gsub("&", "and").gsub(/[^\p{L}\p{N}]/, "")

    # Locks the category it sets, so a later run doesn't ask again; a person's own edit still wins.
    def apply(decisions)
      Transaction.transaction do
        # A category deleted while the model answered would fail the whole batch.
        category_ids = family.categories.where(id: decisions.values).lock.pluck(:id)

        categorizable.where(id: decisions.keys).preload(:entry).lock.filter_map do |transaction|
          category_id = decisions[transaction.id]
          next unless category_ids.include?(category_id)

          transaction.enrich_attribute(:category_id, category_id, source: "ai")
          transaction.lock_attr!(:category_id)
          transaction.id
        end
      end
    end

    def log(provider, asked:, categorized_ids:)
      DebugLogEntry.capture(
        category: "auto_categorization", level: "info", message: "AI categorized #{categorized_ids.size} of #{asked} transactions",
        source: self.class.name, family:, metadata: { model: provider.model, categorized_transaction_ids: categorized_ids }
      )
    end
end
