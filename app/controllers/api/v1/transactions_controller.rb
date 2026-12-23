class Api::V1::TransactionsController < Api::V1::BaseController
  include Api::V1::TransactionJson

  def index
    search = Transaction::Search.new(Current.family, filters: filters, accessible_account_ids: accessible_account_ids)
    pagy, transactions = pagy(
      search.transactions_scope.merge(Entry.reverse_chronological).includes(INCLUDES),
      page: positive_integer_param(:page, default: 1),
      limit: per_page
    )

    hinted_ids = Current.family.transaction_ids_with_transfer_candidates(transactions, user: Current.user)

    render json: {
      transactions: transactions.map { |transaction| transaction_json(transaction) },
      transfer_hints: transactions.select { |transaction| hinted_ids.include?(transaction.id) }.map { |transaction| transaction.entry.id },
      pagination: pagination_json(pagy)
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
    render_details
  end

  def destroy
    return render_error(:forbidden, t("accounts.not_authorized")) unless user_edit.deletable?

    entry.destroy!
    entry.sync_account_later
    head :no_content
  end

  def unlock
    return render_error(:forbidden, t("accounts.not_authorized")) unless account_policy.update?

    entry.unlock_for_sync!
    render_details
  end

  # Splits the transaction, or replaces the parts it has. The id may be a part's.
  def split
    change_split { |split| split.save!(requested_parts) }
  end

  def unsplit
    change_split(&:remove!)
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

    def change_split
      split = Transaction::Split.new(entry)
      return render_error(:forbidden, t("accounts.not_authorized")) unless AccountPolicy.new(Current.user, entry.account).update?

      yield split
      render_details(split.entry.id)
    rescue Transaction::Split::Refused => e
      render_error :unprocessable_entity, t("api.errors.split.#{e.message}")
    end

    def requested_parts
      parts = params[:parts]
      valid = parts.is_a?(Array) && parts.size.between?(Transaction::Split::MIN_PARTS, Transaction::Split::MAX_PARTS) &&
        parts.all?(ActionController::Parameters)
      raise InvalidParam, :parts unless valid

      parts.map do |part|
        amount = amount_param(:amount, part)
        raise InvalidParam, :amount if amount.zero?

        {
          id: part[:id].presence&.to_s,
          name: text_param(:name, part).strip.presence || raise(InvalidParam, :name),
          amount: amount,
          category_id: category_id_param(part)
        }
      end
    end

    def category_id_param(values)
      return if values[:category_id].nil?

      Current.family.categories.find_by(id: values[:category_id].to_s)&.id || raise(InvalidParam, :category_id)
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
      when :category_id then category_id_param(params)
      when :merchant_id then value && (Current.family.available_merchants_for(Current.user).find_by(id: value.to_s)&.id || raise(InvalidParam, field))
      when :date then date_param(field) || raise(InvalidParam, field)
      when :excluded, :one_time then boolean_param(field)
      when :amount then amount_param(field)
      when :name then text_param(field).presence || raise(InvalidParam, field)
      when :notes then text_param(field)
      end
    end

    def requested_tag_ids(name)
      ids = list_param(name)
      raise InvalidParam, name unless Current.family.tags.where(id: ids).count == ids.size
      ids
    end
end
