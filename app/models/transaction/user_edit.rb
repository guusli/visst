# One user's edits to one transaction: which fields they may change, and saving
# them so that bank sync and automatic categorization leave them alone.
class Transaction::UserEdit
  ENTRY_FIELDS = %i[name date amount notes excluded].freeze
  FIELDS = (ENTRY_FIELDS + %i[category_id merchant_id tag_ids one_time]).freeze

  def initialize(entry, user)
    @entry = entry
    @transaction = entry.transaction
    @policy = AccountPolicy.new(user, entry.account)
  end

  def editable_fields
    @editable_fields ||= begin
      fields = []
      fields += annotation_fields if policy.annotate?
      fields += owner_fields if policy.update?
      FIELDS & fields
    end
  end

  def deletable?
    policy.update? && !entry.split_child?
  end

  # Tags come as what to add and remove, so a tag that a rule adds meanwhile stays.
  def save!(changes, add_tag_ids: [], remove_tag_ids: [])
    tags_changed = add_tag_ids.any? || remove_tag_ids.any?

    Entry.transaction do
      # Transactions are locked before entries, as in Entry.lock_for_bulk_update!.
      transaction.lock!
      entry.update!(entry_attributes(changes))
      entry.sync_account_later if entry.saved_changes_affect_balances?
      transaction.record_category_usage!
      entry.lock_saved_attributes!

      if tags_changed
        transaction.merge_tag_changes!(add_tag_ids, remove_tag_ids, available_tags: entry.account.family.tags)
        transaction.lock_attr!(:tag_ids)
      end

      # The category's own lock is enough to keep it; the rest of the entry can
      # still be updated by the bank.
      entry.mark_user_modified! unless changes.keys == [ :category_id ] && !tags_changed
    end
  end

  private
    attr_reader :entry, :transaction, :policy

    def annotation_fields
      fields = [ :notes ]
      fields << :category_id if transaction.category_editable?
      fields += %i[merchant_id tag_ids] unless transaction.transfer?
      fields
    end

    def owner_fields
      fields = []
      fields << :name unless entry.split_child?
      fields << :excluded unless entry.split_parent?
      fields << :one_time unless entry.split_child? || transaction.transfer?
      unless entry.linked? || entry.split_child? || entry.split_parent?
        fields << :date
        fields << :amount unless transaction.transfer?
      end
      fields
    end

    def entry_attributes(changes)
      transaction_changes = changes.slice(:category_id, :merchant_id)
      transaction_changes[:kind] = changes[:one_time] ? "one_time" : "standard" if changes.key?(:one_time)

      attributes = changes.slice(*ENTRY_FIELDS)
      attributes[:entryable_attributes] = transaction_changes.merge(id: transaction.id) if transaction_changes.any?
      attributes
    end
end
