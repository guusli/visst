require "test_helper"

class SyncCleanerJobTest < ActiveSupport::TestCase
  test "marks syncs lost with their worker as stale" do
    sync = accounts(:depository).syncs.create!(status: "syncing", created_at: 2.days.ago)

    SyncCleanerJob.perform_now

    assert_equal "stale", sync.reload.status
  end

  test "a failing sweep is reported, not raised" do
    Sync.stubs(:clean).raises(StandardError, "sweep failed")
    Sentry.expects(:capture_exception).once

    assert_nothing_raised { SyncCleanerJob.perform_now }
  end
end
