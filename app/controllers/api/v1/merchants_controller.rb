# The family's own merchants, and those bank sync or AI put on transactions.
# The latter are shared between families, so changing one makes an own copy.
class Api::V1::MerchantsController < Api::V1::BaseController
  before_action :require_member, except: :index

  def index
    merchants = Current.family.available_merchants_for(Current.user).with_attached_logo.alphabetically
    manageable_ids = manageable.pluck(:id).to_set

    render json: {
      merchants: merchants.map { |merchant| merchant_json(merchant) },
      removed_ids: merchants.map(&:id).reject { |id| manageable_ids.include?(id) }
    }
  end

  def create
    render json: merchant_json(Current.family.merchants.create!(requested_changes)), status: :created
  end

  def update
    changes = requested_changes

    if own?
      merchant.update!(changes)
    elsif changes.any? { |field, value| value.presence != merchant.public_send(field).presence }
      @merchant = merchant.convert_to_family_merchant_for(Current.family, changes)
    end
    render json: merchant_json(merchant)
  end

  def destroy
    own? ? merchant.destroy! : merchant.unlink_from_family(Current.family)
    head :no_content
  end

  def merge
    target, sources = requested_merge(manageable)
    merger = Merchant::Merger.new(family: Current.family, target_merchant: target, source_merchants: sources)
    merger.merge!

    render json: { count: merger.merged_count }
  end

  def update_logo
    return render_error(:unprocessable_entity, t("api.errors.not_own_merchant")) unless own?
    raise InvalidParam, :logo unless params[:logo].is_a?(ActionDispatch::Http::UploadedFile)

    merchant.update!(logo: params[:logo])
    render json: merchant_json(merchant)
  end

  def destroy_logo
    return render_error(:unprocessable_entity, t("api.errors.not_own_merchant")) unless own?

    merchant.update!(remove_logo: true)
    render json: merchant_json(merchant)
  end

  private
    def merchant
      @merchant ||= manageable.find(params[:id])
    end

    def own?
      merchant.is_a?(FamilyMerchant)
    end

    def manageable
      ids = Current.family.merchants.pluck(:id) + Current.family.assigned_merchants_for(Current.user).pluck(:id)
      Merchant.where(id: ids.uniq)
    end

    def requested_changes
      changes = name_and_color
      changes[:website_url] = params[:website_url].nil? ? nil : text_param(:website_url).strip.presence if params.key?(:website_url)
      changes
    end
end
