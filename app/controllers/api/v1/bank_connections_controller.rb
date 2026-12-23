class Api::V1::BankConnectionsController < Api::V1::BaseController
  include BankAuthorization

  ACCOUNT_TYPES = { "depository" => Depository, "credit_card" => CreditCard, "loan" => Loan }.freeze

  class InvalidKey < StandardError; end

  before_action :require_admin

  rescue_from(InvalidKey) { render_error :unprocessable_entity, t("api.errors.bank.invalid_key") }
  rescue_from Provider::EnableBanking::EnableBankingError do |error|
    Rails.logger.error "Enable Banking API error: #{error.message}"
    message = if error.message.include?("REDIRECT_URI_NOT_ALLOWED")
      t("api.errors.bank.callback_not_allowed", url: enable_banking_callback_url)
    else
      t("api.errors.bank.not_connected", message: error.message)
    end
    render_error :unprocessable_entity, message
  end

  def index
    account_types = ACCOUNT_TYPES.map do |key, type|
      { id: key, name: type.display_name.singularize, subtypes: type::SUBTYPES.keys.map { |id| { id: id, name: type.long_subtype_label_for(id) } } }
    end

    render json: {
      callback_url: enable_banking_callback_url,
      countries: EnableBankingItem::COUNTRIES.map { |label, value| { value: value, label: label } },
      sync_intervals: SyncSchedule::INTERVALS,
      account_types: account_types,
      connections: connections.ordered.includes(:sync_schedule, enable_banking_accounts: :account).map { |item| connection_json(item) }
    }
  end

  def create
    item = connections.create!(name: "Enable Banking Connection", country_code: country_param, application_id: required_text(:application_id), client_certificate: key_param)
    render json: connection_json(item), status: :created
  end

  def update
    credentials = {}
    credentials[:country_code] = country_param if params.key?(:country)
    credentials[:application_id] = required_text(:application_id) if params.key?(:application_id)
    credentials[:client_certificate] = key_param if params.key?(:private_key)
    raise InvalidParam, :body if credentials.empty? && !params.key?(:sync_interval_minutes)
    return render_error(:unprocessable_entity, t("api.errors.bank.credentials_in_use")) if credentials.any? && connection.session_id.present?

    EnableBankingItem.transaction do
      connection.update!(credentials)
      save_schedule if params.key?(:sync_interval_minutes)
    end
    render json: connection_json(connection.reload)
  end

  # The accounts stay, with their transactions, but no longer sync.
  def destroy
    connection.unlink_all!
    connection.revoke_session
    connection.destroy_later
    head :no_content
  end

  def banks
    response = connection.enable_banking_provider.get_aspsps(country: country_param)
    banks = Array(response[:aspsps] || response["aspsps"]).map(&:with_indifferent_access)

    render json: {
      banks: banks.sort_by { |bank| [ bank[:beta] ? 1 : 0, bank[:name].to_s.downcase ] }
        .map { |bank| { name: bank[:name], bic: bank[:bic].presence, logo_url: bank[:logo].presence, beta: !!bank[:beta] } }
    }
  end

  # Without a bank it renews access to the one already connected. With one it
  # connects that bank, on this connection if it has none yet and otherwise on
  # a new one with the same credentials.
  def authorize
    url = params.key?(:bank) ? connect_bank : renew_access
    return if performed?
    return render_error(:unprocessable_entity, t("api.errors.bank.not_connected", message: "")) unless trusted_provider_url?(url, TRUSTED_ENABLE_BANKING_HOSTS)

    render json: { url: url }
  end

  # All or nothing: each account becomes a new one here, is linked to one that
  # exists, or is left out of the sync.
  def set_up_accounts
    choices = requested_choices
    linked = choices.any? { |choice| choice[:action] != "ignore" }

    error = nil
    EnableBankingItem.transaction do
      connection.update!(sync_start_date: date_param(:sync_start_date)) if params.key?(:sync_start_date)
      error = choices.lazy.filter_map { |choice| set_up(choice) }.first
      raise ActiveRecord::Rollback if error
      connection.update!(pending_account_setup: false)
    end
    return render_error(:unprocessable_entity, error) if error

    connection.sync_later if linked
    render json: connection_json(connections.find(connection.id))
  end

  private
    def connections
      Current.family.enable_banking_items.active
    end

    def connection
      @connection ||= connections.find(params[:id])
    end

    def required_text(name)
      text_param(name).strip.presence || raise(InvalidParam, name)
    end

    def country_param
      raise InvalidParam, :country unless params[:country].in?(EnableBankingItem::COUNTRY_CODES)
      params[:country]
    end

    def key_param
      key = required_text(:private_key)
      # The empty password keeps OpenSSL from asking for one in the terminal.
      raise InvalidKey unless OpenSSL::PKey::RSA.new(key, "").private?
      key
    rescue OpenSSL::PKey::PKeyError
      raise InvalidKey
    end

    def save_schedule
      minutes = params[:sync_interval_minutes]
      raise InvalidParam, :sync_interval_minutes unless minutes.nil? || minutes.in?(SyncSchedule::INTERVALS)

      minutes ? SyncSchedule.assign(connection, minutes) : connection.sync_schedule&.destroy!
    end

    def connect_bank
      start_bank_authorization(
        connection.tap { |item| item.update!(country_code: country_param) if item.session_id.blank? },
        aspsp_name: required_text(:bank),
        country_code: country_param,
        psu_type: "personal",
        new_connection: connection.session_id.present?,
        state_prefix: NEW_FRONTEND_STATE_PREFIX
      )
    end

    def renew_access
      return render_error(:unprocessable_entity, t("api.errors.bank.no_bank")) if connection.aspsp_name.blank?

      restart_bank_authorization(connection, state_prefix: NEW_FRONTEND_STATE_PREFIX)
    end

    def requested_choices
      choices = params[:accounts]
      raise InvalidParam, :accounts unless choices.is_a?(Array) && choices.any? && choices.all?(ActionController::Parameters)
      raise InvalidParam, :accounts if choices.pluck(:id).uniq.size != choices.size

      choices.each do |choice|
        type = ACCOUNT_TYPES[choice[:type]]
        valid = case choice[:action]
        when "create" then type && (choice[:subtype].nil? || type::SUBTYPES.key?(choice[:subtype]))
        when "link" then choice[:account_id].is_a?(String)
        when "ignore" then true
        end
        raise InvalidParam, :accounts unless valid
      end
    end

    # Returns an error message, or nil when it worked.
    def set_up(choice)
      bank_account = connection.enable_banking_accounts.lock.find(choice[:id].to_s)
      return t("api.errors.bank.already_set_up") if bank_account.account_provider

      case choice[:action]
      when "ignore"
        bank_account.ignore!
        return
      when "create"
        type = ACCOUNT_TYPES.fetch(choice[:type])
        subtype = choice[:subtype] || ("credit_card" if type == CreditCard)
        account = Account.create_from_enable_banking_account(bank_account, type.name, subtype)
      when "link"
        account = Current.user.accessible_accounts.find(choice[:account_id])
        linkable = account.accountable_type.in?(Provider::EnableBankingAdapter.supported_account_types) && !account.linked? &&
          !account.pending_deletion? && AccountPolicy.new(Current.user, account).update?
        return t("api.errors.bank.not_linkable", name: account.name) unless linkable
      end

      AccountProvider.create!(account: account, provider: bank_account)
      nil
    end

    def connection_json(item)
      sync = item.latest_sync_record
      stats = sync&.sync_stats || {}

      {
        id: item.id,
        bank: item.aspsp_name,
        country: item.country_code,
        status: status(item),
        access_until: item.session_expires_at,
        syncing: item.syncing?,
        last_synced_at: item.last_synced_at,
        imported: stats["tx_imported"],
        problems: [ item.sync_error, *messages(stats["errors"]), *messages(stats["data_quality_details"]) ].compact_blank.uniq,
        rate_limited: (stats["rate_limited"] || stats["rate_limited_at"]).present?,
        sync_interval_minutes: item.sync_schedule&.interval_minutes,
        sync_start_date: item.sync_start_date,
        accounts: item.enable_banking_accounts.sort_by { |bank_account| bank_account.name.downcase }.map { |bank_account| bank_account_json(bank_account) }
      }
    end

    def status(item)
      return "not_connected" if item.session_id.blank?
      return "expired" if item.session_expired?

      item.requires_update? ? "needs_renewal" : "connected"
    end

    def messages(details)
      Array(details).filter_map { |detail| detail.is_a?(Hash) ? detail["message"] : detail.to_s }
    end

    def bank_account_json(bank_account)
      suggested_type = bank_account.suggested_account_type

      {
        id: bank_account.id,
        name: bank_account.name,
        iban_end: bank_account.iban&.last(4),
        balance: bank_account.current_balance && money(bank_account.current_balance),
        currency: bank_account.currency,
        ignored: bank_account.ignored?,
        account: bank_account.account&.slice(:id, :name),
        suggested_type: suggested_type&.underscore,
        suggested_subtype: bank_account.suggested_subtype
      }
    end
end
