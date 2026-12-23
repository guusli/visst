class Api::V1::AccountsController < Api::V1::BaseController
  TEXT_FIELDS = %i[name subtype institution_name institution_domain notes].freeze

  def index
    accounts = Current.user.accessible_accounts
    accounts = params[:include_inactive] == "true" ? accounts.where.not(status: :pending_deletion) : accounts.visible

    render json: { accounts: accounts.includes(:accountable, account_providers: :provider).alphabetically.map { |account| account_json(account) } }
  end

  def show
    render json: details_json
  end

  # Whether a shared account counts in someone's own totals is their choice;
  # everything else needs the right to edit the account.
  def update
    share = account.account_shares.find_by(user: Current.user) if params.key?(:include_in_finances)
    changes = requested_changes
    raise InvalidParam, :body if changes.empty? && share.nil?
    return render_error(:forbidden, t("accounts.not_authorized")) if changes.any? && !policy.update?
    return render_error(:unprocessable_entity, t("api.errors.synced_account")) if changes.key?(:balance) && account.linked?

    error = nil
    Account.transaction do
      share&.update!(include_in_finances: boolean_param(:include_in_finances))
      error = save_changes(changes) if changes.any?
      raise ActiveRecord::Rollback if error
    end
    return render_error(:unprocessable_entity, error) if error

    # The balances of every day before today follow from the new one.
    account.sync_later if changes.key?(:balance)
    render json: details_json
  end

  def destroy
    return render_error(:forbidden, t("accounts.not_authorized")) unless policy.destroy?
    return render_error(:unprocessable_entity, t("api.errors.unlink_first")) if account.linked?
    return render_error(:unprocessable_entity, t("api.errors.not_deleted")) if account.destroy_later == false

    head :no_content
  end

  # The bank account stays on its connection, where it can be linked again.
  def unlink
    return render_error(:forbidden, t("accounts.not_authorized")) unless policy.update?
    return render_error(:unprocessable_entity, t("api.errors.not_linked")) unless account.linked?

    Account.transaction { account.account_providers.each(&:destroy!) }
    account.reload
    render json: details_json
  end

  def balances
    period = requested_period
    series = account.balance_series(period: period)

    render json: {
      period: period_json(period),
      currency: account.currency,
      balances: series.as_json[:values].map { |point| { date: point[:date], balance: point[:value].amount.to_f } }
    }
  end

  private
    def account
      @account ||= Current.user.accessible_accounts.where.not(status: :pending_deletion).find(params[:id])
    end

    def policy
      AccountPolicy.new(Current.user, account)
    end

    def requested_changes
      changes = TEXT_FIELDS.select { |field| params.key?(field) }.index_with { |field| text_param(field).strip.presence }
      raise InvalidParam, :name if changes.key?(:name) && changes[:name].nil?
      raise InvalidParam, :subtype if changes[:subtype] && !account.accountable_class::SUBTYPES.key?(changes[:subtype])

      %i[active exclude_from_reports].each { |field| changes[field] = boolean_param(field) if params.key?(field) }
      changes[:balance] = amount_param(:balance) if params.key?(:balance)
      changes[:accountable_attributes] = { available_credit: available_credit_param } if params.key?(:available_credit)
      changes
    end

    def available_credit_param
      raise InvalidParam, :available_credit unless account.credit_card?
      return if params[:available_credit].nil?

      amount = amount_param(:available_credit)
      raise InvalidParam, :available_credit if amount.negative?
      amount
    end

    # Returns an error message, or nil when everything is saved.
    def save_changes(changes)
      account_update = Account::UserUpdate.new(account)
      saved = account_update.save(changes.except(:active, :balance), balance: changes[:balance])
      return account_update.error unless saved

      account.enable! if changes[:active] && account.disabled?
      account.disable! if changes[:active] == false && !account.disabled?
      nil
    end

    def account_json(account)
      {
        id: account.id,
        name: account.name,
        type: account.accountable_type.underscore,
        subtype: account.subtype,
        type_label: account.accountable_class.long_subtype_label_for(account.subtype) || account.accountable_class.display_name.singularize,
        classification: account.classification,
        balance: money(account.balance),
        currency: account.currency,
        institution_name: account.institution_name,
        active: !account.disabled?,
        linked: account.account_providers.any?
      }
    end

    def details_json
      share = account.account_shares.find_by(user: Current.user)
      connection = account.account_providers.first&.provider&.enable_banking_item

      {
        account: account_json(account),
        details: {
          institution_domain: account.institution_domain,
          notes: account.notes.to_s,
          exclude_from_reports: account.exclude_from_reports,
          subtypes: account.accountable_class::SUBTYPES.keys.map { |key| { id: key, name: account.accountable_class.long_subtype_label_for(key) } },
          available_credit: account.credit_card? && account.accountable.available_credit ? money(account.accountable.available_credit) : nil,
          syncing: account.syncing? || !!connection&.syncing?,
          bank: connection && { last_synced_at: connection.last_synced_at, needs_authorization: connection.needs_authorization? },
          can_edit: policy.update?,
          owned: policy.manage_sharing?,
          include_in_finances: share&.include_in_finances
        }
      }
    end
end
