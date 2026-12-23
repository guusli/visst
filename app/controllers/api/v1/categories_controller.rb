class Api::V1::CategoriesController < Api::V1::BaseController
  before_action :require_member, except: :index
  before_action :require_unlocked, only: %i[create defaults]

  rescue_from Category::Merger::UnauthorizedCategoryError do |error|
    render_error :unprocessable_entity, error.message
  end

  def index
    render json: {
      locked: Current.family.categories_locked?,
      categories: Current.family.categories.alphabetically_by_hierarchy.map { |category| category_json(category) }
    }
  end

  def create
    attributes = { color: Category::COLORS.sample }.merge(requested_changes)
    attributes[:lucide_icon] ||= Category.suggested_icon(attributes[:name])

    render json: category_json(Current.family.categories.create!(attributes)), status: :created
  end

  def update
    category.update!(requested_changes)
    render json: category_json(category)
  end

  def destroy
    category.replace_and_destroy!(replacement(Current.family.categories))
    head :no_content
  end

  def merge
    target, sources = requested_merge(Current.family.categories)
    merger = Category::Merger.new(family: Current.family, target_category: target, source_categories: sources)
    merger.merge!

    render json: { count: merger.merged_count }
  end

  # The categories a new family starts with. Those it already has are kept.
  def defaults
    Current.family.categories.bootstrap!
    index
  end

  private
    def category
      @category ||= Current.family.categories.find(params[:id])
    end

    def require_unlocked
      render_error :unprocessable_entity, t("categories.index.locked_message") if Current.family.categories_locked?
    end

    def requested_changes
      changes = name_and_color
      changes[:lucide_icon] = icon_param if params.key?(:icon)
      changes[:parent_id] = parent_id_param if params.key?(:parent_id)
      changes
    end

    def icon_param
      raise InvalidParam, :icon unless params[:icon].in?([ *Category.icon_codes, "shapes" ])
      params[:icon]
    end

    def parent_id_param
      return if params[:parent_id].nil?
      raise InvalidParam, :parent_id if params[:parent_id] == params[:id]

      Current.family.categories.find_by(id: params[:parent_id].to_s)&.id || raise(InvalidParam, :parent_id)
    end
end
