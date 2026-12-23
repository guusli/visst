# What one user may do about a transaction being one side of a transfer:
# confirm a suggested match, pick the other side, or undo it.
class Transaction::TransferLink
  # The message is a key under api.errors.transfer.
  Refused = Class.new(StandardError)

  delegate :transfer, to: :transaction

  def initialize(entry, user)
    @entry = entry
    @user = user
  end

  # The other side, or nil when the user can't see its account.
  def other_entry
    return unless transfer

    other = transfer.inflow_transaction_id == transaction.id ? transfer.outflow_transaction : transfer.inflow_transaction
    other.entry if other.entry.account.shared_with?(user)
  end

  def linkable?
    transfer.nil? && !entry.split_child? && !entry.split_parent? && writable?(entry.account)
  end

  # Not matched, but some other transaction looks like the other side.
  def hinted?
    linkable? && entry.account.family.transaction_ids_with_transfer_candidates([ transaction ], user:).any?
  end

  def confirmable?
    transfer.present? && transfer.pending? && other_entry.present? && [ entry, other_entry ].all? { |side| writable?(side.account) }
  end

  # One side is enough, so a match with an account that isn't shared with the
  # user can be undone. Fees are deleted along with it, so those must be theirs.
  def unlinkable?
    return false unless transfer

    [ transfer.from_account, transfer.to_account ].any? { |account| writable?(account) } && fee_accounts.all? { |account| writable?(account) }
  end

  # Entries that could be the other side, likeliest first.
  def candidates
    return [] unless linkable?

    ids = transaction.transfer_match_candidates.map do |match|
      entry.amount.negative? ? match.outflow_transaction_id : match.inflow_transaction_id
    end
    entries = Entry.where(entryable_type: "Transaction", entryable_id: ids, account_id: target_accounts.select(:id)).index_by(&:entryable_id)
    ids.filter_map { |id| entries[id] }
  end

  # Confirms the suggested match, or links the two.
  def link!(other_id)
    if transfer
      raise Refused, "not_possible" unless confirmable? && other_entry.id == other_id
      confirm!(transfer)
    else
      other = candidates.find { |candidate| candidate.id == other_id }
      raise Refused, "not_possible" unless other
      confirm!(build_transfer(other.transaction))
    end
  end

  # For a side that no bank reports: adds it to the account.
  def link_to_account!(account_id)
    raise Refused, "not_possible" unless linkable?

    account = target_accounts.find(account_id)
    to_account = entry.amount.negative? ? entry.account : account
    confirm!(build_transfer(Transaction.new(
      entry: account.entries.build(
        amount: -entry.amount,
        currency: entry.currency,
        date: entry.date,
        name: "Transfer to #{to_account.name}",
        user_modified: true
      )
    )))
  end

  # Remembered as a rejection, so the two aren't matched again by themselves.
  def unlink!
    return entry.account.family.dismiss_transfer_hint!(transaction, user:) if hinted?
    raise Refused, "not_linked" unless transfer

    synced_accounts = fee_accounts
    transfer.with_lock { transfer.reject! }
    synced_accounts.each(&:sync_later)
  end

  # Where the other side can be added when no bank reports it.
  def target_accounts
    entry.account.family.accounts.writable_by(user).visible.where.not(id: entry.account_id)
  end

  private
    attr_reader :entry, :user

    delegate :transaction, to: :entry

    def writable?(account)
      AccountPolicy.new(user, account).update?
    end

    def fee_accounts
      Account.where(id: transfer.fee_transactions.joins(:entry).select("entries.account_id")).to_a
    end

    def build_transfer(other)
      inflow, outflow = entry.amount.negative? ? [ transaction, other ] : [ other, transaction ]
      Transfer.new(inflow_transaction: inflow, outflow_transaction: outflow, status: "confirmed")
    end

    def confirm!(transfer)
      Transfer.transaction do
        transfer.save!
        transfer.confirm!
      end
      transfer.sync_account_later
    end
end
