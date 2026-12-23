class Api::V1::FamilyController < Api::V1::BaseController
  include RegionsHelper

  ADMIN_FIELDS = %i[name default_account_sharing auto_generate_transaction_names].freeze

  before_action :require_member, only: :update
  before_action :require_admin, only: %i[destroy_member create_invitation destroy_invitation clear_cache]

  def show
    render json: family_json
  end

  def update
    return render_forbidden if ADMIN_FIELDS.any? { |field| params.key?(field) } && !Current.user.admin?

    Current.family.update!(requested_changes)
    render json: family_json
  end

  def destroy_member
    member = Current.family.users.find(params[:id])
    return refuse_removal("cannot_remove_self") if member == Current.user
    return refuse_removal("member_owns_other_family_data") if member.owned_accounts.where.not(family_id: Current.family.id).exists?
    return render_error(:unprocessable_entity, member.errors.full_messages.to_sentence) unless member.purge

    Current.family.invitations.find_by(email: member.email)&.destroy
    head :no_content
  end

  # Says the same for an email that already has an account, so nobody can find
  # out which ones do.
  def create_invitation
    invitation = Current.family.invitations.create!(email: text_param(:email), role: text_param(:role), inviter: Current.user)
    InvitationMailer.invite_email(invitation).deliver_later if invitations_emailed?
    render json: invitation_json(invitation), status: :created
  rescue ActiveRecord::RecordNotUnique
    render_error :unprocessable_entity, t("invitations.create.failure")
  end

  def destroy_invitation
    Current.family.invitations.find(params[:id]).destroy!
    head :no_content
  end

  # Fetches exchange rates again and works out every balance from the start.
  def clear_cache
    DataCacheClearJob.perform_later(Current.family)
    head :accepted
  end

  private
    def require_admin
      render_forbidden unless Current.user.admin?
    end

    def render_forbidden
      render_error :forbidden, t("shared.require_admin")
    end

    def refuse_removal(reason)
      render_error :unprocessable_entity, t("settings.profiles.destroy.#{reason}")
    end

    def requested_changes
      changes = {}
      %i[name default_account_sharing timezone].each { |field| changes[field] = text_param(field) if params.key?(field) }
      changes[:auto_generate_transaction_names] = boolean_param(:auto_generate_transaction_names) if params.key?(:auto_generate_transaction_names)
      changes[:month_start_day] = month_start_day_param if params.key?(:month_start_day)
      changes[:country] = country_param if params.key?(:country)
      changes
    end

    def month_start_day_param
      raise InvalidParam, :month_start_day unless params[:month_start_day].in?(1..28)
      params[:month_start_day]
    end

    def country_param
      raise InvalidParam, :country unless country_options.map(&:last).include?(params[:country])
      params[:country]
    end

    def invitations_emailed?
      Invitation.emailable?(self_hosted: self_hosted?)
    end

    def family_json
      family = Current.family
      {
        **family.slice(:id, :name, :currency, :country, :timezone, :month_start_day, :default_account_sharing, :auto_generate_transaction_names).symbolize_keys,
        timezones: timezone_options(family.timezone).map { |label, value| { value:, label: } },
        countries: country_options.map { |label, value| { value:, label: } },
        members: family.users.where(active: true).order(:created_at).with_attached_profile_image.map { |member| member_json(member) },
        invitations: family.invitations.pending.order(:created_at).map { |invitation| invitation_json(invitation) },
        invitations_emailed: invitations_emailed?
      }
    end

    def member_json(member)
      { id: member.id, name: member.display_name, email: member.email, role: member.role, picture_url: picture_url(member) }
    end

    # The link lets anyone who has it join, so only admins get it.
    def invitation_json(invitation)
      {
        **invitation.slice(:id, :email, :role, :expires_at).symbolize_keys,
        url: (accept_invitation_url(invitation.token) if self_hosted? && Current.user.admin?)
      }
    end
end
