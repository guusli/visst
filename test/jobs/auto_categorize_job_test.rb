require "test_helper"

class AutoCategorizeJobTest < ActiveJob::TestCase
  setup { @family = families(:dylan_family) }

  test "categorizes one batch and queues the rest" do
    Provider::Openai.stubs(:items_per_call).returns(2)
    categorizer = mock(auto_categorize: 2)
    Family::AutoCategorizer.expects(:new).with(@family, transaction_ids: %w[a b]).returns(categorizer)

    assert_enqueued_with(job: AutoCategorizeJob, args: [ @family, %w[c] ]) do
      AutoCategorizeJob.perform_now(@family, %w[a b c])
    end
  end

  test "retries an outage" do
    fails_with Provider::Openai::RetryableError.new("503")

    assert_enqueued_with(job: AutoCategorizeJob) { AutoCategorizeJob.perform_now(@family, %w[a]) }
  end

  test "gives up on a refused key and logs why" do
    fails_with Provider::Openai::Error.new("401: bad key")

    assert_no_enqueued_jobs { AutoCategorizeJob.perform_now(@family, %w[a]) }

    entry = DebugLogEntry.where(family: @family, source: "AutoCategorizeJob").sole
    assert_equal "error", entry.level
    assert_includes entry.message, "401: bad key"
  end

  private
    def fails_with(error)
      Family::AutoCategorizer.any_instance.stubs(:auto_categorize).raises(error)
    end
end
