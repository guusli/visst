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

  def show
    render json: details_json
  end

  def update
    return render_error(:forbidden, t("accounts.not_authorized")) unless AccountPolicy.new(Current.user, entry.account).annotate?

    changes = requested_changes(%i[name date amount notes excluded one_time category_id merchant_id])
    tag_changes = { add_tag_ids: requested_tag_ids(:add_tag_ids), remove_tag_ids: requested_tag_ids(:remove_tag_ids) }
    fields = changes.keys
    fields << :tag_ids if tag_changes.values.any?(&:any?)
    raise InvalidParam, :body if fields.empty?

    locked = fields - user_edit.editable_fields
    return render_error(:unprocessable_entity, t("api.errors.not_editable", fields: locked.to_sentence)) if locked.any?

    user_edit.save!(changes, **tag_changes)
    @entry = nil
    @user_edit = nil
    render json: details_json
  end

  def destroy
    return render_error(:forbidden, t("accounts.not_authorized")) unless user_edit.deletable?

    entry.destroy!
    entry.sync_account_later
    head :no_content
  end

  def bulk_update
    changes = requested_changes(%i[name date notes category_id merchant_id])
    changes[:tag_ids] = requested_tag_ids(:tag_ids) if params.key?(:tag_ids)
    raise InvalidParam, :body if changes.empty?
    # Entry.bulk_update! reads an empty value as "leave as it is".
    empty = changes.except(:tag_ids).find { |_field, value| value.blank? }
    raise InvalidParam, empty.first if empty

    render json: { count: bulk_edit.update!(changes) }
  end

  def bulk_delete
    render json: { count: bulk_edit.destroy! }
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

    def entry
      @entry ||= Current.accessible_entries.transactions.find(params[:id])
    end

    def user_edit
      @user_edit ||= Transaction::UserEdit.new(entry, Current.user)
    end

    def bulk_edit
      ids = list_param(:transaction_ids)
      raise InvalidParam, :transaction_ids unless ids.size.between?(1, User::TRANSACTIONS_PER_PAGE_OPTIONS.max)

      Transaction::BulkEdit.new(Current.user, Current.accessible_entries.transactions.where(id: ids).pluck(:id))
    end

    # The fields present in the body, checked and cast.
    def requested_changes(fields)
      fields.select { |field| params.key?(field) }.index_with { |field| change_param(field) }
    end

    def change_param(field)
      value = params[field]

      case field
      when :category_id then value && (Current.family.categories.find_by(id: value.to_s)&.id || raise(InvalidParam, field))
      when :merchant_id then value && (Current.family.available_merchants_for(Current.user).find_by(id: value.to_s)&.id || raise(InvalidParam, field))
      when :date then date_param(field) || raise(InvalidParam, field)
      when :excluded, :one_time then value.in?([ true, false ]) ? value : raise(InvalidParam, field)
      when :amount then value.to_s.match?(/\A-?\d{1,15}(\.\d{1,4})?\z/) ? value.to_d : raise(InvalidParam, field)
      when :name then value.is_a?(String) && value.present? ? value : raise(InvalidParam, field)
      when :notes then value.is_a?(String) ? value : raise(InvalidParam, field)
      end
    end

    def requested_tag_ids(name)
      ids = list_param(name)
      raise InvalidParam, name unless Current.family.tags.where(id: ids).count == ids.size
      ids
    end

    def details_json
      transaction = entry.transaction

      {
        transaction: transaction_json(transaction),
        details: {
          notes: entry.notes.to_s,
          one_time: transaction.one_time?,
          tags: transaction.tags.sort_by(&:name).map { |tag| tag_json(tag) },
          editable_fields: user_edit.editable_fields,
          can_delete: user_edit.deletable?
        }
      }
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

    def accessible_account_ids
      @accessible_account_ids ||= Current.user.accessible_accounts.pluck(:id)
    end

    def annotatable_account_ids
      @annotatable_account_ids ||= Current.family.accounts.annotatable_by(Current.user).pluck(:id).to_set
    end
end
