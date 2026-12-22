class CreditCardsController < ApplicationController
  include AccountableResource

  permitted_accountable_attributes(
    :id,
    :available_credit,
    :credit_limit,
    :minimum_payment,
    :minimum_payment_percent,
    :minimum_payment_floor,
    :apr,
    :intro_apr_expires_on,
    :after_intro_apr,
    :annual_fee,
    :expiration_date,
    :statement_close_day,
    :due_day,
    :due_days_after_close,
    :day_count_convention
  )

  def update
    # The update saves more than once (locks), which clears saved_changes, so
    # compare the limit before and after instead.
    @available_credit_before = @account.accountable&.available_credit
    super
    # Only apply provider settings once the account update succeeded; a failed
    # update renders :edit and must not persist the flag.
    if account_updated?
      update_enable_banking_settings
    end
  end

  private
    def update_enable_banking_settings
      eb_params = params.permit(account: { enable_banking: [ :treat_balance_as_available_credit ] })
        .dig(:account, :enable_banking)
      return if eb_params.blank?

      update_provider_setting(
        provider_type: "EnableBankingAccount",
        attribute: :treat_balance_as_available_credit,
        value: ActiveModel::Type::Boolean.new.cast(eb_params[:treat_balance_as_available_credit])
      ) do |provider_account|
        # Re-sync so the balance is reinterpreted right away instead of on the next scheduled sync
        provider_account.enable_banking_item.sync_later
      end
    end

    def update_provider_setting(provider_type:, attribute:, value:)
      provider_account = @account.provider_account_for(provider_type)
      return unless provider_account.present?

      provider_account.update!(attribute => value)
      yield provider_account if provider_account.saved_change_to_attribute?(attribute)
    end
end
