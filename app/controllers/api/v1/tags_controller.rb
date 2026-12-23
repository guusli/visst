class Api::V1::TagsController < Api::V1::BaseController
  before_action :require_member, except: :index

  def index
    render json: { tags: Current.family.tags.alphabetically.map { |tag| tag_json(tag) } }
  end

  def create
    tag = Current.family.tags.create!({ color: Tag::COLORS.sample }.merge(name_and_color))
    render json: tag_json(tag), status: :created
  end

  def update
    tag.update!(name_and_color)
    render json: tag_json(tag)
  end

  def destroy
    tag.replace_and_destroy!(replacement(Current.family.tags))
    head :no_content
  end

  private
    def tag
      @tag ||= Current.family.tags.find(params[:id])
    end
end
