require "test_helper"

class Family::SyncerTest < ActiveSupport::TestCase
  include ActiveJob::TestHelper
  setup do
    @family = families(:dylan_family)
  end

  test "syncs provider items and manual accounts" do
    family_sync = syncs(:family)
    create_enable_banking_item(family: @family)

    manual_accounts_count = @family.accounts.manual.count
    syncer = Family::Syncer.new(@family)

    Account.any_instance
           .expects(:sync_later)
           .with(parent_sync: family_sync, window_start_date: nil, window_end_date: nil)
           .times(manual_accounts_count)

    syncable_item_associations.each do |association|
      association.klass.any_instance
                 .expects(:sync_later)
                 .with(parent_sync: family_sync, window_start_date: nil, window_end_date: nil)
                 .times(@family.public_send(association.name).syncable.count)
    end

    syncer.perform_sync(family_sync)

    assert_equal "completed", family_sync.reload.status
  end

  # Merchants whose website arrived before Brandfetch was
  # configured get their logo on the next sync.
  test "backfills provider merchant logos after sync" do
    @family.expects(:backfill_provider_merchant_logos).once

    Family::Syncer.new(@family).perform_post_sync
  end

  test "a logo backfill failure does not stop new transactions from being categorized" do
    ProviderMerchant.stubs(:backfill_logos).raises(StandardError, "boom")

    assert_enqueued_with(job: CategorizeTransactionsJob, args: [ @family ]) do
      Family::Syncer.new(@family).perform_post_sync
    end
  end

  private
    def syncable_item_associations
      Family.reflect_on_all_associations(:has_many).select do |association|
        association.name.to_s.end_with?("_items") &&
          association.klass.included_modules.include?(Syncable)
      rescue NameError
        false
      end
    end
end
