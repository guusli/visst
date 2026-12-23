module AccountableResource
  extend ActiveSupport::Concern

  included do
    include Periodable, StreamExtensions

    before_action :set_manageable_account, only: [ :edit, :update ]
  end

  class_methods do
    def permitted_accountable_attributes(*attrs)
      @permitted_accountable_attributes = attrs if attrs.any?
      @permitted_accountable_attributes ||= [ :id ]
    end
  end

  def edit
  end

  def update
    # Assigning a balance can fail before the normal update path assigns the
    # other submitted fields. Keep them available for the 422 form without
    # persisting them.
    update_params = account_params.except(:return_to, :balance)
    # An uploaded logo is meant to be seen, so it takes over from Brandfetch.
    update_params[:logo_selection] = "automatic" if account_params[:logo].present?
    @account.logo_chosen = logo_chosen?

    account_update = Account::UserUpdate.new(@account)

    unless account_update.save(update_params, balance: account_params[:balance].presence&.to_d)
      @error_message = account_update.error
      render :edit, status: :unprocessable_entity
      return
    end

    apply_logo_choice
    @account_updated = true

    notice = t("accounts.update.success", type: accountable_type.name.underscore.humanize)
    respond_to do |format|
      format.html { redirect_back_or_to account_path(@account), notice: notice }
      # The form submitted through Turbo from the modal: return to the page it
      # was opened on with a "replace" visit, which Turbo turns into a
      # morphing refresh of the same page, keeping its scroll position.
      format.turbo_stream do
        flash[:notice] = notice
        render turbo_stream: turbo_stream.action(:redirect, url_from(request.referer) || account_path(@account))
      end
    end
  end

  private
    # Whether `update` saved the account, for controllers that save more after it.
    def account_updated?
      @account_updated.present?
    end

    def logo_choice
      params.dig(:account, :logo_choice).presence
    end

    # An icon picked or uploaded in the form wins over the automatic fetch
    # that a new domain would otherwise queue.
    def logo_chosen?
      logo_choice.present? || account_params[:logo].present?
    end

    # The icon picked in the form downloads only on save, after the account
    # committed, and an upload in the same submit wins over it.
    def apply_logo_choice
      return unless logo_choice && account_params[:logo].blank?
      return if @account.choose_logo(logo_choice)

      flash[:alert] = t("accounts.update.logo_not_applied")
      # The choice held back the automatic fetch; with it gone, that fetch
      # replaces or drops an automatic icon left from an earlier domain.
      AccountLogoFetchJob.perform_paced(@account)
    end

    def accountable_type
      controller_name.classify.constantize
    end

    def set_manageable_account
      @account = Current.user.accessible_accounts.find(params[:id])
      require_account_permission!(@account)
    end

    def account_params
      params.require(:account).permit(
        :name, :balance, :subtype, :currency, :accountable_type, :return_to,
        :institution_name, :institution_domain, :notes, :exclude_from_reports,
        :logo,
        accountable_attributes: self.class.permitted_accountable_attributes
      )
    end
end
