class Rule::ConditionFilter::TransactionName < Rule::ConditionFilter
  # The name lives on entries, so the join has to exist before apply runs.
  def prepare(scope)
    scope.with_entry
  end

  def apply(scope, operator, value)
    scope.where(build_sanitized_where_condition("entries.name", operator, value))
  end
end
