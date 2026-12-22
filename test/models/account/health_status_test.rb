require "test_helper"

class Account::HealthStatusTest < ActiveSupport::TestCase
  setup do
    @account = accounts(:savings)
  end

  test "a healthy account has no issues" do
    @account.syncs.create!(status: :completed, completed_at: 1.hour.ago)

    assert_empty Account::HealthStatus.new(@account).issues
  end

  test "a failed last sync is an error" do
    @account.syncs.create!(status: :failed, failed_at: 1.hour.ago, error: "Provider timeout")

    issue = Account::HealthStatus.new(@account).issues.sole

    assert_equal :error, issue.severity
    assert_equal I18n.t("accounts.health_status.sync_failed.message"), issue.message
  end

  test "a stale last sync is a warning" do
    @account.syncs.create!(status: :stale, created_at: 2.days.ago)

    issue = Account::HealthStatus.new(@account).issues.sole

    assert_equal I18n.t("accounts.health_status.sync_stale.message"), issue.message
    assert_equal :warning, issue.severity
  end

  # Sync.clean marks it stale only after a day; the header stops showing it as
  # syncing after Sync::VISIBLE_FOR.
  test "a retry whose job was lost after a failure is a stale warning" do
    @account.syncs.create!(status: :failed, failed_at: 2.hours.ago, created_at: 2.hours.ago)
    @account.syncs.create!(status: :pending, created_at: Sync::VISIBLE_FOR.ago - 1.minute)

    issue = Account::HealthStatus.new(@account).issues.sole

    assert_equal I18n.t("accounts.health_status.sync_stale.message"), issue.message
    assert_equal :warning, issue.severity
  end

  test "a sync still running shows no issue" do
    @account.syncs.create!(status: :failed, failed_at: 2.hours.ago, created_at: 2.hours.ago)
    @account.syncs.create!(status: :syncing, created_at: 1.minute.ago)

    assert_empty Account::HealthStatus.new(@account).issues
  end

  test "a sync that went through after a failed one clears the issue" do
    @account.syncs.create!(status: :failed, failed_at: 2.hours.ago, created_at: 2.hours.ago)
    @account.syncs.create!(status: :completed, completed_at: 1.hour.ago, created_at: 1.hour.ago)

    assert_empty Account::HealthStatus.new(@account).issues
  end
end
