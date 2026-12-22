class Api::V1::AccountsController < Api::V1::BaseController
  def index
    render json: { accounts: Current.user.accessible_accounts.visible.alphabetically.map { |account| account_json(account) } }
  end

  private
    def account_json(account)
      {
        id: account.id,
        name: account.name,
        type: account.accountable_type.underscore,
        subtype: account.subtype,
        classification: account.classification,
        balance: money(account.balance),
        currency: account.currency,
        institution_name: account.institution_name
      }
    end
end
