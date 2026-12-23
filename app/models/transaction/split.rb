# Divides a transaction into parts with their own category. The original stays,
# excluded, so the bank sync still recognizes it; its parts are what counts.
class Transaction::Split
  MIN_PARTS = 2
  MAX_PARTS = 50

  # The message is a key under api.errors.split.
  Refused = Class.new(StandardError)

  attr_reader :entry

  # Takes the original or any of its parts.
  def initialize(entry)
    @entry = entry.parent_entry || entry
  end

  def exists?
    entry.split_parent?
  end

  def possible?
    exists? || !(transaction.transfer? || transaction.pending? || entry.excluded?)
  end

  # In the order they were added.
  def parts
    entry.child_entries.order(:created_at, :id)
  end

  # Each part is { id:, name:, amount:, category_id: }. A part with an id is
  # changed in place, so it keeps its notes, tags and attachments. Parts left
  # out are removed.
  def save!(wanted)
    with_lock do
      raise Refused, "not_possible" unless possible?
      raise Refused, "wrong_total" unless wanted.sum { |part| part[:amount] } == entry.amount

      existing = parts.includes(:entryable).index_by(&:id)
      kept_ids = wanted.filter_map { |part| part[:id] }
      raise Refused, "changed_meanwhile" unless kept_ids.uniq.size == kept_ids.size && (kept_ids - existing.keys).empty?

      existing.except(*kept_ids).each_value { |part| remove_part!(part) }
      wanted.each { |part| part[:id] ? update_part!(existing[part[:id]], part) : add_part!(part) }

      entry.update!(excluded: true, user_modified: true)
    end
    entry.sync_account_later
  end

  def remove!
    with_lock do
      raise Refused, "not_split" unless exists?

      parts.each { |part| remove_part!(part) }
      entry.update!(excluded: false)
    end
    entry.sync_account_later
  end

  private
    delegate :transaction, to: :entry

    # Two requests, or a sync marking it as a transfer, could otherwise both
    # pass the checks. Transactions are locked before entries, as in
    # Entry.lock_for_bulk_update!, and a part's transfer before the part, as in
    # Transfer#confirm!.
    def with_lock
      Entry.transaction do
        transaction.lock!
        entry.lock!
        part_ids = entry.child_entries.pluck(:entryable_id)
        Transfer.where(outflow_transaction_id: part_ids).or(Transfer.where(inflow_transaction_id: part_ids)).order(:id).lock.pluck(:id)
        Transaction.where(id: part_ids).order(:id).lock.pluck(:id)
        yield
      end
    end

    def add_part!(part)
      part_transaction = Transaction.new(
        category_id: part[:category_id],
        merchant_id: transaction.merchant_id,
        tag_ids: transaction.tag_ids,
        kind: transaction.kind
      )
      # Balances convert each part by itself, so it needs the same rate.
      part_transaction.exchange_rate = transaction.exchange_rate if transaction.exchange_rate.present?

      entry.child_entries.create!(
        account: entry.account,
        date: entry.date,
        currency: entry.currency,
        import_locked: entry.import_locked,
        reconciled_status: entry.reconciled_status,
        name: part[:name],
        amount: part[:amount],
        entryable: part_transaction
      )
      keep_category!(part_transaction)
    end

    def update_part!(part_entry, part)
      part_transaction = part_entry.transaction
      new_category = part_transaction.category_id != part[:category_id]
      refuse_transfer!(part_transaction) if part_entry.amount != part[:amount]
      raise Refused, "part_is_transfer" if new_category && !part_transaction.category_editable?

      part_entry.update!(name: part[:name], amount: part[:amount])
      return unless new_category

      part_transaction.update!(category_id: part[:category_id])
      keep_category!(part_transaction)
    end

    def remove_part!(part_entry)
      refuse_transfer!(part_entry.transaction)
      part_entry.unsplitting = true
      part_entry.destroy!
    end

    # The other side of the transfer would be left with nothing to match. A
    # suggested transfer nobody confirmed goes away with the part.
    def refuse_transfer!(part_transaction)
      raise Refused, "part_is_transfer" if part_transaction.transfer?
    end

    # Automatic categorization leaves a category the user chose alone.
    def keep_category!(part_transaction)
      return unless part_transaction.category_id

      part_transaction.record_category_usage!
      part_transaction.lock_attr!(:category_id)
    end
end
