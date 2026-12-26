require "test_helper"
require "ostruct"

# The cron jobs the Go server owns (GO_JOBS=1) stay disabled in sidekiq-cron:
# Go lists them in CronScheduler::GO_OWNED_KEY.
class CronSchedulerTest < ActiveSupport::TestCase
  setup do
    Setting.stubs(:auto_sync_enabled?).returns(true)
    Setting.stubs(:auto_sync_time).returns("02:22")
    Setting.stubs(:auto_sync_timezone).returns("UTC")
  end

  test "creates the job disabled while the Go server owns it" do
    AutoSyncScheduler.stubs(:owned_by_go?).with(AutoSyncScheduler::JOB_NAME).returns(true)
    Sidekiq::Cron::Job.expects(:create).with(has_entries(name: AutoSyncScheduler::JOB_NAME, status: "disabled"))
      .returns(OpenStruct.new(valid?: true))

    AutoSyncScheduler.sync!
  end

  test "leaves the status alone when Go does not own the job" do
    AutoSyncScheduler.stubs(:owned_by_go?).with(AutoSyncScheduler::JOB_NAME).returns(false)
    Sidekiq::Cron::Job.expects(:create).with { |attributes| !attributes.key?(:status) }.returns(OpenStruct.new(valid?: true))

    AutoSyncScheduler.sync!
  end

  test "owned_by_go? reads Go's hash in Sidekiq's Redis" do
    name = "cron_scheduler_test_#{SecureRandom.hex(4)}"
    assert_not CronScheduler.owned_by_go?(name)

    Sidekiq.redis { |conn| conn.call("HSET", CronScheduler::GO_OWNED_KEY, name, "enabled") }
    assert CronScheduler.owned_by_go?(name)
  ensure
    Sidekiq.redis { |conn| conn.call("HDEL", CronScheduler::GO_OWNED_KEY, name) }
  end

  test "disable_go_owned_jobs! disables the enabled jobs Go owns" do
    owned = OpenStruct.new(enabled?: true)
    owned.expects(:disable!)
    already_disabled = OpenStruct.new(enabled?: false)
    already_disabled.expects(:disable!).never
    CronScheduler.stubs(:go_owned_job_names).returns(%w[clean_syncs clean_sessions gone])
    Sidekiq::Cron::Job.stubs(:find).with("clean_syncs").returns(owned)
    Sidekiq::Cron::Job.stubs(:find).with("clean_sessions").returns(already_disabled)
    Sidekiq::Cron::Job.stubs(:find).with("gone").returns(nil)

    CronScheduler.disable_go_owned_jobs!
  end

  test "disable_go_owned_jobs! touches nothing when Go owns no job" do
    CronScheduler.stubs(:go_owned_job_names).returns([])
    Sidekiq::Cron::Job.expects(:find).never

    CronScheduler.disable_go_owned_jobs!
  end
end
