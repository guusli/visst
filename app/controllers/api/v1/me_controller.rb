class Api::V1::MeController < Api::V1::BaseController
  def show
    user = Current.user

    render json: {
      id: user.id,
      name: user.display_name,
      email: user.email,
      role: user.role,
      default_period: user.default_period,
      theme: user.theme || "system",
      family: Current.family.slice(:id, :name, :currency),
      csrf_token: form_authenticity_token
    }
  end
end
