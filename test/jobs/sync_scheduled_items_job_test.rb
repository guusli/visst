require "test_helper"

class SyncScheduledItemsJobTest < ActiveJob::TestCase
  setup do
    @bank_item = enable_banking_items(:one)
  end

  test "syncs the connections whose schedule is due and advances them" do
    schedule = due_schedule(@bank_item)

    assert_difference -> { @bank_item.syncs.count }, 1 do
      SyncScheduledItemsJob.perform_now
    end

    assert_enqueued_with(job: SyncJob)
    assert_operator schedule.reload.next_run_at, :>, Time.current
  end

  test "does not sync a schedule that is no longer due once locked" do
    due_schedule(@bank_item)
    SyncSchedule.any_instance.stubs(:advance!).returns(false)

    assert_no_difference -> { @bank_item.syncs.count } do
      SyncScheduledItemsJob.perform_now
    end
  end

  test "leaves schedules that are not yet due alone" do
    schedule = @bank_item.create_sync_schedule!(interval_minutes: 720)

    assert_no_difference -> { @bank_item.syncs.count } do
      SyncScheduledItemsJob.perform_now
    end

    assert_equal schedule.next_run_at, schedule.reload.next_run_at
  end

  # A connection on its way out, or otherwise outside the class's `syncable`
  # scope, is skipped the same way the daily family sync skips it.
  test "skips connections the provider no longer syncs" do
    schedule = due_schedule(@bank_item)
    @bank_item.update_column(:scheduled_for_deletion, true)

    assert_no_difference -> { @bank_item.syncs.count } do
      SyncScheduledItemsJob.perform_now
    end

    assert_operator schedule.reload.next_run_at, :>, Time.current
  end

  test "drops a schedule whose connection is gone" do
    schedule = due_schedule(@bank_item)
    schedule.update_columns(syncable_id: SecureRandom.uuid)

    SyncScheduledItemsJob.perform_now

    assert_not SyncSchedule.exists?(schedule.id)
  end

  test "drops a schedule whose provider no longer exists" do
    schedule = due_schedule(@bank_item)
    schedule.update_columns(syncable_type: "RetiredProviderItem")

    assert_nothing_raised { SyncScheduledItemsJob.perform_now }

    assert_not SyncSchedule.exists?(schedule.id)
  end

  test "keeps going when one connection fails to sync, and records the failure for support" do
    due_schedule(@bank_item)
    other = create_enable_banking_item(family: @bank_item.family)
    due_schedule(other)
    EnableBankingItem.any_instance.stubs(:sync_later).raises(StandardError, "boom").then.returns(true)

    assert_difference -> { DebugLogEntry.count }, 1 do
      assert_nothing_raised { SyncScheduledItemsJob.perform_now }
    end

    entry = DebugLogEntry.order(:created_at).last
    failed = [ @bank_item, other ].find { |item| item.id == entry.metadata["syncable_id"] }
    assert_equal [ "provider_sync", "error", "SyncScheduledItemsJob", "enable_banking" ], [ entry.category, entry.level, entry.source, entry.provider_key ]
    assert_equal @bank_item.family, entry.family
    assert SyncSchedule.all.none? { |schedule| schedule.next_run_at.past? }
    assert_equal({ "syncable_type" => "EnableBankingItem", "syncable_id" => failed.id, "error_class" => "StandardError" }, entry.metadata)
  end

  private
    def due_schedule(item)
      item.create_sync_schedule!(interval_minutes: 15).tap do |schedule|
        schedule.update_column(:next_run_at, 1.minute.ago)
      end
    end
end
