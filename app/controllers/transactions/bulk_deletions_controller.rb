class Transactions::BulkDeletionsController < ApplicationController
  def create
    # Only allow deletion from accounts where user has owner or full_control permission
    entries = Current.family.entries
                .where(account_id: writable_accounts.pluck(:id))
                .where(parent_entry_id: nil)
                .where(id: bulk_delete_params[:entry_ids])
    destroyed = entries.destroy_all
    destroyed.map(&:account).uniq.each(&:sync_later)

    redirect_back_or_to transactions_url, notice: "#{destroyed.count} transaction#{destroyed.count == 1 ? "" : "s"} deleted"
  end

  private
    def bulk_delete_params
      params.require(:bulk_delete).permit(entry_ids: [])
    end

    def writable_accounts
      Current.family.accounts.writable_by(Current.user)
    end
end
