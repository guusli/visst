class Api::V1::TagsController < Api::V1::BaseController
  def index
    render json: { tags: Current.family.tags.alphabetically.map { |tag| tag_json(tag) } }
  end
end
