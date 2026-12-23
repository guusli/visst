class Api::V1::MerchantsController < Api::V1::BaseController
  def index
    merchants = Current.family.available_merchants_for(Current.user).with_attached_logo.alphabetically

    render json: { merchants: merchants.map { |merchant| merchant_json(merchant) } }
  end
end
