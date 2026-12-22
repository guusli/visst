class AccountsController < ApplicationController
  include StreamExtensions
  include FilterClearable

  # Sparkline frames load lazily from the sidebar on every page and render no
  # layout: skip layout-only setup and never start an auto-sync from them.
  skip_before_action :sync_family, :restore_active_tabs, :detect_os, only: :sparkline
  before_action :set_account, only: %i[show activity_filters sparkline sync clear_filter]
  before_action :set_manageable_account, only: %i[logo_options toggle_active toggle_exclude_from_reports reconcile_all destroy unlink confirm_unlink select_provider]
  before_action :ensure_linked_account, only: %i[confirm_unlink unlink]
  include Periodable

  helper_method :visible_card_accounts, :accounts_index_empty?

  def index
    @accessible_account_ids = Current.user.accessible_accounts.pluck(:id)
    @manual_accounts = family.accounts
          .listable_manual
          .where(id: @accessible_account_ids)
          .with_attached_logo
          .includes(:accountable, :account_providers)
          .order(:name)
    @enable_banking_items = visible_provider_items(family.enable_banking_items.ordered.with_attached_logo)

    preload_latest_sync_metadata_for_index!

    build_sync_stats_maps

    # Prevent Turbo Drive from caching this page to ensure fresh account lists
    expires_now
    render layout: "settings"
  end

  def sync_all
    family.sync_later
    redirect_to accounts_path, notice: t("accounts.sync_all.syncing")
  end

  # The activity feed's Filter menu, loaded into its popover when it opens, so
  # the account page does not build the category, tag and merchant lists on
  # every view.
  def activity_filters
    @q = activity_search_params
    render layout: false if turbo_frame_request?
  end

  def show
    @breadcrumbs = [
      [ t("breadcrumbs.home"), root_path ],
      [ t("breadcrumbs.accounts"), accounts_path ],
      [ @account.name, nil ]
    ]
    @chart_view = params[:chart_view] || "balance"
    @tab = params[:tab]
    # One reference date for everything on the page that is date-sensitive:
    # the chart, its projection, the cards and the Schedule tab. Read
    # separately, a render crossing midnight shows a chart projecting from one
    # date beside a table shaded against another.
    @as_of = Date.current
    @accessible_account_ids = Current.user.accessible_accounts.pluck(:id).to_set
    @reconciliation_indicator = if Current.family.manual_reconciliation?
      Account::ReconciliationIndicator.for_accounts([ @account ])[@account.id]
    end
    @q = activity_search_params
    # The account and its provider links are preloaded once for every row: a
    # balance update's label depends on whether the account is linked.
    entries = @account.entries.excluding_split_parents.search(@q.except(:balance_updates), family).reverse_chronological
      .includes(:entryable, account: [ :account_providers ])
    entries = entries.excluding_balance_updates unless show_balance_updates?

    # Only for a response that will actually show the chart card. The payload
    # runs the schedule and the projection; a Turbo frame request for the
    # activity feed's `entries` frame (its pagination) renders the whole page
    # and keeps one frame, so building it there was a full simulation per page
    # turn for nothing.
    #
    # The chart and the Schedule tab's forecast card read the same projection,
    # so it is built once here and handed to both. The Extra repayments tab's
    # projection is built on the same date, and only when there is an extra
    # to model; the chart draws it beside the others.
    if @account.accountable.is_a?(Loan)
      @loan_projection = @account.loan.payoff_projection(as_of: @as_of)
      @extra_repayment = loan_extra_repayment
      if @extra_repayment.applied?
        @loan_extra_projection = @account.loan.payoff_projection(as_of: @as_of, extra: @extra_repayment.amount,
                                                                 extra_frequency: @extra_repayment.frequency)
      end
    end
    @chart_card_requested = chart_card_requested?
    @loan_chart = loan_payoff_chart(@account, as_of: @as_of, period: @period, projection: @loan_projection,
                                    extra_projection: @loan_extra_projection) if @chart_card_requested

    effective_default = if Current.user.preview_features_enabled? && Current.user.transactions_per_page.present?
      Current.user.transactions_per_page
    else
      stored_per_page_default
    end
    per_page = safe_per_page(effective_default)
    if params[:per_page].present?
      store_per_page!(per_page)
      if Current.user.preview_features_enabled? && per_page.to_s == params[:per_page].to_s && Current.user.transactions_per_page != per_page
        begin
          Current.user.update_transaction_preferences("transactions_per_page" => per_page)
        rescue ActiveRecord::ActiveRecordError => e
          Rails.logger.warn("Failed to persist transactions_per_page preference for user=#{Current.user.id}: #{e.class}: #{e.message}")
        end
      end
    end

    @pagy, @entries = pagy(
      entries,
      limit: per_page,
      params: request.query_parameters.except("tab").merge("tab" => "activity")
    )

    @compact_view = Current.user.preview_features_enabled? && Current.user.transactions_compact?
    @group_by_date = Current.user.transactions_group_by_date?

    # Preload transfer associations only for Transaction entries
    txn_entryables = @entries.filter_map { |e| e.entryable if e.entryable_type == "Transaction" }
    ActiveRecord::Associations::Preloader.new(
      records: txn_entryables,
      associations: {
        transfer_as_outflow: { inflow_transaction: { entry: :account } },
        # :category for the read-only category an inflow leg shows (Transaction#category_set_on_transfer_outflow?)
        transfer_as_inflow: { outflow_transaction: [ :category, { entry: :account } ] }
      }
    ).call

    Transaction::ActivitySecurityPreloader.new(@entries).preload

    # The preload and split-parent lookup below are intentionally scoped to the
    # current page (@entries) — only this page is rendered, so a child entry
    # whose split parent sits on another page deliberately won't resolve it.
    transactions = @entries.filter_map { |e| e.entryable if e.transaction? }
    if transactions.any?
      ActiveRecord::Associations::Preloader.new(
        records: transactions,
        associations: [ :transfer_as_inflow, :transfer_as_outflow, :category, { merchant: { logo_attachment: :blob } }, :tags ]
      ).call
    end

    @transfer_hint_transaction_ids = Current.family.transaction_ids_with_transfer_candidates(transactions, user: Current.user)

    entry_ids = @entries.map(&:id)
    @split_parent_entry_ids = Entry.split_parent_ids_among(entry_ids)

    # Load split parent entries for grouped display (only when grouping is enabled)
    @split_parents = if Current.user.show_split_grouped?
      split_parent_ids = @entries.filter_map(&:parent_entry_id).uniq
      if split_parent_ids.any?
        Entry.where(id: split_parent_ids)
             .includes(:account, entryable: [ :category, { merchant: { logo_attachment: :blob } } ])
             .index_by(&:id)
      else
        {}
      end
    else
      {}
    end

    @activity_feed_data = Account::ActivityFeedData.new(@account, @entries, split_parents: @split_parents)

    # Running balance per entry for flat compact view only (when not grouped by date).
    # Walks entries forward per account (Account::RunningBalanceCalculator) so
    # each row reflects the balance immediately after that specific transaction,
    # rather than the day's closing balance shared by every entry on the same date.
    # Investment/holdings accounts intentionally keep the coarser per-day figure
    # (see the calculator's docs) since intra-day holdings value can't be
    # attributed to a single trade.
    @running_balances = {}
    if @compact_view && !@group_by_date && @entries.any?
      @running_balances = Account::RunningBalanceCalculator.new(@entries + @split_parents.values).running_balances
    end
  end

  def sync
    unless @account.syncing?
      if @account.linked?
        # Sync all provider items for this account
        # Each provider item will trigger an account sync when complete
        @account.account_providers.each do |account_provider|
          item = account_provider.adapter&.item
          next unless item && !item.syncing?

          item.sync_later
        end
      else
        # Manual accounts just need balance materialization
        @account.sync_later
      end
    end

    redirect_to account_path(@account)
  end

  # Mirrors TransactionsController#clear_filter, but simpler: the account
  # activity feed has no cross-request stored filters to update, so this only
  # needs to redirect with one param removed from the current query string.
  # The chart's range and view stay: clearing an activity date a chart drag
  # set must not also reset the chart.
  def clear_filter
    redirect_to account_path(@account, q: without_cleared_filter(activity_search_params.to_h), tab: "activity", page: params[:page], per_page: params[:per_page],
                                       start_date: params[:start_date], end_date: params[:end_date],
                                       chart_view: params[:chart_view])
  end

  def sparkline
    # Short-circuit with 304 Not Modified when the client already has the latest version.
    # We defer the expensive series computation until we know the content is stale.
    # A URL carrying the current version can't go stale, so the browser may reuse it.
    expires_in 1.day if params[:v] == @account.sparkline_version
    if stale?(etag: @account.sparkline_cache_key)
      @sparkline_series = @account.sparkline_series
      render layout: false
    end
  end

  # Loads the icons found for the domain into the account form's icon block,
  # so the rest of the form keeps what the user typed. Nothing is saved here.
  def logo_options
    return redirect_to account_path(@account) unless turbo_frame_request?

    render_logo_options(@account)
  end

  # Saves the drag-and-drop order of one account group for the current user.
  def reorder
    if Current.user.update_manual_account_order(params[:group], params[:account_ids])
      head :ok
    else
      head :unprocessable_entity
    end
  end

  def toggle_active
    if @account.active?
      @account.disable!
    elsif @account.disabled?
      @account.enable!
    end
    redirect_to accounts_path
  end

  # Toggles the exclude_from_reports flag on the account and redirects to the
  # account list. The flag controls whether the account's data appears in
  # financial reports, dashboards, and exports.
  def toggle_exclude_from_reports
    @account.update!(exclude_from_reports: !@account.exclude_from_reports?)
    redirect_to accounts_path
  end

  # Sets one reconciliation status for every transaction on a manually entered
  # account. Statement reconciliation columns stay as they are.
  def reconcile_all
    return head :not_found unless Current.family.manual_reconciliation?

    status = params[:reconciled_status].to_s

    unless Entry.reconciled_statuses.key?(status)
      redirect_to account_path(@account), alert: t("accounts.reconcile_all.invalid_status")
      return
    end

    unless @account.manual?
      redirect_to account_path(@account), alert: t("accounts.reconcile_all.not_manual_account")
      return
    end

    updated = Entry.set_reconciled_status_for_account!(@account, status)

    redirect_back_or_to account_path(@account),
      notice: t("accounts.reconcile_all.success", count: updated, status: t("transactions.reconcile.statuses.#{status}"))
  end

  def destroy
    if @account.linked?
      redirect_to account_path(@account), alert: t("accounts.destroy.cannot_delete_linked")
    else
      begin
        if @account.destroy_later == false
          redirect_to accounts_path, alert: t("accounts.destroy.failed")
        else
          redirect_to accounts_path, notice: t("accounts.destroy.success", type: @account.accountable_type)
        end
      rescue => e
        Rails.logger.error "Failed to schedule account #{@account.id} for deletion: #{e.message}"
        redirect_to accounts_path, alert: t("accounts.destroy.failed")
      end
    end
  end

  def confirm_unlink
  end

  def unlink
    begin
      Account.transaction do
        # Detach holdings from provider links before destroying them
        provider_link_ids = @account.account_providers.pluck(:id)
        if provider_link_ids.any?
          Holding.where(account_provider_id: provider_link_ids).update_all(account_provider_id: nil)
        end

        # The EnableBankingAccount survives as "unlinked", so it can be linked again later.
        @account.account_providers.reload.destroy_all
      end

      redirect_to accounts_path, notice: t("accounts.unlink.success")
    rescue ActiveRecord::RecordInvalid => e
      redirect_to account_path(@account), alert: t("accounts.unlink.error", error: e.message)
    rescue StandardError => e
      Rails.logger.error "Failed to unlink account #{@account.id}: #{e.message}"
      redirect_to account_path(@account), alert: t("accounts.unlink.error", error: t("accounts.unlink.generic_error"))
    end
  end

  def select_provider
    if @account.linked?
      redirect_to account_path(@account), alert: t("accounts.select_provider.already_linked")
      return
    end

    account_type_name = @account.accountable_type

    # Get all available provider configs dynamically for this account type
    provider_configs = Provider::Factory.connection_configs_for_account_type(
      account_type: account_type_name,
      family: family
    )

    # Build available providers list with paths resolved for this specific account
    # Filter out providers that don't support linking to existing accounts
    @available_providers = provider_configs.filter_map do |config|
      next unless config[:existing_account_path].present?
      {
        name: config[:name],
        key: config[:key],
        description: config[:description],
        path: config[:existing_account_path].call(@account.id)
      }
    end

    if @available_providers.empty?
      redirect_to account_path(@account), alert: t("accounts.select_provider.no_providers")
    end
  end

  private
    # The form may hold a domain or name that is not saved yet.
    def render_logo_options(account)
      account.assign_attributes(params.permit(:institution_domain, :institution_name))
      render partial: "accounts/logo_field", locals: { account: account, candidates: Account::LogoFetcher.new(account).candidates }
    end

    # Built here rather than in the template: assembling a chart payload is
    # domain work, and `show` asks for it exactly once per request, so there
    # is nothing to memoise.
    #
    # The payload runs the schedule, the projection and a balance query from
    # inputs this app does not fully control: `term_months` and `rate_type`
    # arrive from providers, `start_date` and the rate schedule from the form,
    # balances from sync. A raise in any of them costs the chart, not the page:
    # nil is what the component already takes as "no chart", and the account
    # page then renders exactly as it did before the chart existed. Reported,
    # because a loan silently losing its chart is a bug someone has to see.
    def loan_payoff_chart(account, as_of:, period:, projection: nil, extra_projection: nil)
      return nil unless account.accountable.is_a?(Loan)

      Loan::PayoffChart.new(account.loan, as_of: as_of, period: period, projection: projection,
                            extra_projection: extra_projection).payload
    rescue StandardError => e
      Rails.logger.error("Loan payoff chart failed for account #{account.id}: #{e.class} - #{e.message}")
      Sentry.capture_exception(e) { |scope| scope.set_tags(record_type: "Account", record_id: account.id) } if defined?(Sentry)
      nil
    end

    # The Extra repayments tab's form submits `extra_payment[amount]` and
    # `extra_payment[frequency]` over GET. Params of any other shape -- a scalar
    # for the hash, an array for either field -- are no extra rather than an
    # error.
    def loan_extra_repayment
      extra_payment = params[:extra_payment]
      permitted = extra_payment.permit(:amount, :frequency) if extra_payment.is_a?(ActionController::Parameters)
      Loan::ExtraRepayment.new(amount: permitted&.[](:amount), frequency: permitted&.[](:frequency), currency: @account.currency)
    end

    # A plain visit, or a frame request for one of the two frames the chart
    # card sits inside: the account's container frame and the chart card's own
    # chart_details frame. Any other frame is rendered and then discarded.
    def chart_card_requested?
      return true unless turbo_frame_request?

      request.headers["Turbo-Frame"].in?([
        helpers.dom_id(@account, :container),
        helpers.dom_id(@account, :chart_details)
      ])
    end

    def ensure_linked_account
      return if @account.linked?

      redirect_to account_path(@account), alert: t("accounts.unlink.not_linked")
    end

    def family
      Current.family
    end

    def activity_search_params
      q = params.fetch(:q, {}).permit(
        :search, :start_date, :end_date, :amount, :amount_operator, :balance_updates,
        categories: [], tags: [], merchants: [], types: [], status: [], reconcile_status: [], ai_status: []
      )
      # Manual reconciliation only applies to accounts without a live sync.
      # Ignore a stale or crafted filter on a synced account page.
      q.delete(:reconcile_status) unless @account&.manual?
      q.delete(:amount_operator) unless q[:amount].present?
      q
    end

    # Balance updates appear in the feed unless the account hides them by
    # default (see Account#hides_balance_updates_by_default?). The user can
    # keep them shown in Settings > Preferences, or show them for one view
    # with the activity Filter menu (q[balance_updates]=show).
    def show_balance_updates?
      !@account.hides_balance_updates_by_default? ||
        Current.user.show_balance_updates? ||
        @q[:balance_updates] == "show"
    end

    # Shares the "per page" preference with TransactionsController's
    # prev_transaction_page_params so the page size the user picks on either
    # the account activity feed or the global transactions page applies to both.
    def store_per_page!(value)
      Current.session.update!(
        prev_transaction_page_params: Current.session.prev_transaction_page_params.merge("per_page" => value)
      )
    end

    def stored_per_page_default
      Current.session.prev_transaction_page_params["per_page"].presence || 10
    end

    def set_account
      @account = Current.user.accessible_accounts.find(params[:id])
    end

    def set_manageable_account
      @account = Current.user.accessible_accounts.find(params[:id])
      permission = @account.permission_for(Current.user)
      unless permission.in?([ :owner, :full_control ])
        respond_to do |format|
          format.html { redirect_to account_path(@account), alert: t("accounts.not_authorized") }
          format.turbo_stream { stream_redirect_to(account_path(@account), alert: t("accounts.not_authorized")) }
        end
        nil
      end
    end

    def visible_card_accounts(item)
      return item.accounts if Current.user.admin?

      @accessible_account_id_set ||= @accessible_account_ids.to_set
      item.accounts.select { |account| @accessible_account_id_set.include?(account.id) }
    end

    def accounts_index_empty?
      @manual_accounts.empty? && @enable_banking_items.empty?
    end

    def visible_provider_items(items)
      accessible_ids = @accessible_account_ids.to_a

      items.select do |item|
        next true if Current.user.admin?

        account_ids = item.respond_to?(:accounts) ? item.accounts.map(&:id) : []

        # Ownership shows a member their own connection, importantly including
        # one just created that has not synced any accounts yet. It must not
        # widen what they can see, so an owner is shown the card only while
        # every account on it is already accessible to them.
        if item.respond_to?(:owned_by?) && item.owned_by?(Current.user)
          next true if (account_ids - accessible_ids).empty?
        end

        (account_ids & accessible_ids).any?
      end
    end

    def preload_latest_sync_metadata_for_index!
      items = @enable_banking_items

      accounts = @manual_accounts.to_a
      items.each do |item|
        next unless item.respond_to?(:accounts)
        accounts.concat(item.accounts)
      end
      accounts = accounts.uniq { |account| account.id }

      syncables = items + accounts

      Current.latest_sync_by_syncable = Sync.latest_by_syncable(syncables)
      Current.latest_completed_sync_by_syncable = Sync.latest_completed_by_syncable(syncables)
      Current.syncing_by_syncable = Sync.syncing_by_syncable(syncables)
    end

    def build_sync_stats_maps
      @enable_banking_sync_stats_map = {}
      @enable_banking_latest_sync_error_map = {}
      @enable_banking_items.each do |item|
        latest_sync = item.latest_sync_record
        @enable_banking_sync_stats_map[item.id] = latest_sync&.sync_stats || {}
        @enable_banking_latest_sync_error_map[item.id] = latest_sync&.error
      end
    end
end
