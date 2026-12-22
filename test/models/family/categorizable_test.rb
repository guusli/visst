require "test_helper"

class Family::CategorizableTest < ActiveSupport::TestCase
  include EntriesTestHelper, ActiveJob::TestHelper

  setup do
    @family = families(:dylan_family)
    @entry = create_transaction(account: accounts(:depository), name: "ICA Kvantum")
    Provider::Openai.stubs(:configured?).returns(true)
  end

  test "new transactions go to AI when it is set up and an admin turned it on" do
    @family.categorize_new_transactions

    job = enqueued_jobs.find { |queued| queued["job_class"] == "AutoCategorizeJob" }
    assert_includes job["arguments"].last, @entry.entryable_id
  end

  test "nothing goes to AI without an admin's consent" do
    @family.users.where(role: %w[admin super_admin]).update_all(ai_enabled: false)

    assert_no_enqueued_jobs(only: AutoCategorizeJob) { @family.categorize_new_transactions }
  end

  test "nothing goes to AI before it is set up" do
    Provider::Openai.stubs(:configured?).returns(false)

    assert_no_enqueued_jobs(only: AutoCategorizeJob) { @family.categorize_new_transactions }
  end

  test "queues only uncategorized transactions no one has locked" do
    locked = create_transaction(account: accounts(:depository), name: "Locked")
    locked.transaction.lock_attr!(:category_id)
    categorized = create_transaction(account: accounts(:depository), name: "Done", category: categories(:food_and_drink))
    entries = @family.entries.where(id: [ @entry.id, locked.id, categorized.id ])

    assert_enqueued_with(job: AutoCategorizeJob, args: [ @family, [ @entry.entryable_id ] ]) do
      assert_equal 1, @family.auto_categorize_entries_later(entries)
    end
  end
end
