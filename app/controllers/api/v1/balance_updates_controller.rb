# Balances set by hand on a date, plus the opening balance. On an account linked
# to a bank they come from the sync instead.
class Api::V1::BalanceUpdatesController < Api::V1::BaseController
  def index
    account = Current.user.accessible_accounts.find(params[:account_id])
    pagy, entries = pagy(
      balance_updates(account.entries).reverse_chronological.includes(:entryable),
      page: positive_integer_param(:page, default: 1),
      limit: per_page
    )

    render json: { balance_updates: entries.map { |entry| balance_update_json(entry) }, pagination: pagination_json(pagy) }
  end

  # A balance already set on that date is replaced.
  def create
    account = Current.user.accessible_accounts.find(params[:account_id])
    return unless may_edit?(account)
    return render_error(:unprocessable_entity, t("api.errors.synced_account")) if account.linked?

    date = past_date
    result = account.create_reconciliation(balance: amount_param(:amount), date: date)
    return render_error(:unprocessable_entity, result.error_message) unless result.success?

    render json: { balance_update: balance_update_json(account.entries.valuations.find_by!(date: date)) }, status: :created
  end

  def update
    return unless may_edit?(entry.account)

    date = params.key?(:date) ? past_date : entry.date
    amount = params.key?(:amount) ? amount_param(:amount) : entry.amount
    notes = text_param(:notes).presence if params.key?(:notes)

    if date != entry.date || amount != entry.amount
      result = entry.account.update_reconciliation(entry, balance: amount, date: date)
      return render_error(:unprocessable_entity, result.error_message) unless result.success?
    end
    entry.update!(notes: notes) if params.key?(:notes)

    render json: { balance_update: balance_update_json(entry) }
  end

  def destroy
    return unless may_edit?(entry.account)
    return render_error(:unprocessable_entity, t("api.errors.opening_balance")) if entry.entryable.opening_anchor?

    entry.destroy!
    entry.sync_account_later
    head :no_content
  end

  private
    # The current anchor is the sync's own record of today's balance.
    def balance_updates(entries)
      entries.where(entryable_type: "Valuation", entryable_id: Valuation.where.not(kind: :current_anchor).select(:id))
    end

    def entry
      @entry ||= balance_updates(Current.accessible_entries).find(params[:id])
    end

    def may_edit?(account)
      return true if AccountPolicy.new(Current.user, account).update?

      render_error(:forbidden, t("accounts.not_authorized"))
      false
    end

    def past_date
      date = date_param(:date) || raise(InvalidParam, :date)
      raise InvalidParam, :date if date > Date.current
      date
    end

    def balance_update_json(entry)
      {
        id: entry.id,
        date: entry.date,
        amount: money(entry.amount),
        currency: entry.currency,
        notes: entry.notes.to_s,
        opening: entry.entryable.opening_anchor?
      }
    end
end
