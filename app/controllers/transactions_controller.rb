class TransactionsController < ApplicationController
  include EntryableResource
  include FilterClearable

  before_action :set_entry_for_unlock, only: :unlock
  before_action :set_entry_for_tags, only: :update_tags
  before_action :store_params!, only: :index

  helper_method :offer_create_rule?

  def index
    @q = search_params
    @accessible_account_ids = Current.user.accessible_accounts.pluck(:id)
    @search = Transaction::Search.new(Current.family, filters: @q, accessible_account_ids: @accessible_account_ids)

    # transactions_scope already joins entries; Transaction.reverse_chronological
    # would join them a second time and slow the page count.
    base_scope = @search.transactions_scope
                       .merge(Entry.reverse_chronological)
                       .includes(
                         { entry: :account },
                         :category, { merchant: { logo_attachment: :blob } }, :tags,
                         # Union of #2643 counterpart UI + Skylight category-menu N+1:
                         # - outflow rows need inflow_transaction (to_account) for both
                         #   counterpart display and Transfer#categorizable?/#payment?
                         # - inflow rows need outflow_transaction (from_account) for
                         #   counterpart display, inflow_transaction (to_account)
                         #   for the category menu on the same row, and the
                         #   outflow's category, which the inflow row shows
                         {
                           transfer_as_outflow: {
                             inflow_transaction: { entry: :account }
                           }
                         },
                         {
                           transfer_as_inflow: {
                             inflow_transaction: { entry: :account },
                             outflow_transaction: [ :category, { entry: :account } ]
                           }
                         }
                       )

    effective_per_page = if Current.user.preview_features_enabled? && Current.user.transactions_per_page.present?
      Current.user.transactions_per_page
    else
      stored_params["per_page"]
    end

    @pagy, @transactions = pagy(base_scope, limit: safe_per_page(effective_per_page))
    Transaction::ActivitySecurityPreloader.new(@transactions).preload

    @compact_view = Current.user.preview_features_enabled? && Current.user.transactions_compact?
    @group_by_date = Current.user.transactions_group_by_date?

    # Note: the global transactions page never shows a per-row balance column
    # (compact partials only render it when view_ctx == "account"), so unlike
    # AccountsController#show we intentionally don't compute running balances
    # here — it would be an extra Balance query whose result is never displayed.
    @transfer_hint_transaction_ids = Current.family.transaction_ids_with_transfer_candidates(@transactions, user: Current.user)

    # Preload split parent data
    entry_ids = @transactions.map { |t| t.entry.id }

    # Load split parent entries for grouped display (only when grouping is enabled)
    @split_parents = if Current.user.show_split_grouped?
      split_parent_ids = @transactions.filter_map { |t| t.entry.parent_entry_id }.uniq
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

    # Preload which entries on this page are split parents (have children) to avoid N+1
    @split_parent_entry_ids = Entry.split_parent_ids_among(entry_ids)

    # Counts what the categorize wizard can act on, so read-only shares don't
    # keep the "Categorize" menu item visible.
    @uncategorized_count = Rails.cache.fetch(uncategorized_count_cache_key) do
      Current.annotatable_entries.uncategorized_transactions.count
    end

    @breadcrumbs = [ [ t("breadcrumbs.home"), root_path ], [ t("breadcrumbs.transactions"), nil ] ]
  end

  def clear_filter
    updated_params = {
      "q" => without_cleared_filter(search_params),
      "page" => params[:page],
      "per_page" => params[:per_page]
    }

    # Add flag to indicate filters were explicitly cleared
    updated_params["filter_cleared"] = "1" if updated_params["q"].blank?

    Current.session.update!(prev_transaction_page_params: updated_params)

    redirect_to transactions_path(updated_params)
  end

  def update
    rule_input = @entry.rule_input_snapshot

    if @entry.update(permitted_entry_params)
      sync_needed = @entry.saved_changes_affect_balances?
      transaction = @entry.transaction
      transaction.record_category_usage!

      if needs_rule_notification?(transaction)
        flash[:cta] = {
          type: "category_rule",
          category_id: transaction.category_id,
          category_name: transaction.category.name,
          merchant_name: @entry.name
        }
      end

      @entry.lock_saved_attributes!
      @entry.mark_user_modified!
      @entry.transaction.lock_attr!(:tag_ids) if @entry.transaction.tags.any?
      @entry.sync_account_later if sync_needed
      @entry.apply_immediate_rules_later(changed_from: rule_input)

      notes_changed = @entry.saved_change_to_notes?

      # Reload to ensure fresh state for turbo stream rendering
      @entry.reload

      respond_to do |format|
        format.html { redirect_back_or_to account_path(@entry.account), notice: t(".updated") }
        format.turbo_stream do
          in_split_group = helpers.in_split_group?(@entry, params[:grouped])
          # The row draws the "Transfer?" hint, and its cache key records
          # whether it applies, so the hint is worked out as the list does.
          @transfer_hint_transaction_ids = Current.family.transaction_ids_with_transfer_candidates([ @entry.transaction ], user: Current.user)

          # Compact-aware row replace: keep flat/grouped compact avatar-free (only CATEGORY pill recolors)
          is_compact = Current.user.preview_features_enabled? && Current.user.transactions_compact?
          is_flat_compact = is_compact && !Current.user.transactions_group_by_date?
          @accessible_account_ids ||= Current.user.accessible_accounts.pluck(:id) if is_compact
          assign_compact_row_context
          view_ctx, is_filtered = @view_ctx, @is_filtered
          running_balance = nil
          hide_balance = true
          if is_flat_compact
            running_balance = Account::RunningBalanceCalculator.new([ @entry ]).running_balances[@entry.id]
            hide_balance = view_ctx != "account" || is_filtered ? true : false
          end
          entry_row_stream = if is_compact
            turbo_stream.replace(
              dom_id(@entry),
              partial: "transactions/compact_transaction",
              locals: { entry: @entry, view_ctx: view_ctx || "global", is_filtered: is_filtered, in_split_group: in_split_group, running_balance: running_balance, hide_balance: hide_balance, flat: is_flat_compact }
            )
          else
            turbo_stream.replace(
              dom_id(@entry),
              partial: "entries/entry",
              locals: { entry: @entry, in_split_group: in_split_group }
            )
          end

          render turbo_stream: [
            turbo_stream.replace(
              dom_id(@entry, :header),
              partial: "transactions/header",
              locals: { entry: @entry }
            ),
            turbo_stream.replace(
              dom_id(@entry, :protection),
              partial: "entries/protection_indicator",
              locals: { entry: @entry, unlock_path: unlock_transaction_path(@entry.transaction) }
            ),
            (turbo_stream.replace(
              dom_id(@entry, :notes),
              partial: "transactions/notes",
              locals: { entry: @entry, can_annotate: can_annotate_entry? }
            ) if params[:entry]&.key?(:notes) && notes_changed),
            (turbo_stream.replace(
              dom_id(@entry, :create_rule),
              partial: "transactions/create_rule",
              locals: { entry: @entry }
            ) if offer_create_rule?),
            turbo_stream.replace(
              dom_id(@entry, :category_provenance),
              partial: "transactions/category_provenance",
              locals: { entry: @entry }
            ),
            entry_row_stream,
            *flash_notification_stream_items
          ].compact
        end
      end
    else
      assign_compact_row_context
      render :show, status: :unprocessable_entity
    end
  end

  def update_tags
    return unless require_account_permission!(@entry.account, :annotate, redirect_path: transaction_path(@entry))

    rule_input = @entry.rule_input_snapshot

    # The transaction-row tag picker toggles one tag at a time; the drawer's
    # multiselect sends the full set, plus the set it last saved so only its
    # own changes apply and tags a rule added meanwhile stay.
    if params[:toggle_tag_id].present?
      @toggled_tag = Current.family.tags.find(params[:toggle_tag_id])
      @entry.transaction.toggle_tag!(@toggled_tag)
    elsif params.key?(:previous_tag_ids)
      previous_ids = Array(params[:previous_tag_ids]).reject(&:blank?)
      @entry.transaction.merge_tag_changes!(tag_ids_param, previous_ids, available_tags: Current.family.tags)
    else
      @entry.transaction.replace_tags!(tag_ids_param, available_tags: Current.family.tags)
    end

    @entry.lock_saved_attributes!
    @entry.mark_user_modified!
    @entry.transaction.lock_attr!(:tag_ids)
    @entry.apply_immediate_rules_later(changed_from: rule_input)

    respond_to do |format|
      # JSON stays first so Accept: */* callers keep the original response.
      format.json { render json: { tag_ids: @entry.transaction.tag_ids } }
      # Without Turbo the row picker's button_to posts as plain HTML.
      format.html { redirect_back_or_to transaction_path(@entry) }
      format.turbo_stream do
        transaction = @entry.transaction
        streams = %i[desktop mobile].map do |variant|
          turbo_stream.replace(
            dom_id(transaction, "tag_summary_#{variant}"),
            partial: "tags/summary",
            locals: { transaction: transaction, variant: variant }
          )
        end
        if @toggled_tag
          # autofocus hands keyboard focus back to the re-rendered option,
          # which Turbo focuses after the stream renders.
          streams << turbo_stream.replace(
            "#{dom_id(@entry, :tag_option)}_#{@toggled_tag.id}",
            partial: "tag/dropdowns/row",
            locals: { tag: @toggled_tag, entry: @entry, selected: transaction.tag_ids.include?(@toggled_tag.id), autofocus: true }
          )
        end
        render turbo_stream: streams
      end
    end
  end

  def merge_duplicate
    transaction = accessible_transactions.includes(entry: :account).find(params[:id])

    return unless require_account_permission!(transaction.entry.account)

    if transaction.merge_with_duplicate!
      flash[:notice] = t("transactions.merge_duplicate.success")
    else
      flash[:alert] = t("transactions.merge_duplicate.failure")
    end

    redirect_to transactions_path
  rescue ActiveRecord::RecordNotFound, ActiveRecord::RecordInvalid,
         ActiveRecord::RecordNotDestroyed, ActiveRecord::Deadlocked,
         ActiveRecord::LockWaitTimeout => e
    Rails.logger.error("Failed to merge duplicate transaction #{params[:id]}: #{e.message}")
    flash[:alert] = t("transactions.merge_duplicate.failure")
    redirect_to transactions_path
  end

  def dismiss_duplicate
    transaction = accessible_transactions.includes(entry: :account).find(params[:id])

    return unless require_account_permission!(transaction.entry.account)

    if transaction.dismiss_duplicate_suggestion!
      flash[:notice] = t("transactions.dismiss_duplicate.success")
    else
      flash[:alert] = t("transactions.dismiss_duplicate.failure")
    end

    redirect_back_or_to transactions_path
  rescue ActiveRecord::RecordInvalid => e
    Rails.logger.error("Failed to dismiss duplicate suggestion for transaction #{params[:id]}: #{e.message}")
    flash[:alert] = t("transactions.dismiss_duplicate.failure")
    redirect_back_or_to transactions_path
  end

  def unlock
    return unless require_account_permission!(@entry.account)

    @entry.unlock_for_sync!
    flash[:notice] = t("entries.unlock.success")

    redirect_back_or_to transactions_path
  end

  # Advances the manual reconciled_status through unreconciled -> cleared ->
  # reconciled -> unreconciled. Scoped to manual (unsynced) accounts — synced
  # accounts already get duplicate-matching (Account::ProviderImportAdapter)
  # and statement-level reconciliation (AccountStatement).
  def reconcile
    return head :not_found unless Current.family.manual_reconciliation?

    transaction = accessible_transactions.includes(entry: :account).find(params[:id])
    entry = transaction.entry

    return unless require_account_permission!(entry.account)

    unless entry.account.manual?
      flash[:alert] = t("transactions.reconcile.not_manual_account")
      redirect_back_or_to transactions_path
      return
    end

    entry.advance_reconciled_status!
    flash[:notice] = t("transactions.reconcile.success", status: t("transactions.reconcile.statuses.#{entry.reconciled_status}"))

    redirect_back_or_to transactions_path
  rescue ActiveRecord::RecordInvalid => e
    DebugLogEntry.capture(
      category: "reconciliation",
      level: "error",
      message: "Failed to update reconciled_status for transaction #{params[:id]}: #{e.message}",
      source: "TransactionsController#reconcile",
      family: Current.family,
      user: Current.user,
      account: entry&.account,
      metadata: {
        transaction_id: params[:id],
        entry_id: entry&.id,
        error_class: e.class.name,
        error_message: e.message
      }
    )
    flash[:alert] = t("transactions.reconcile.failure")
    redirect_back_or_to transactions_path
  end

  private
    def uncategorized_count_cache_key
      "transactions_uncategorized_count/v5/#{Current.family.id}/#{Current.user.id}/" \
        "#{Current.family.entries_version}/#{Current.family.accounts_status_version}/#{Current.account_share_version}"
    end

    # Guests cannot open the rule form, so they get no link to it.
    def offer_create_rule?
      can_edit_entry? && !@entry.split_child? && !Current.user.guest?
    end

    def accessible_transactions
      Current.family.transactions
        .joins(entry: :account)
        .merge(Account.accessible_by(Current.user))
    end

    def set_entry_for_unlock
      transaction = accessible_transactions.find(params[:id])
      @entry = transaction.entry
    end

    def needs_rule_notification?(transaction)
      return false if Current.user.guest?
      return false if Current.user.rule_prompts_disabled

      if Current.user.rule_prompt_dismissed_at.present?
        time_since_last_rule_prompt = Time.current - Current.user.rule_prompt_dismissed_at
        return false if time_since_last_rule_prompt < 1.day
      end

      transaction.saved_change_to_category_id? && transaction.category_id.present? &&
      transaction.eligible_for_category_rule?
    end

    def entry_params
      entry_params = params.require(:entry).permit(
        :name, :date, :amount, :currency, :excluded, :notes, :nature, :entryable_type,
        entryable_attributes: [ :id, :category_id, :merchant_id, :kind, :investment_activity_label, :exchange_rate, { tag_ids: [] } ]
      )

      nature = entry_params.delete(:nature)

      entry_params.delete(:amount) if entry_params[:amount].blank?
      entry_params.delete(:date) if entry_params[:date].blank?

      if nature.present? && entry_params[:amount].present?
        signed_amount = nature == "inflow" ? -entry_params[:amount].to_d : entry_params[:amount].to_d
        entry_params = entry_params.merge(amount: signed_amount)
      end

      entry_params
    end

    def tag_ids_param
      Array(params[:tag_ids]).reject(&:blank?)
    end

    def set_entry_for_tags
      set_entry
    end

    # Filters entry_params based on the user's permission on the account.
    # read_write users can only annotate (category, tags, notes, merchant).
    # read_only users cannot update anything.
    def permitted_entry_params
      permitted = case entry_permission
      when :owner, :full_control
        entry_params
      when :read_write
        # Annotate only: category, tags, merchant, notes
        ep = entry_params.slice(*AccountShare::ANNOTATE_ENTRY_ATTRIBUTES)
        if entry_params[:entryable_attributes].present?
          ep[:entryable_attributes] = entry_params[:entryable_attributes].slice(:id, *AccountShare::ANNOTATE_TRANSACTION_ATTRIBUTES)
        end
        ep
      else
        {} # read_only — no edits allowed
      end

      # A split part's amount, currency and kind belong to the split; the editor
      # disables them, and a change would make the parts stop adding up to the
      # parent or turn a transfer leg back into a plain transaction.
      if @entry.split_child?
        permitted = permitted.except(:amount, :currency)
        permitted[:entryable_attributes] = permitted[:entryable_attributes].except(:kind) if permitted[:entryable_attributes]
      end

      # A matched transfer's category lives on its outflow leg; a category
      # sent for the inflow leg would look saved but never reach a budget.
      if permitted[:entryable_attributes]&.key?(:category_id) && @entry.transaction.category_set_on_transfer_outflow?
        permitted[:entryable_attributes] = permitted[:entryable_attributes].except(:category_id)
      end

      permitted
    end

    # Permitted search filters from the q param, with blank values and
    # unsupported ai_status / attachment_status values dropped.
    def search_params
      cleaned_params = params.fetch(:q, {})
              .permit(
                :start_date, :end_date, :search, :amount,
                :amount_operator, :active_accounts_only,
                accounts: [], account_ids: [],
                categories: [], merchants: [], types: [], tags: [], status: [], ai_status: [],
                attachment_status: [], reconcile_status: []
              )
              .to_h
              .compact_blank

      cleaned_params.delete(:amount_operator) unless cleaned_params[:amount].present?

      if cleaned_params[:ai_status]
        cleaned_params[:ai_status] &= Transaction::Search::AI_STATUSES
        cleaned_params.delete(:ai_status) if cleaned_params[:ai_status].empty?
      end

      if cleaned_params[:attachment_status]
        cleaned_params[:attachment_status] &= Transaction::Search::ATTACHMENT_STATUSES
        cleaned_params.delete(:attachment_status) if cleaned_params[:attachment_status].empty?
      end

      cleaned_params
    end

    def store_params!
      if should_restore_params?
        params_to_restore = {}

        params_to_restore[:q] = stored_params["q"].presence || {}
        params_to_restore[:page] = stored_params["page"].presence || 1
        preview_per_page = Current.user.transactions_per_page if Current.user.preview_features_enabled? && Current.user.transactions_per_page.present?
        params_to_restore[:per_page] = preview_per_page.presence || stored_params["per_page"].presence || 50

        redirect_to transactions_path(params_to_restore)
      else
        # Persist per_page to user preferences when preview is enabled and a valid per_page is present
        if Current.user.preview_features_enabled? && params[:per_page].present?
          safe = safe_per_page(params[:per_page])
          # safe_per_page returns nearest allowed; only persist if it matches the requested value
          if safe.to_s == params[:per_page].to_s && Current.user.transactions_per_page != safe
            begin
              Current.user.update_transaction_preferences("transactions_per_page" => safe)
            rescue ActiveRecord::ActiveRecordError => e
              Rails.logger.warn("Failed to persist transactions_per_page preference for user=#{Current.user.id}: #{e.class}: #{e.message}")
            end
          end
        end

        Current.session.update!(
          prev_transaction_page_params: {
            q: search_params,
            page: params[:page],
            per_page: params[:per_page].presence || stored_params["per_page"]
          }
        )
      end
    end

    def should_restore_params?
      request.query_parameters.blank? && (stored_params["q"].present? || stored_params["page"].present? || stored_params["per_page"].present?)
    end

    def stored_params
      Current.session.prev_transaction_page_params
    end
end
