class Api::V1::TransactionsController < Api::V1::BaseController
  # What transaction_json reads, including both legs of a transfer.
  INCLUDES = [
    { entry: :account },
    :category,
    { merchant: { logo_attachment: :blob } },
    { transfer_as_outflow: { inflow_transaction: { entry: :account } } },
    { transfer_as_inflow: { inflow_transaction: { entry: :account }, outflow_transaction: [ :category, :entry ] } }
  ].freeze

  def index
    search = Transaction::Search.new(Current.family, filters: filters, accessible_account_ids: accessible_account_ids)
    pagy, transactions = pagy(
      search.transactions_scope.merge(Entry.reverse_chronological).includes(INCLUDES),
      page: positive_integer_param(:page, default: 1),
      limit: per_page
    )

    render json: {
      transactions: transactions.map { |transaction| transaction_json(transaction) },
      pagination: { page: pagy.page, per_page: pagy.limit, total_pages: pagy.pages, total_count: pagy.count }
    }
  end

  def update
    entry = Current.accessible_entries.transactions.find(params[:id])
    transaction = entry.transaction
    return render_error(:forbidden, t("accounts.not_authorized")) unless AccountPolicy.new(Current.user, entry.account).annotate?
    return render_error(:unprocessable_entity, t("api.errors.not_categorizable")) unless transaction.category_editable?

    entry.update!(entryable_attributes: { id: transaction.id, category_id: requested_category_id })
    transaction.record_category_usage!
    transaction.lock_saved_attributes!
    entry.lock_saved_attributes!

    render json: { transaction: transaction_json(transaction.reload) }
  end

  private
    def filters
      {
        start_date: date_param(:start_date),
        end_date: date_param(:end_date),
        search: search_param,
        account_ids: list_param(:account_ids),
        categories: category_filter,
        types: list_param(:types, allowed: %w[income expense transfer]),
        status: list_param(:status, allowed: %w[pending confirmed])
      }.compact_blank
    end

    def search_param
      raise InvalidParam, :search unless params[:search].nil? || params[:search].is_a?(String)
      params[:search]
    end

    # Search filters by name, which is unique within a family. An unknown id
    # is refused: dropping it would widen the result.
    def category_filter
      ids = list_param(:category_ids)
      real_ids = ids - [ Dashboard::UNCATEGORIZED_PARAM ]
      names = Current.family.categories.where(id: real_ids).pluck(:name)
      raise InvalidParam, :category_ids unless names.size == real_ids.size

      names << Category::UNCATEGORIZED_FILTER_VALUE if real_ids.size < ids.size
      names
    end

    def per_page
      limit = positive_integer_param(:per_page, default: 50)
      raise InvalidParam, :per_page unless limit.in?(User::TRANSACTIONS_PER_PAGE_OPTIONS)
      limit
    end

    def positive_integer_param(name, default:)
      return default if params[name].blank?

      value = Integer(params[name], 10, exception: false) if params[name].is_a?(String)
      raise InvalidParam, name unless value&.positive?
      value
    end

    def requested_category_id
      raise InvalidParam, :category_id unless params.key?(:category_id)
      return if params[:category_id].nil?

      Current.family.categories.find_by(id: params[:category_id].to_s)&.id || raise(InvalidParam, :category_id)
    end

    def transaction_json(transaction)
      entry = transaction.entry
      category = shown_category(transaction)

      {
        id: entry.id,
        date: entry.date,
        name: entry.name,
        amount: money(entry.amount),
        currency: entry.currency,
        pending: transaction.pending?,
        excluded: entry.excluded,
        transfer: transaction.transfer?,
        account: entry.account.slice(:id, :name),
        category: category && category_json(category),
        merchant: merchant_json(transaction.merchant),
        can_categorize: transaction.category_editable? && annotatable_account_ids.include?(entry.account_id)
      }
    end

    def shown_category(transaction)
      outflow_category = helpers.transfer_outflow_category(transaction, accessible_account_ids: accessible_account_ids)
      category = outflow_category || transaction.category
      category if category&.persisted?
    end

    def merchant_json(merchant)
      merchant && {
        id: merchant.id,
        name: merchant.name,
        logo_url: Setting.transform_brand_fetch_url(merchant.logo_url.presence)
      }
    end

    def accessible_account_ids
      @accessible_account_ids ||= Current.user.accessible_accounts.pluck(:id)
    end

    def annotatable_account_ids
      @annotatable_account_ids ||= Current.family.accounts.annotatable_by(Current.user).pluck(:id).to_set
    end
end
