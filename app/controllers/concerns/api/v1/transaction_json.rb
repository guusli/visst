# How the API shows a transaction, for every controller that returns one.
module Api::V1::TransactionJson
  extend ActiveSupport::Concern

  # What transaction_json reads, including both legs of a transfer.
  INCLUDES = [
    { entry: :account },
    :category,
    { merchant: { logo_attachment: :blob } },
    { transfer_as_outflow: { inflow_transaction: { entry: :account } } },
    { transfer_as_inflow: { inflow_transaction: { entry: :account }, outflow_transaction: [ :category, :entry ] } }
  ].freeze

  private
    def entry
      @entry ||= Current.accessible_entries.transactions.find(params[:id])
    end

    def account_policy
      AccountPolicy.new(Current.user, entry.account)
    end

    def user_edit
      @user_edit ||= Transaction::UserEdit.new(entry, Current.user)
    end

    def transfer_link
      @transfer_link ||= Transaction::TransferLink.new(entry, Current.user)
    end

    # Merging deletes the pending copy.
    def mergeable?
      entry.transaction.pending? && !entry.split_child? && account_policy.update?
    end

    # The details of the same or another transaction, read again after a change.
    def render_details(id = entry.id)
      @entry = Current.accessible_entries.transactions.find(id)
      @user_edit = @transfer_link = nil
      render json: details_json
    end

    def details_json
      transaction = entry.transaction
      split = Transaction::Split.new(entry)

      {
        transaction: transaction_json(transaction),
        details: {
          notes: entry.notes.to_s,
          one_time: transaction.one_time?,
          tags: transaction.tags.sort_by(&:name).map { |tag| tag_json(tag) },
          editable_fields: user_edit.editable_fields,
          can_delete: user_edit.deletable?,
          can_unlock: account_policy.update? && entry.linked? && entry.protected_from_sync? && !entry.excluded?,
          can_split: account_policy.update? && split.possible?,
          split: split.exists? ? split_json(split) : nil,
          can_link_transfer: transfer_link.linkable?,
          transfer_hint: transfer_link.hinted?,
          transfer: transaction.transfer ? transfer_json(transaction.transfer) : nil,
          attachments: transaction.attachments_attachments.includes(:blob).order(:created_at, :id).map { |attachment| attachment_json(attachment) },
          can_attach: account_policy.annotate?,
          can_delete_attachments: account_policy.update?,
          can_merge: mergeable?,
          possible_duplicate: mergeable? && transaction.potential_duplicate_entry ? transaction_json(transaction.potential_duplicate_entry.transaction) : nil
        }
      }
    end

    def transfer_json(transfer)
      other = transfer_link.other_entry

      {
        suggested: transfer.pending?,
        other: other && transaction_json(other.transaction),
        has_fees: transfer.has_fees?,
        can_confirm: transfer_link.confirmable?,
        can_unlink: transfer_link.unlinkable?
      }
    end

    def attachment_json(attachment)
      { id: attachment.id, filename: attachment.filename.to_s, content_type: attachment.content_type, byte_size: attachment.byte_size }
    end

    def split_json(split)
      {
        original: { id: split.entry.id, name: split.entry.name, amount: money(split.entry.amount) },
        parts: split.parts.includes(entryable: :category).map do |part|
          category = part.transaction.category
          { id: part.id, name: part.name, amount: money(part.amount), category: category && category_json(category) }
        end
      }
    end

    def transaction_json(transaction)
      entry = transaction.entry
      category = shown_category(transaction)

      {
        id: entry.id,
        date: entry.date,
        name: entry.name,
        amount: money(entry.amount),
        currency: entry.currency,
        pending: transaction.pending?,
        excluded: entry.excluded,
        transfer: transaction.transfer?,
        transfer_suggested: transaction.transfer.present? && transaction.transfer.pending?,
        possible_duplicate: transaction.pending? && transaction.has_potential_duplicate?,
        split_part: entry.split_child?,
        account: entry.account.slice(:id, :name),
        category: category && category_json(category),
        merchant: merchant_json(transaction.merchant),
        can_categorize: transaction.category_editable? && annotatable_account_ids.include?(entry.account_id)
      }
    end

    def shown_category(transaction)
      outflow_category = helpers.transfer_outflow_category(transaction, accessible_account_ids: accessible_account_ids)
      category = outflow_category || transaction.category
      category if category&.persisted?
    end

    def accessible_account_ids
      @accessible_account_ids ||= Current.user.accessible_accounts.pluck(:id)
    end

    def annotatable_account_ids
      @annotatable_account_ids ||= Current.family.accounts.annotatable_by(Current.user).pluck(:id).to_set
    end
end
