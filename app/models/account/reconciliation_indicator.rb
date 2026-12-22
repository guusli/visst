# Whether every counted transaction of a manual account is reconciled. Linked
# accounts take their balance from the bank, so they show no indicator.
class Account::ReconciliationIndicator
  class << self
    def for_accounts(accounts)
      account_ids = Account.manual.where(id: accounts.map(&:id)).pluck(:id).to_set
      transactions = Entry.where(account_id: account_ids, entryable_type: "Transaction", excluded: false)
      totals = transactions.group(:account_id).count
      unreconciled = transactions.where.not(reconciled_status: "reconciled").group(:account_id).count

      accounts.to_h do |account|
        status = if totals[account.id].to_i.positive?
          unreconciled[account.id].to_i.zero? ? :matched : :needs_attention
        end

        [ account.id, status ]
      end
    end
  end
end
