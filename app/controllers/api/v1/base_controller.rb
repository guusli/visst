# Base of the JSON API in docs/api/openapi.yml. It skips ApplicationController
# because that answers with redirects and flash messages.
class Api::V1::BaseController < ActionController::Base
  class InvalidParam < StandardError; end

  # Listed after Localize so it runs before it: the time zone needs the user.
  include Localize, Authentication, CodespacesForgeryProtection, Pagy::Backend

  rescue_from ActionController::InvalidAuthenticityToken do
    render_error :forbidden, t("api.errors.invalid_csrf_token")
  end
  rescue_from ActiveRecord::RecordNotFound do
    render_error :not_found, t("api.errors.not_found")
  end
  rescue_from ActiveRecord::RecordInvalid do |error|
    render_error :unprocessable_entity, error.record.errors.full_messages.to_sentence
  end
  # A number with more digits than its column holds.
  rescue_from ActiveRecord::RangeError do
    render_error :unprocessable_entity, t("api.errors.number_too_large")
  end
  rescue_from InvalidParam do |error|
    render_error :unprocessable_entity, t("api.errors.invalid_param", param: error.message)
  end

  private
    def authenticate_user!
      Current.session = find_session_by_cookie
      render_error :unauthorized, t("api.errors.unauthenticated") unless Current.user
    end

    def render_error(status, message)
      render json: { error: message }, status: status
    end

    def date_param(name)
      Date.iso8601(params[name]) if params[name].present?
    rescue Date::Error, TypeError
      raise InvalidParam, name
    end

    # A list filter; anything outside `allowed` is refused, since ignoring it
    # would return more than was asked for.
    def list_param(name, allowed: nil)
      return [] if params[name].blank?

      values = params[name]
      valid = values.is_a?(Array) && values.all?(String) && (allowed.nil? || (values - allowed).empty?)
      raise InvalidParam, name unless valid

      values.uniq
    end

    def amount_param(name, values = params)
      raise InvalidParam, name unless values[name].to_s.match?(/\A-?\d{1,15}(\.\d{1,4})?\z/)
      values[name].to_d
    end

    def boolean_param(name)
      raise InvalidParam, name unless params[name].in?([ true, false ])
      params[name]
    end

    def text_param(name, values = params)
      raise InvalidParam, name unless values[name].is_a?(String)
      values[name]
    end

    def positive_integer_param(name, default:)
      return default if params[name].blank?

      value = Integer(params[name], 10, exception: false) if params[name].is_a?(String)
      raise InvalidParam, name unless value&.positive?
      value
    end

    def per_page
      limit = positive_integer_param(:per_page, default: 50)
      raise InvalidParam, :per_page unless limit.in?(User::TRANSACTIONS_PER_PAGE_OPTIONS)
      limit
    end

    # Unlike the Rails pages this doesn't save the period as the user's
    # default, and refuses a bad one instead of falling back.
    def requested_period
      start_date, end_date = date_param(:start_date), date_param(:end_date)
      return Period.for_family(params[:period].presence || Current.user.default_period, Current.family) unless start_date || end_date

      raise InvalidParam, :start_date unless start_date && end_date && start_date <= end_date
      Period.custom(start_date: start_date, end_date: end_date)
    rescue Period::InvalidKeyError
      raise InvalidParam, :period
    end

    def pagination_json(pagy)
      { page: pagy.page, per_page: pagy.limit, total_pages: pagy.pages, total_count: pagy.count }
    end

    def period_json(period)
      { key: period.key, start_date: period.start_date, end_date: period.end_date }
    end

    def money(amount)
      format("%.4f", amount || 0)
    end

    def category_json(category)
      category.slice(:id, :name, :color, :parent_id).merge(icon: category.lucide_icon)
    end

    def tag_json(tag)
      { id: tag.id, name: tag.name, color: tag.color || Tag::UNCATEGORIZED_COLOR }
    end

    def merchant_json(merchant)
      merchant && {
        id: merchant.id,
        name: merchant.name,
        logo_url: Setting.transform_brand_fetch_url(merchant.logo_url.presence)
      }
    end
end
