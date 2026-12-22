# Base for a resource's query object (Category::Search).
#
# - The caller passes the already-authorised relation, so a search can only
#   narrow it.
# - Filters are typed attributes, already parsed by the caller. nil means the
#   filter is off; an undeclared filter raises
#   ActiveModel::UnknownAttributeError.
# - One public method, `<plural>_scope`, returns the filtered relation with no
#   ordering, includes or pagination.
module ScopedSearch
  extend ActiveSupport::Concern

  include ActiveModel::Model
  include ActiveModel::Attributes

  def initialize(scope, filters: {})
    @scope = scope
    super(filters)
  end

  private
    attr_reader :scope

    # `column` between `from` and `to`, both inclusive; a nil bound is open and
    # two nil bounds leave the relation as it is. `column` may be qualified
    # ("entries.date").
    def within_range(relation, column, from, to)
      return relation if from.nil? && to.nil?

      relation.where(column => from..to)
    end
end
