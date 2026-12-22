class Api::V1::CategoriesController < Api::V1::BaseController
  def index
    render json: { categories: Current.family.categories.alphabetically_by_hierarchy.map { |category| category_json(category) } }
  end
end
