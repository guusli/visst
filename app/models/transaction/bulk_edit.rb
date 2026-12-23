# One user's change to many transactions. Entries the user may not change are
# left out, so the returned count can be lower than the number of ids.
class Transaction::BulkEdit
  def initialize(user, entry_ids)
    @user = user
    @entry_ids = entry_ids
  end

  # Category, merchant and tag ids must already be resolved through the family.
  def update!(attributes)
    # Skip split parents from bulk update - update children instead
    selected = family.entries.joins(:account).merge(Account.annotatable_by(user))
                     .excluding_split_parents
                     .where(id: entry_ids)

    # Owners and full_control shares may change every field; read_write shares
    # may only annotate (notes, category, merchant, tags), as on a single entry.
    # Read-only and unshared accounts are left out entirely.
    rows = selected.pluck(:id, Account.writable_by_sql(user))
    full_ids = rows.select(&:last).map(&:first).uniq
    annotate_ids = rows.map(&:first).uniq - full_ids

    Entry.transaction do
      # The two groups below lock their rows in different orders. Lock the full
      # selection first, so requests with opposite permissions cannot deadlock.
      Entry.lock_for_bulk_update!(full_ids + annotate_ids)

      update_entries(full_ids, attributes) +
        update_entries(annotate_ids, attributes.slice(*AccountShare::ANNOTATE_ENTRY_ATTRIBUTES, *AccountShare::ANNOTATE_TRANSACTION_ATTRIBUTES))
    end
  end

  # Only owners and full_control shares may delete.
  def destroy!
    destroyed = family.entries
                      .where(account_id: family.accounts.writable_by(user).pluck(:id))
                      .where(parent_entry_id: nil)
                      .where(id: entry_ids)
                      .destroy_all
    destroyed.map(&:account).uniq.each(&:sync_later)
    destroyed.count
  end

  private
    attr_reader :user, :entry_ids

    delegate :family, to: :user

    def update_entries(ids, attributes)
      return 0 if ids.empty?

      family.entries.where(id: ids).includes(:entryable)
            .bulk_update!(attributes, update_tags: attributes.key?(:tag_ids))
    end
end
