class Api::V1::TransactionAttachmentsController < Api::V1::BaseController
  include Api::V1::TransactionJson

  rescue_from Transaction::AttachmentUpload::Invalid do |error|
    render_error :unprocessable_entity, error.message
  end

  def show
    redirect_to rails_blob_path(attachment, disposition: params[:download] == "true" ? "attachment" : "inline")
  end

  def create
    return render_error(:forbidden, t("accounts.not_authorized")) unless account_policy.annotate?

    Transaction::AttachmentUpload.new(entry.transaction).call(Array.wrap(params[:attachments]))
    render_details
  end

  def destroy
    return render_error(:forbidden, t("accounts.not_authorized")) unless account_policy.update?

    entry.transaction.purge_attachment(attachment)
    render_details
  end

  private
    def attachment
      entry.transaction.attachments.find(params[:attachment_id])
    end
end
