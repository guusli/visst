class Api::V1::TransactionTransfersController < Api::V1::BaseController
  include Api::V1::TransactionJson

  rescue_from Transaction::TransferLink::Refused do |error|
    render_error :unprocessable_entity, t("api.errors.transfer.#{error.message}")
  end

  def index
    ids = transfer_link.candidates.map(&:entryable_id)
    transactions = Transaction.where(id: ids).includes(INCLUDES).index_by(&:id)

    render json: {
      transactions: ids.map { |id| transaction_json(transactions[id]) },
      accounts: transfer_link.linkable? ? transfer_link.target_accounts.alphabetically.map { |account| { id: account.id, name: account.name } } : []
    }
  end

  def create
    return render_error(:forbidden, t("accounts.not_authorized")) unless AccountPolicy.new(Current.user, entry.account).update?

    case [ params[:transaction_id], params[:account_id] ]
    in [ String => other_id, nil ] then transfer_link.link!(other_id)
    in [ nil, String => account_id ] then transfer_link.link_to_account!(account_id)
    else raise InvalidParam, :body
    end
    render_details
  end

  def destroy
    allowed = entry.transaction.transfer ? transfer_link.unlinkable? : AccountPolicy.new(Current.user, entry.account).update?
    return render_error(:forbidden, t("accounts.not_authorized")) unless allowed

    transfer_link.unlink!
    render_details
  end
end
