# Who else sees an account. Only its owner may ask or decide.
class Api::V1::AccountSharingsController < Api::V1::BaseController
  before_action :require_owner

  def show
    render json: sharing_json
  end

  # Changes one member at a time; a null permission stops sharing with them.
  def update
    member = members.find_by(id: params[:user_id].to_s)
    return render_error(:unprocessable_entity, t("api.errors.not_shareable")) unless member

    raise InvalidParam, :permission unless params.key?(:permission) && params[:permission].in?([ nil, *AccountShare::PERMISSIONS ])

    share = account.account_shares.find_or_initialize_by(user: member)
    if params[:permission]
      share.update!(permission: params[:permission])
    else
      share.destroy!
    end

    render json: sharing_json
  end

  private
    def account
      @account ||= Current.user.accessible_accounts.find(params[:account_id])
    end

    def require_owner
      render_error(:forbidden, t("accounts.not_authorized")) unless AccountPolicy.new(Current.user, account).manage_sharing?
    end

    def members
      Current.family.users.where.not(id: account.owner_id).where(active: true)
    end

    def sharing_json
      permissions = account.account_shares.pluck(:user_id, :permission).to_h

      { members: members.order(:created_at, :id).map { |member| { id: member.id, name: member.display_name, permission: permissions[member.id] } } }
    end
end
