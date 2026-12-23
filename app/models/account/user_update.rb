# Saves what a user changed on an account, balance included, as one unit: a
# balance writes a valuation and the account's cached balance, so an attribute
# that fails to validate must undo both.
class Account::UserUpdate
  attr_reader :error

  def initialize(account)
    @account = account
  end

  def save(attributes, balance: nil)
    @error = nil

    Account.transaction(requires_new: true) do
      if balance && balance != account.balance
        result = account.set_current_balance(balance)
        unless result.success?
          # Kept on the record so a form can show them again.
          account.assign_attributes(attributes)
          @error = result.error
          raise ActiveRecord::Rollback
        end
      end

      # Update remaining account attributes. Note: currency is intentionally allowed
      # here so all account types (depositories, credit cards, loans, etc.) can
      # have their currency changed via this shared update path.
      # One save: lock_saved_attributes! below locks what this save changed,
      # and a second save would leave it nothing to lock.
      account.assign_attributes(attributes)
      # Saving the accountable touches the account through another instance
      # of it, and Rails runs after_commit only on the last instance saved in
      # the transaction: the logo upload and the domain's logo fetch would
      # run on that copy and do nothing. Hold those touches back and touch
      # this instance instead.
      unless Account.no_touching { account.save }
        @error = account.errors.full_messages.join(", ")
        raise ActiveRecord::Rollback
      end

      # Inside the transaction: the locks are saved with
      # `update!`, and a raise there after the commit left the balance and the
      # attributes above in place behind a failed request.
      Account.no_touching { account.lock_saved_attributes! }
      account.touch

      true
    rescue ActiveRecord::RecordInvalid => e
      @error = e.record.errors.full_messages.join(", ").presence || e.message
      raise ActiveRecord::Rollback
    end
  end

  private
    attr_reader :account
end
