require "test_helper"
require "concurrent"

class UserTest < ActiveSupport::TestCase
  include ActiveJob::TestHelper

  uses_transaction :test_first_user_role_lock_makes_concurrent_family_creators_deterministic,
    :"test_verify_otp?_claim_otp_time_step!_lets_only_one_of_two_racing_connections_claim_a_step"

  def setup
    @user = users(:family_admin)
  end

  def teardown
    clear_enqueued_jobs
    clear_performed_jobs
  end

  test "should be valid" do
    assert @user.valid?, @user.errors.full_messages.to_sentence
  end

  test "every new password must meet the complexity rules" do
    @user.password = "password"
    assert_not @user.valid?
    assert_equal %i[missing_case missing_number missing_special], @user.errors.details[:password].map { |detail| detail[:error] }

    @user.password = "NewSecure1!"
    assert @user.valid?, @user.errors.full_messages.to_sentence
  end

  test "a stored password is not re-checked when other attributes change" do
    user = User.find(@user.id)
    user.first_name = "Renamed"

    assert user.valid?, user.errors.full_messages.to_sentence
  end

  test "a new password longer than 72 bytes is rejected" do
    @user.password = "Aa1!" + "a" * 69

    assert_not @user.valid?
    assert_equal [ :too_long ], @user.errors.details[:password].map { |detail| detail[:error] }
    assert_match(/maximum is 72 bytes/, @user.errors.full_messages.to_sentence)

    @user.password = "Aa1!" + "a" * 68
    assert @user.valid?, @user.errors.full_messages.to_sentence
  end

  test "find_by_email_with_legacy_fallback matches encrypted and legacy plaintext email rows" do
    assert_equal @user, User.find_by_email_with_legacy_fallback(" #{@user.email.upcase} ")

    email = store_legacy_plaintext_email(@user)

    assert_equal @user, User.find_by_email_with_legacy_fallback(email.upcase)
    assert_nil User.find_by_email_with_legacy_fallback("")
    assert_nil User.find_by_email_with_legacy_fallback("missing@example.com")
  end

  test "authenticate_by_email checks the password for legacy plaintext email rows" do
    email = store_legacy_plaintext_email(@user)

    assert_equal @user, User.authenticate_by_email(email: email, password: user_password_test)
    assert_nil User.authenticate_by_email(email: email, password: "wrong")
    assert_nil User.authenticate_by_email(email: "missing@example.com", password: user_password_test)
  end

  test "authenticate_by_email uses authenticate_by for encrypted rows and unknown emails" do
    User.expects(:authenticate_by).with(email: @user.email, password: "wrong").returns(nil)
    assert_nil User.authenticate_by_email(email: @user.email, password: "wrong")

    User.expects(:authenticate_by).with(email: "missing@example.com", password: "x").returns(nil)
    assert_nil User.authenticate_by_email(email: "missing@example.com", password: "x")
  end

  test "find_by_email_with_legacy_fallback does not match a row by its stored ciphertext" do
    ciphertext = User.connection.select_value(
      User.sanitize_sql([ "SELECT email FROM users WHERE id = ?", @user.id ])
    )

    assert_nil User.find_by_email_with_legacy_fallback(ciphertext)
    assert_nil User.authenticate_by_email(email: ciphertext, password: user_password_test)
  end

  test "email uniqueness covers legacy plaintext email rows" do
    email = store_legacy_plaintext_email(@user)

    duplicate = User.new(
      family: @user.family,
      email: " #{email.upcase} ",
      password: user_password_test,
      password_confirmation: user_password_test
    )

    assert_not duplicate.valid?
    assert duplicate.errors.of_kind?(:email, :taken)
  end

  test "a legacy plaintext email row stays valid on its own" do
    store_legacy_plaintext_email(@user)

    assert User.find(@user.id).valid?
  end

  test "authenticate_by_email rejects a blank password for legacy plaintext email rows" do
    email = store_legacy_plaintext_email(@user)
    @user.update_column(:password_digest, BCrypt::Password.create(""))

    assert_nil User.authenticate_by_email(email: email, password: "")
    assert_nil User.authenticate_by_email(email: email, password: nil)
  end

  test "authenticate_by_email accepts a whitespace-only password like authenticate_by" do
    email = store_legacy_plaintext_email(@user)
    @user.update_column(:password_digest, BCrypt::Password.create("        "))

    assert_equal @user, User.authenticate_by_email(email: email, password: "        ")
  end

  # email
  test "email must be present" do
    potential_user = User.new(
      email: "david@davidbowie.com",
      password_digest: BCrypt::Password.create("password"),
      first_name: "David",
      last_name: "Bowie"
    )
    potential_user.email = "     "
    assert_not potential_user.valid?
  end

  test "has email address" do
    assert_equal "bob@bobdylan.com", @user.email
  end

  test "can update email" do
    @user.update(email: "new_email@example.com")
    assert_equal "new_email@example.com", @user.email
  end

  test "email addresses must be unique" do
    duplicate_user = @user.dup
    duplicate_user.email = @user.email.upcase
    @user.save
    assert_not duplicate_user.valid?
  end

  test "email address is normalized" do
    @user.update!(email: " UNIQUE-User@ExAMPle.CoM ")
    assert_equal "unique-user@example.com", @user.reload.email
  end

  test "display name" do
    user = User.new(email: "user@example.com")
    assert_equal "user@example.com", user.display_name
    user.first_name = "Bob"
    assert_equal "Bob", user.display_name
    user.last_name = "Dylan"
    assert_equal "Bob Dylan", user.display_name
  end

  test "initial" do
    user = User.new(email: "user@example.com")
    assert_equal "U", user.initial
    user.first_name = "Bob"
    assert_equal "B", user.initial
    user.first_name = nil
    user.last_name = "Dylan"
    assert_equal "D", user.initial
  end

  test "names are normalized" do
    @user.update!(first_name: "", last_name: "")
    assert_nil @user.first_name
    assert_nil @user.last_name

    @user.update!(first_name: " Bob ", last_name: " Dylan ")
    assert_equal "Bob", @user.first_name
    assert_equal "Dylan", @user.last_name
  end

  test "ensure_webauthn_id! generates a stable credential user handle" do
    user = users(:family_member)
    assert_nil user.webauthn_id

    webauthn_id = user.ensure_webauthn_id!

    assert webauthn_id.present?
    assert_equal webauthn_id, user.reload.ensure_webauthn_id!
  end

  test "ai_available? returns true when openai access token set in settings" do
    Rails.application.config.app_mode.stubs(:self_hosted?).returns(true)
    previous = Setting.openai_access_token
    with_env_overrides OPENAI_ACCESS_TOKEN: nil, EXTERNAL_ASSISTANT_URL: nil, EXTERNAL_ASSISTANT_TOKEN: nil, EXTERNAL_ASSISTANT_MODEL: nil do
      Setting.openai_access_token = nil
      assert_not @user.ai_available?

      Setting.openai_access_token = "token"
      assert @user.ai_available?
    end
  ensure
    Setting.openai_access_token = previous
  end

  test "update_dashboard_preferences handles concurrent updates atomically" do
    @user.update!(preferences: {})

    # Simulate concurrent updates from multiple requests
    # Each thread collapses a different section simultaneously
    threads = []
    sections = %w[net_worth_chart outflows_donut cashflow_sankey balance_sheet]

    sections.each_with_index do |section, index|
      threads << Thread.new do
        # Small staggered delays to increase chance of race conditions
        sleep(index * 0.01)

        # Each thread loads its own instance and updates
        user = User.find(@user.id)
        user.update_dashboard_preferences({
          "collapsed_sections" => { section => true }
        })
      end
    end

    # Wait for all threads to complete
    threads.each(&:join)

    # Verify all updates persisted (no data loss from race conditions)
    @user.reload
    sections.each do |section|
      assert @user.dashboard_section_collapsed?(section),
        "Expected #{section} to be collapsed, but it was not. " \
        "Preferences: #{@user.preferences.inspect}"
    end

    # Verify all sections are in the preferences hash
    assert_equal sections.sort,
      @user.preferences.dig("collapsed_sections")&.keys&.sort,
      "Expected all sections to be in preferences"
  end

  test "update_dashboard_preferences merges nested hashes correctly" do
    @user.update!(preferences: {})

    # First update: collapse net_worth
    @user.update_dashboard_preferences({
      "collapsed_sections" => { "net_worth_chart" => true }
    })
    @user.reload

    assert @user.dashboard_section_collapsed?("net_worth_chart")
    assert_not @user.dashboard_section_collapsed?("outflows_donut")

    # Second update: collapse outflows (should preserve net_worth)
    @user.update_dashboard_preferences({
      "collapsed_sections" => { "outflows_donut" => true }
    })
    @user.reload

    assert @user.dashboard_section_collapsed?("net_worth_chart"),
      "First collapsed section should still be collapsed"
    assert @user.dashboard_section_collapsed?("outflows_donut"),
      "Second collapsed section should be collapsed"
  end

  test "update_dashboard_preferences handles section_order updates" do
    @user.update!(preferences: {})

    # Set initial order
    new_order = %w[outflows_donut net_worth_chart cashflow_sankey balance_sheet]
    @user.update_dashboard_preferences({ "section_order" => new_order })
    @user.reload

    assert_equal new_order, @user.dashboard_section_order
  end

  test "update_dashboard_section_hidden hides and re-adds a section without touching other preferences" do
    @user.update!(preferences: { "section_order" => %w[balance_sheet net_worth_chart] })
    assert_equal [], @user.dashboard_hidden_sections

    @user.update_dashboard_section_hidden("net_worth_chart", true)
    @user.update_dashboard_section_hidden("net_worth_chart", true)
    @user.update_dashboard_section_hidden("balance_sheet", true)
    assert_equal %w[net_worth_chart balance_sheet], @user.reload.dashboard_hidden_sections

    @user.update_dashboard_section_hidden("net_worth_chart", false)
    assert_equal %w[balance_sheet], @user.reload.dashboard_hidden_sections
    assert_equal %w[balance_sheet net_worth_chart], @user.dashboard_section_order
  end

  test "update_dashboard_preferences keeps a hidden section's place when the rest are reordered" do
    @user.update!(preferences: {
      "section_order" => %w[cashflow_sankey net_worth_chart balance_sheet outflows_donut],
      "hidden_sections" => %w[net_worth_chart]
    })

    @user.update_dashboard_preferences({ "section_order" => %w[outflows_donut cashflow_sankey balance_sheet] })

    assert_equal %w[outflows_donut cashflow_sankey net_worth_chart balance_sheet], @user.reload.dashboard_section_order
  end

  test "dashboard_section_height returns stored preset or nil" do
    @user.update!(preferences: {})
    assert_nil @user.dashboard_section_height("net_worth_chart")

    @user.update_dashboard_preferences({
      "dashboard_section_layout" => { "net_worth_chart" => { "height" => "tall" } }
    })
    @user.reload

    assert_equal "tall", @user.dashboard_section_height("net_worth_chart")
    assert_nil @user.dashboard_section_height("balance_sheet")
  end

  test "dashboard_section_width returns stored col_span or nil" do
    @user.update!(preferences: {})
    assert_nil @user.dashboard_section_width("cashflow_sankey")

    @user.update_dashboard_preferences({
      "dashboard_section_layout" => { "cashflow_sankey" => { "col_span" => "single" } }
    })

    assert_equal "single", @user.reload.dashboard_section_width("cashflow_sankey")
  end

  test "dashboard_section_layout merges width and height without clobbering" do
    @user.update!(preferences: {})

    @user.update_dashboard_preferences({
      "dashboard_section_layout" => { "net_worth_chart" => { "height" => "tall" } }
    })
    @user.update_dashboard_preferences({
      "dashboard_section_layout" => { "net_worth_chart" => { "col_span" => "full" } }
    })
    @user.reload

    assert_equal "tall", @user.dashboard_section_height("net_worth_chart")
    assert_equal "full", @user.dashboard_section_width("net_worth_chart")
  end

  test "handles missing nested keys in preferences for collapsed sections" do
    @user.update!(preferences: { "section_order" => %w[cashflow] })

    # Should return false when collapsed_sections key is missing entirely
    assert_not @user.dashboard_section_collapsed?("net_worth_chart"),
      "Should return false when collapsed_sections key is missing"

    # Should return false when section_key is missing from collapsed_sections
    @user.update!(preferences: { "collapsed_sections" => {} })
    assert_not @user.dashboard_section_collapsed?("net_worth_chart"),
      "Should return false when section key is missing from collapsed_sections"
  end

  # Default account for transactions
  test "default_account_for_transactions returns account when active and manual" do
    account = accounts(:depository)
    @user.update!(default_account: account)
    assert_equal account, @user.default_account_for_transactions
  end

  test "default_account_for_transactions returns nil when account is disabled" do
    account = accounts(:depository)
    @user.update!(default_account: account)
    account.disable!
    assert_nil @user.default_account_for_transactions
  end

  test "default_account_for_transactions returns nil when account is linked" do
    account = accounts(:depository)
    @user.update!(default_account: account)
    bank_account = create_enable_banking_account(item: enable_banking_items(:one))
    AccountProvider.create!(account: account, provider: bank_account)
    account.reload
    assert_nil @user.default_account_for_transactions
  end

  test "default_account_for_transactions returns nil when no default set" do
    assert_nil @user.default_account_for_transactions
  end

  test "transfer_to_family! clears a shared default account" do
    user = users(:family_member)
    user.update!(role: "admin", default_account: accounts(:depository))

    new_family = Family.create!(name: "Transferred Family")

    user.transfer_to_family!(new_family, role: "admin")

    user.reload

    assert_equal new_family, user.family
    assert_nil user.default_account_id
    assert_nil user.default_account_for_transactions
  end

  test "transfer_to_family! moves owned account provider items" do
    user = users(:family_member)
    source_family = user.family
    new_family = Family.create!(name: "Transferred Provider Family")
    account = Account.create!(family: source_family, owner: user, name: "Synced Checking", balance: 100, currency: "USD", accountable: Depository.new)
    bank_item = create_enable_banking_item(family: source_family)
    bank_account = create_enable_banking_account(item: bank_item, name: "Transfer Checking", currency: "USD", current_balance: 100)
    AccountProvider.create!(account: account, provider: bank_account)

    user.transfer_to_family!(new_family, role: "admin")

    assert_equal new_family, user.reload.family
    assert_equal new_family, account.reload.family
    assert_equal new_family, bank_item.reload.family
  end

  test "transfer_to_family! rejects provider items linked to accounts outside the transfer" do
    user = users(:family_member)
    other_user = users(:family_admin)
    source_family = user.family
    new_family = Family.create!(name: "Rejected Provider Family")
    moved_account = Account.create!(family: source_family, owner: user, name: "Moved Synced", balance: 100, currency: "USD", accountable: Depository.new)
    remaining_account = Account.create!(family: source_family, owner: other_user, name: "Remaining Synced", balance: 200, currency: "USD", accountable: Depository.new)
    bank_item = create_enable_banking_item(family: source_family)
    moved_plaid_account = create_enable_banking_account(item: bank_item, name: "Moved Checking", currency: "USD", current_balance: 100)
    remaining_plaid_account = create_enable_banking_account(item: bank_item, name: "Remaining Checking", currency: "USD", current_balance: 200)
    AccountProvider.create!(account: moved_account, provider: moved_plaid_account)
    AccountProvider.create!(account: remaining_account, provider: remaining_plaid_account)

    error = assert_raises(ActiveRecord::RecordInvalid) do
      user.transfer_to_family!(new_family, role: "admin")
    end

    assert_includes error.record.errors[:base], I18n.t("activerecord.errors.models.user.attributes.base.provider_item_has_other_accounts")
    assert_equal source_family, user.reload.family
    assert_equal source_family, moved_account.reload.family
    assert_equal source_family, bank_item.reload.family
  end

  test "only a super admin manages instance settings when the instance hosts several families" do
    assert Family.count > 1

    assert users(:sure_support_staff).manages_instance_settings?
    assert_not users(:family_admin).manages_instance_settings?
    assert_not users(:family_member).manages_instance_settings?

    Rails.configuration.stubs(:app_mode).returns("self_hosted".inquiry)
    assert_not users(:family_admin).manages_instance_settings?
  end

  test "the admins of the only family on a self-hosted instance manage instance settings" do
    Family.stubs(:limit).returns(stub(count: 1))

    Rails.configuration.stubs(:app_mode).returns("self_hosted".inquiry)
    assert users(:family_admin).manages_instance_settings?
    assert_not users(:family_member).manages_instance_settings?

    Rails.configuration.stubs(:app_mode).returns("managed".inquiry)
    assert_not users(:family_admin).manages_instance_settings?
  end

  # First user role assignment tests
  test "role_for_new_family_creator returns super_admin when no users exist" do
    # Delete all users to simulate fresh instance
    User.connection.disable_referential_integrity { User.delete_all }

    assert_equal :super_admin, User.role_for_new_family_creator
  end

  test "role_for_new_family_creator returns admin-capable fallback role when users exist" do
    # Users exist from fixtures
    assert User.exists?

    assert_equal :admin, User.role_for_new_family_creator
    assert_equal :admin, User.role_for_new_family_creator(fallback_role: :member)
    assert_equal :admin, User.role_for_new_family_creator(fallback_role: :guest)
    assert_equal :admin, User.role_for_new_family_creator(fallback_role: "custom_role")
    assert_equal "super_admin", User.role_for_new_family_creator(fallback_role: "super_admin")
  end

  test "first user role lock makes concurrent family creators deterministic" do
    created_family_ids = Queue.new

    User.connection.disable_referential_integrity { User.delete_all }
    first_user_saved = Queue.new
    creator_errors = Queue.new

    first_creator = Thread.new do
      signaled = false

      ActiveRecord::Base.connection_pool.with_connection do
        ActiveRecord::Base.transaction do
          family = Family.create!
          created_family_ids << family.id

          User.lock_first_user_role!
          user = User.create!(
            email: "concurrent-first@example.com",
            password: user_password_test,
            family: family,
            role: User.role_for_new_family_creator
          )
          first_user_saved << user.id
          signaled = true
          sleep 0.1
        end
      end
    rescue StandardError => e
      creator_errors << e
      first_user_saved << nil unless signaled
    end

    first_user_saved.pop
    second_creator = Thread.new do
      ActiveRecord::Base.connection_pool.with_connection do
        ActiveRecord::Base.transaction do
          family = Family.create!
          created_family_ids << family.id

          User.lock_first_user_role!
          User.create!(
            email: "concurrent-second@example.com",
            password: user_password_test,
            family: family,
            role: User.role_for_new_family_creator
          )
        end
      end
    rescue StandardError => e
      creator_errors << e
    end

    [ first_creator, second_creator ].each(&:join)
    raise creator_errors.pop(true) unless creator_errors.empty?

    assert_equal 1, User.where(role: :super_admin).count
    assert User.find_by(email: "concurrent-first@example.com").super_admin?
    assert User.find_by(email: "concurrent-second@example.com").admin?
  ensure
    [ first_creator, second_creator ].compact.each(&:join)

    family_ids = []
    family_ids << created_family_ids.pop(true) until created_family_ids.empty?

    User.connection.disable_referential_integrity do
      User.where(email: %w[concurrent-first@example.com concurrent-second@example.com]).delete_all
      Family.where(id: family_ids).delete_all if family_ids.any?
    end
  end

  # Preview features preference tests
  test "preview_features_enabled? defaults to false" do
    @user.update!(preferences: {})
    assert_not @user.preview_features_enabled?
  end

  test "preview_features_enabled? true only when explicitly true" do
    @user.update!(preferences: { "preview_features_enabled" => true })
    assert @user.preview_features_enabled?

    @user.update!(preferences: { "preview_features_enabled" => false })
    assert_not @user.preview_features_enabled?

    @user.update!(preferences: { "preview_features_enabled" => "yes" })
    assert_not @user.preview_features_enabled?, "truthy non-boolean should not enable"
  end

  # ActiveStorage attachment cleanup tests
  test "purging a user removes attached profile image" do
    user = users(:family_admin)
    user.profile_image.attach(
      io: StringIO.new("profile-image-data"),
      filename: "profile.png",
      content_type: "image/png"
    )

    attachment_id = user.profile_image.id
    assert ActiveStorage::Attachment.exists?(attachment_id)

    perform_enqueued_jobs do
      user.purge
    end

    assert_not User.exists?(user.id)
    assert_not ActiveStorage::Attachment.exists?(attachment_id)
  end

  test "with_active_lock! rejects an inactive user without yielding" do
    @user.update_column(:active, false)
    yielded = false

    assert_raises(User::InactiveError) do
      @user.with_active_lock! { yielded = true }
    end

    assert_not yielded
  end

  test "with_active_lock! translates RecordNotFound only when the lock itself can't find the row" do
    @user.stubs(:with_lock).raises(ActiveRecord::RecordNotFound)

    assert_raises(User::InactiveError) do
      @user.with_active_lock! { flunk "should not yield when the row can't be locked" }
    end
  end

  test "with_active_lock! does not misreport a RecordNotFound raised inside the yielded block" do
    # A failure unrelated to the user's own activity status (e.g. resolving
    # some other record inside the caller's block) must propagate as-is,
    # not get swallowed into "this user is inactive".
    assert_raises(ActiveRecord::RecordNotFound) do
      @user.with_active_lock! { raise ActiveRecord::RecordNotFound, "unrelated record missing" }
    end
  end

  test "cannot demote the last super admin in the system" do
    User.where(role: :super_admin).update_all(role: :member)
    solo_super_admin = users(:sure_support_staff)
    solo_super_admin.update!(role: :super_admin)

    solo_super_admin.role = :member
    assert_not solo_super_admin.valid?
    assert_includes solo_super_admin.errors[:role], "Cannot demote the last super admin in the system."
  end

  test "can demote super admin if another super admin exists" do
    admin1 = users(:family_admin)
    admin1.update!(role: :super_admin)

    admin2 = users(:sure_support_staff)
    admin2.update!(role: :super_admin)

    assert admin1.update(role: :member)
  end

  test "password_challenge must match the current password when given" do
    @user.assign_attributes(password_challenge: "wrongpassword123", password: "NewPassword123!")
    assert_not @user.valid?
    assert @user.errors.of_kind?(:password_challenge, :invalid)

    @user.assign_attributes(password_challenge: "", password: "NewPassword123!")
    assert_not @user.valid?

    @user.assign_attributes(password_challenge: user_password_test, password: "NewPassword123!")
    assert @user.valid?
  end

  test "password_challenge is not checked when not given" do
    @user.password = "NewPassword123!"
    assert @user.valid?
  end

  test "password_confirmation must match when given" do
    @user.assign_attributes(password: "NewPassword123!", password_confirmation: "OtherPassword123!")
    assert_not @user.valid?
    assert @user.errors.of_kind?(:password_confirmation, :confirmation)

    @user.password_confirmation = "NewPassword123!"
    assert @user.valid?
  end

  test "with_active_lock! rejects a password fingerprint taken before a password change" do
    user = users(:family_member)
    fingerprint = user.password_fingerprint

    assert_equal :ok, user.with_active_lock!(password_fingerprint: fingerprint) { :ok }

    User.find(user.id).update!(password: "NewSecure1!pass", password_confirmation: "NewSecure1!pass")

    assert_raises(User::StaleCredentialsError) do
      user.with_active_lock!(password_fingerprint: fingerprint) { flunk "must not run" }
    end
  end

  test "update_manual_account_order keeps other groups and only accessible accounts" do
    @user.update_manual_account_order("credit_card", [ accounts(:credit_card).id ])
    foreign = families(:empty).accounts.create!(name: "Foreign", currency: "USD", balance: 0, accountable: Depository.new, owner: users(:empty))

    assert @user.update_manual_account_order("depository", [ accounts(:connected).id, foreign.id, accounts(:depository).id, "not-a-uuid" ])

    order = @user.reload.manual_account_order
    assert_equal [ accounts(:connected).id, accounts(:depository).id ], order["depository"]
    assert_equal [ accounts(:credit_card).id ], order["credit_card"]
  end

  test "update_manual_account_order drops family accounts not shared with the user" do
    unshared = families(:dylan_family).accounts.create!(name: "Unshared", currency: "USD", balance: 0, accountable: Depository.new, owner: users(:family_member))

    assert @user.update_manual_account_order("depository", [ unshared.id, accounts(:depository).id ])

    assert_equal [ accounts(:depository).id ], @user.reload.manual_account_order["depository"]
  end

  test "update_manual_account_order drops accounts from another group" do
    @user.update_manual_account_order("depository", [ accounts(:credit_card).id, accounts(:depository).id ])

    assert_equal [ accounts(:depository).id ], @user.reload.manual_account_order["depository"]
  end

  test "update_manual_account_order rejects account ids that are not a list" do
    assert_not @user.update_manual_account_order("depository", { "0" => accounts(:depository).id })
    assert_equal({}, @user.reload.manual_account_order)
  end

  test "update_manual_account_order rejects unknown groups" do
    assert_not @user.update_manual_account_order("transactions", [ accounts(:depository).id ])
    assert_equal({}, @user.reload.manual_account_order)
  end
end
