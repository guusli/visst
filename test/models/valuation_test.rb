require "test_helper"

class ValuationTest < ActiveSupport::TestCase
  test "keeps the manual name on a manual account and the anchor names on a linked one" do
    assert_equal "Manual balance update",
      Valuation.new(kind: "reconciliation").display_name(Entry.new(name: "Manual balance update", account: accounts(:depository)))
    assert_equal "Current balance",
      Valuation.new(kind: "current_anchor").display_name(Entry.new(name: "Current balance", account: accounts(:connected)))
  end
end
