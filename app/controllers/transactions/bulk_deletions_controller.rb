class Transactions::BulkDeletionsController < ApplicationController
  def create
    count = Transaction::BulkEdit.new(Current.user, bulk_delete_params[:entry_ids]).destroy!

    redirect_back_or_to transactions_url, notice: "#{count} transaction#{count == 1 ? "" : "s"} deleted"
  end

  private
    def bulk_delete_params
      params.require(:bulk_delete).permit(entry_ids: [])
    end
end
