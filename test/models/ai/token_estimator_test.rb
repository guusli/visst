require "test_helper"

class Ai::TokenEstimatorTest < ActiveSupport::TestCase
  test "estimate is zero for nil or empty" do
    assert_equal 0, Ai::TokenEstimator.estimate(nil)
    assert_equal 0, Ai::TokenEstimator.estimate("")
    assert_equal 0, Ai::TokenEstimator.estimate([])
  end

  test "estimate applies chars/4 with safety factor for strings" do
    # 100 chars / 4 = 25 tokens, × 1.25 safety factor, ceil = 32
    assert_equal 32, Ai::TokenEstimator.estimate("a" * 100)
  end

  test "estimate sums across arrays" do
    # Use lengths that avoid ceil rounding drift: 80 chars → 20 tokens → 25.0 ceil → 25.
    string_estimate = Ai::TokenEstimator.estimate("a" * 80)
    array_estimate  = Ai::TokenEstimator.estimate([ "a" * 80, "a" * 80 ])

    assert_equal string_estimate * 2, array_estimate
  end

  test "estimate serializes hashes via JSON" do
    hash = { role: "assistant", content: "hi" }
    # {"role":"assistant","content":"hi"} => 35 chars / 4 × 1.25 ceil = 11
    assert_equal 11, Ai::TokenEstimator.estimate(hash)
  end

  test "estimate handles nested structures" do
    nested = [ { role: "user", content: "hello" }, { role: "assistant", content: "world" } ]
    # Each hash gets JSON-serialized and summed
    expected = nested.sum { |h| Ai::TokenEstimator.estimate(h) }
    assert_equal expected, Ai::TokenEstimator.estimate(nested)
  end

  test "estimate coerces unknown types via to_s" do
    assert Ai::TokenEstimator.estimate(12345) > 0
    assert Ai::TokenEstimator.estimate(:symbol) > 0
  end
end
