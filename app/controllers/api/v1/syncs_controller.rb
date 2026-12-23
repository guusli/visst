# The sync of the whole family, one bank connection or one account.
class Api::V1::SyncsController < Api::V1::BaseController
  include AutoSync

  skip_before_action :sync_family, except: :show
  before_action :require_admin, if: -> { params[:bank_connection_id] }

  def show
    render_sync
  end

  def create
    syncables.each { |syncable| syncable.sync_later unless syncable.syncing? }
    render_sync
  end

  # Stops after the step it's on. What was already fetched stays.
  def destroy
    syncables.each { |syncable| syncable.syncs.visible.each(&:request_cancel!) }
    render_sync
  end

  private
    # A linked account syncs with everything else on its connection.
    def syncables
      @syncables ||= if params[:bank_connection_id]
        [ Current.family.enable_banking_items.active.find(params[:bank_connection_id]) ]
      elsif params[:account_id]
        account = Current.user.accessible_accounts.find(params[:account_id])
        connections = account.account_providers.map { |link| link.provider.enable_banking_item }
        connections.presence || [ account ]
      else
        [ Current.family ]
      end
    end

    def render_sync
      render json: { syncing: syncables.any?(&:syncing?), last_synced_at: syncables.filter_map(&:last_synced_at).max }
    end
end
