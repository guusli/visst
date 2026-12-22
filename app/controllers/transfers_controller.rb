class TransfersController < ApplicationController
  include StreamExtensions

  # Most rows besides the two legs a rejection redraws in place; past this the
  # page reloads instead, as the stream would carry rows the page may not show.
  MAX_REDRAWN_PAIRED_ROWS = 10

  before_action :set_transfer, only: %i[show destroy update update_tags]

  def show
    @categories = Current.family.categories.alphabetically_by_hierarchy
    @tags = Current.family.tags.alphabetically
    assign_compact_row_context

    # Switching the investment contribution needs write access to BOTH
    # transfer endpoints. Gating the view controls on this avoids showing a
    # CTA that the controller would reject via `require_account_permission!`
    # for read-only sharers.
    endpoint_ids = [ @transfer.from_account&.id, @transfer.to_account&.id ].compact
    # The drawer opens with access to the inflow side only; each side's own
    # transaction name is shown only to a user who can see that side's account.
    @readable_account_ids = Account.accessible_by(Current.user).where(id: endpoint_ids).distinct.pluck(:id)
    writable_endpoint_count = Account.writable_by(Current.user).where(id: endpoint_ids).distinct.count
    both_endpoints_writable = endpoint_ids.size == 2 && writable_endpoint_count == 2
    @can_switch_investment_contribution = both_endpoints_writable && @transfer.investment_contribution_switchable?
  end

  def update
    return reject_transfer if rejecting?

    outflow_account = @transfer.outflow_transaction.entry.account
    inflow_account = @transfer.inflow_transaction.entry.account
    return unless require_account_permission!(outflow_account, redirect_path: transactions_url)
    # Confirming or rejecting rewrites the kind of both legs
    return unless require_account_permission!(inflow_account, redirect_path: transactions_url)

    begin
      # The transfer row before any leg, the order unlinking, confirm! and
      # Entry#unsplit! take them in, so an edit racing an unlink cannot deadlock.
      @transfer.with_edit_lock do
        update_transfer_status
        update_transfer_fees_and_amount
        update_transfer_details
        update_investment_contribution
      end
    rescue Transfer::Removed
      return redirect_after_unsaved_update(t(".removed"))
    rescue ActiveRecord::LockWaitTimeout, ActiveRecord::Deadlocked => e
      Rails.logger.error("Failed to update transfer #{@transfer.id}: #{e.message}")
      return redirect_after_unsaved_update(t(".busy"))
    end

    # Compact-aware row replaces (mirrors TransactionsController#update): a
    # bare `turbo_stream.replace(entry)` re-renders the full-size row and
    # would clobber the compact layout (e.g. after editing tags in the
    # transfer drawer, whose form auto-submits here).
    @is_compact = Current.user.preview_features_enabled? && Current.user.transactions_compact?
    is_flat_compact = @is_compact && !Current.user.transactions_group_by_date?
    assign_compact_row_context
    @accessible_account_ids ||= Current.user.accessible_accounts.pluck(:id) if @is_compact
    @transfer_legs = [ @transfer.outflow_transaction.entry, @transfer.inflow_transaction.entry ].map do |entry|
      entry.reload
      running_balance = nil
      hide_balance = true
      if is_flat_compact
        running_balance = Account::RunningBalanceCalculator.new([ entry ]).running_balances[entry.id]
        hide_balance = @view_ctx != "account" || @is_filtered ? true : false
      end
      { entry: entry, in_split_group: helpers.in_split_group?(entry, params[:grouped]), running_balance: running_balance, hide_balance: hide_balance, flat: is_flat_compact }
    end

    respond_to do |format|
      format.html { redirect_back_or_to transactions_url, notice: t(".success") }
      format.turbo_stream do
        # The switch moves the amount in or out of the page's expense totals,
        # which the row replacements in update.turbo_stream would leave stale.
        if transfer_update_params.key?(:investment_contribution)
          stream_redirect_to(request.referer.presence || transactions_url)
        end
      end
    end
  end

  def update_tags
    outflow_account = @transfer.outflow_transaction.entry.account
    inflow_account = @transfer.inflow_transaction.entry.account

    return unless require_account_permission!(outflow_account, :annotate, redirect_path: transactions_url)
    return unless require_account_permission!(inflow_account, :annotate, redirect_path: transactions_url)

    resolved_ids = Current.family.tags.where(id: Array(params[:tag_ids]).reject(&:blank?)).pluck(:id)

    Transfer.transaction do
      [ @transfer.outflow_transaction, @transfer.inflow_transaction ].each do |transaction|
        transaction.tag_ids = resolved_ids
        transaction.lock_attr!(:tag_ids)
      end
    end

    render json: { tag_ids: @transfer.outflow_transaction.reload.tag_ids }
  end

  def destroy
    return unless require_account_permission!(unlink_permission_account, redirect_path: transactions_url)

    # Records a rejection, so neither the next sync's auto-match nor a
    # provider's linker pairs the same two transactions again. Locked first, in
    # Reject's order, so the two cannot deadlock on the row and the rejection.
    @transfer.with_lock { @transfer.reject! }
    redirect_back_or_to transactions_url, notice: t(".success")
  end

  private
    def set_transfer
      # Finds the transfer and ensures the user has access to it. Unlinking
      # (reject/destroy) only needs access to one side, so a user can undo a
      # match against an account that is not shared with them. Any other
      # update edits both entries, so it needs access to both sides.
      accessible_transaction_ids = Current.family.transactions
        .joins(entry: :account)
        .merge(Account.accessible_by(Current.user))
        .select(:id)

      scope = Transfer.where(id: params[:id])
      inflow_accessible = scope.where(inflow_transaction_id: accessible_transaction_ids)
      outflow_accessible = scope.where(outflow_transaction_id: accessible_transaction_ids)

      accessible = if unlinking?
        inflow_accessible.or(outflow_accessible)
      elsif action_name == "update"
        inflow_accessible.where(outflow_transaction_id: accessible_transaction_ids)
      else
        inflow_accessible
      end

      @transfer = accessible.first!
    end

    def rejecting?
      params.dig(:transfer, :status) == "rejected"
    end

    def unlinking?
      action_name == "destroy" || (action_name == "update" && rejecting?)
    end

    def reject_transfer
      return unless require_account_permission!(unlink_permission_account, redirect_path: transactions_url)

      @view_ctx = view_ctx_from_referer
      # Locked, so a confirmation landing meanwhile cannot change what the
      # rejection undoes after the response was chosen.
      begin
        in_place = @transfer.with_edit_lock do
          rejection_redraws_in_place?.tap { @transfer.reject! }
        end
      rescue Transfer::Removed
        return redirect_after_unsaved_update(t(".removed"))
      rescue ActiveRecord::LockWaitTimeout, ActiveRecord::Deadlocked => e
        Rails.logger.error("Failed to reject transfer #{@transfer.id}: #{e.message}")
        return redirect_after_unsaved_update(t(".busy"))
      end

      respond_to do |format|
        format.html { redirect_back_or_to transactions_url, notice: t(".success") }
        format.turbo_stream do
          @redrawn_entries = in_place ? redrawn_entries : []
          if @redrawn_entries.any?
            render :reject
          else
            stream_redirect_to(request.referer.presence || transactions_url)
          end
        end
      end
    end

    # The rows a rejection changes: both legs, and any other transaction the
    # "Transfer?" hint now pairs with one of them (a pair touching a transfer
    # is never offered, so destroying it can free one), each drawn with that
    # hint as the list would. Empty, and the page reloads, when the user can
    # no longer see either leg, when a freed row sits inside a split group
    # (it needs the group's context), or when more rows than
    # MAX_REDRAWN_PAIRED_ROWS were freed.
    def redrawn_entries
      leg_ids = [ @transfer.inflow_transaction_id, @transfer.outflow_transaction_id ]
      legs = accessible_transaction_entries(leg_ids)
      return [] if legs.empty?

      @transfer_hint_transaction_ids = Current.family.transfer_hint_pair_ids(legs.map(&:entryable), user: Current.user)
      others = accessible_transaction_entries(@transfer_hint_transaction_ids.to_a - leg_ids)
      return [] if others.size > MAX_REDRAWN_PAIRED_ROWS || others.any? { |entry| entry.parent_entry_id.present? }

      legs + others
    end

    def accessible_transaction_entries(transaction_ids)
      return [] if transaction_ids.empty?

      Current.accessible_entries.where(entryable_type: "Transaction", entryable_id: transaction_ids).includes(:entryable).to_a
    end

    # Whether rejecting changes nothing on the page but the two legs' rows, so
    # those rows can be redrawn in place. Not when the transfer was confirmed
    # (its legs go back to income and spending, moving the page's totals), has
    # fees (rejecting deletes them), or has a leg drawn inside a split group
    # (its row needs the group's context). Nor when both legs are on a list
    # outside an account page: such a list draws a transfer once, by its
    # outflow (EntriesHelper#entries_by_date), so the inflow has no row to
    # redraw and its date group's count would be off.
    def rejection_redraws_in_place?
      legs = Entry.where(entryable_type: "Transaction", entryable_id: [ @transfer.inflow_transaction_id, @transfer.outflow_transaction_id ])

      @transfer.pending? &&
        @transfer.fee_transactions.none? &&
        !legs.where.not(parent_entry_id: nil).exists? &&
        (@view_ctx == "account" || legs.merge(Current.accessible_entries).count < 2)
    end

    # Rows are drawn the way the page that asked draws them: an account page
    # signs each leg for its own account, every other list shows a transfer as
    # +/-. Taken from the page the request came from, the account page of one
    # of the legs, rather than from a client flag, so a stale link or a row
    # another response redrew cannot claim a view the page does not have.
    # Without a Referer it is the global list, which reloads after a rejection.
    def view_ctx_from_referer
      path = URI.parse(request.referer.to_s).path
      return "global" if path.blank?

      leg_account_ids = Entry.where(entryable_type: "Transaction", entryable_id: [ @transfer.inflow_transaction_id, @transfer.outflow_transaction_id ]).pluck(:account_id)
      leg_account_ids.any? { |id| path == account_path(id) } ? "account" : "global"
    rescue URI::InvalidURIError
      "global"
    end

    # Unlinking (reject/destroy) needs write access to one endpoint, plus every
    # account holding a fee transaction, since destroying the transfer deletes
    # those fees. Returns the account to run the permission check against: the
    # first one the user cannot write to, or a writable endpoint.
    def unlink_permission_account
      endpoints = [ @transfer.from_account, @transfer.to_account ].compact
      fee_accounts = Account.where(id: @transfer.fee_transactions.joins(:entry).select("entries.account_id")).to_a
      writable_ids = Current.family.accounts.writable_by(Current.user)
                       .where(id: (endpoints + fee_accounts).map(&:id))
                       .pluck(:id).to_set

      writable_endpoint = endpoints.find { |account| writable_ids.include?(account.id) }
      return endpoints.first unless writable_endpoint

      fee_accounts.find { |account| !writable_ids.include?(account.id) } || writable_endpoint
    end

    def transfer_update_params
      params.require(:transfer).permit(:notes, :status, :category_id, :amount, :source_fee_amount, :destination_fee_amount, :investment_contribution)
    end

    def redirect_after_unsaved_update(alert)
      respond_to do |format|
        format.html { redirect_back_or_to transactions_url, alert: alert }
        format.turbo_stream { stream_redirect_back_or_to transactions_url, alert: alert }
      end
    end

    def update_transfer_status
      if transfer_update_params[:status] == "rejected"
        @transfer.reject!
      elsif transfer_update_params[:status] == "confirmed"
        @transfer.confirm!
      end
    end

    def update_investment_contribution
      return unless transfer_update_params.key?(:investment_contribution)

      @transfer.update_investment_contribution!(ActiveModel::Type::Boolean.new.cast(transfer_update_params[:investment_contribution]))
    end

    def update_transfer_details
      # Confirming from the transaction list sends only the status; leave the
      # category and notes alone unless the form actually submitted them.
      if transfer_update_params.key?(:category_id)
        outflow = @transfer.outflow_transaction
        # Reloaded under its row lock, so a cleanup clearing the category
        # meanwhile cannot leave an unchanged choice saved as a locked blank.
        # The lock marks it the user's choice, which syncs and the
        # stale-category cleanup leave alone, as they do a category set on the
        # transaction itself. Dropping the automatic categorizers' claim keeps
        # it the user's even where it is the value the AI or Bayes had set.
        outflow.with_lock do
          outflow.update!(category_id: transfer_update_params[:category_id])
          outflow.lock_attr!(:category_id)
          Transaction.drop_automatic_category_claims!([ outflow.id ])
        end
      end
      if transfer_update_params.key?(:notes)
        @transfer.update!(notes: transfer_update_params[:notes])
      end
    end

    def update_transfer_fees_and_amount
      new_amount = transfer_update_params[:amount]
      new_source_fee = transfer_update_params[:source_fee_amount]
      new_destination_fee = transfer_update_params[:destination_fee_amount]

      current_source_fee = @transfer.derived_source_fee_amount
      current_destination_fee = @transfer.derived_destination_fee_amount
      source_fee_changed = new_source_fee.present? && new_source_fee.to_d != current_source_fee
      dest_fee_changed = new_destination_fee.present? && new_destination_fee.to_d != current_destination_fee
      # A split part's amount belongs to the split: changing it here would make
      # the parts stop adding up to the parent.
      amount_changed = new_amount.present? && new_amount.to_d != @transfer.amount.to_d && !split_part_leg?

      return unless amount_changed || source_fee_changed || dest_fee_changed

      @transfer.amount = new_amount.to_d if amount_changed

      if amount_changed
        outflow_entry = @transfer.outflow_transaction.entry
        outflow_entry.amount = @transfer.amount
        outflow_entry.save!

        inflow_entry = @transfer.inflow_transaction.entry
        converted = Money.new(@transfer.amount, @transfer.from_account.currency)
                      .exchange_to(@transfer.to_account.currency, date: @transfer.date)
        inflow_entry.amount = -(converted.amount)
        inflow_entry.save!
      end

      if source_fee_changed
        update_fee_transaction(
          account: @transfer.from_account,
          old_fee: current_source_fee,
          new_fee: new_source_fee.to_d,
          name: "Transfer fee — #{@transfer.name}"
        )
      end

      if dest_fee_changed
        update_fee_transaction(
          account: @transfer.to_account,
          old_fee: current_destination_fee,
          new_fee: new_destination_fee.to_d,
          name: "Transfer fee — #{@transfer.name}"
        )
      end

      @transfer.save!
    end

    def split_part_leg?
      [ @transfer.outflow_transaction, @transfer.inflow_transaction ].any? { |transaction| transaction.entry.split_child? }
    end

    def update_fee_transaction(account:, old_fee:, new_fee:, name:)
      if old_fee > 0 && new_fee > 0
        fee_tx = @transfer.fee_transactions.find { |t| t.entry.account_id == account.id }
        if fee_tx
          fee_tx.entry.update!(amount: new_fee)
        end
      elsif old_fee > 0 && new_fee == 0
        fee_tx = @transfer.fee_transactions.find { |t| t.entry.account_id == account.id }
        fee_tx&.destroy!
      elsif old_fee == 0 && new_fee > 0
        fee_category = account.family.categories.find_or_create_by!(name: I18n.t("models.category.defaults.fees"))
        fee_tx = Transaction.new(
          kind: "standard",
          category: fee_category,
          entry: account.entries.build(
            amount: new_fee,
            currency: account.currency,
            date: @transfer.date,
            name: name,
          )
        )
        fee_tx.save!
        @transfer.fee_transactions << fee_tx
      end
    end
end
