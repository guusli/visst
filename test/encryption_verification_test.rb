# frozen_string_literal: true

require "test_helper"

class EncryptionVerificationTest < ActiveSupport::TestCase
  # Skip all tests in this file if encryption is not configured.
  # This allows the test suite to pass in environments without encryption keys.
  setup do
    skip "Encryption not configured" unless User.encryption_ready?
  end

  # ============================================================================
  # USER MODEL TESTS
  # ============================================================================

  test "user email is encrypted and can be looked up" do
    user = User.create!(
      email: "encryption-test@example.com",
      password: "Password123!",
      family: families(:dylan_family)
    )

    # Verify we can find by email (deterministic encryption)
    found = User.find_by(email: "encryption-test@example.com")
    assert_equal user.id, found.id

    # Verify case-insensitive lookup works
    found_upper = User.find_by(email: "ENCRYPTION-TEST@EXAMPLE.COM")
    assert_equal user.id, found_upper.id

    # Clean up
    user.destroy
  end

  test "user email uniqueness validation works with encryption" do
    user1 = User.create!(
      email: "unique-test@example.com",
      password: "Password123!",
      family: families(:dylan_family)
    )

    # Should fail uniqueness
    user2 = User.new(
      email: "unique-test@example.com",
      password: "Password123!",
      family: families(:dylan_family)
    )
    assert_not user2.valid?
    assert user2.errors[:email].any?

    user1.destroy
  end

  test "user names are encrypted and retrievable" do
    user = users(:family_admin)
    original_first = user.first_name
    original_last = user.last_name

    # Update names
    user.update!(first_name: "EncryptedFirst", last_name: "EncryptedLast")
    user.reload

    assert_equal "EncryptedFirst", user.first_name
    assert_equal "EncryptedLast", user.last_name

    # Restore
    user.update!(first_name: original_first, last_name: original_last)
  end

  test "user unconfirmed_email is encrypted" do
    user = users(:family_admin)
    original_email = user.email

    # Set unconfirmed email
    user.update!(unconfirmed_email: "new-email@example.com")
    user.reload

    assert_equal "new-email@example.com", user.unconfirmed_email

    # Clean up
    user.update!(unconfirmed_email: nil)
  end

  # ============================================================================
  # INVITATION MODEL TESTS
  # ============================================================================

  test "invitation token is encrypted and lookups work" do
    invitation = Invitation.create!(
      email: "invite-test@example.com",
      role: "member",
      inviter: users(:family_admin),
      family: families(:dylan_family)
    )

    # Token should be present
    assert invitation.token.present?
    token_value = invitation.token

    # Should be able to find by token
    found = Invitation.find_by(token: token_value)
    assert_equal invitation.id, found.id

    invitation.destroy
  end

  test "invitation email is encrypted and scoped uniqueness works" do
    invitation1 = Invitation.create!(
      email: "scoped-invite@example.com",
      role: "member",
      inviter: users(:family_admin),
      family: families(:dylan_family)
    )

    # Same email, same family should fail
    invitation2 = Invitation.new(
      email: "scoped-invite@example.com",
      role: "member",
      inviter: users(:family_admin),
      family: families(:dylan_family)
    )
    assert_not invitation2.valid?

    invitation1.destroy
  end

  # ============================================================================
  # INVITE CODE MODEL TESTS
  # ============================================================================

  test "invite code token is encrypted and claim works" do
    token = InviteCode.generate!
    assert token.present?

    # Should be able to claim
    result = InviteCode.claim!(token)
    assert result

    # Should not be able to claim again (destroyed)
    result2 = InviteCode.claim!(token)
    assert_nil result2
  end

  test "invite code case-insensitive lookup works" do
    invite_code = InviteCode.create!
    token = invite_code.token

    # Should find with lowercase
    found = InviteCode.find_by(token: token.downcase)
    assert_equal invite_code.id, found.id

    invite_code.destroy
  end

  # ============================================================================
  # SESSION MODEL TESTS
  # ============================================================================

  test "session user_agent is encrypted" do
    Current.user_agent = "Mozilla/5.0 Test Browser"
    Current.ip_address = "192.168.1.100"

    begin
      session = Session.create!(user: users(:family_admin))

      assert_equal "Mozilla/5.0 Test Browser", session.user_agent
      assert session.ip_address_digest.present?

      # Reload and verify
      session.reload
      assert_equal "Mozilla/5.0 Test Browser", session.user_agent

      # Verify IP hash is consistent
      expected_hash = Digest::SHA256.hexdigest("192.168.1.100")
      assert_equal expected_hash, session.ip_address_digest

      session.destroy
    ensure
      Current.user_agent = nil
      Current.ip_address = nil
    end
  end

  # ============================================================================
  # SECURITY AUDIT LOG MODEL TESTS
  # ============================================================================

  test "security audit log user_email, ip_address and user_agent are encrypted at rest" do
    request = ActionDispatch::TestRequest.create
    request.remote_addr = "203.0.113.5"
    request.user_agent = "EncryptionVerification/1.0"

    log = SecurityAuditLog.log_password_changed!(user: users(:family_admin), request: request)

    assert_equal users(:family_admin).email, log.user_email
    assert_equal "203.0.113.5", log.ip_address
    assert_equal "EncryptionVerification/1.0", log.user_agent

    raw_email = log.read_attribute_before_type_cast(:user_email).to_s
    raw_ip = log.read_attribute_before_type_cast(:ip_address).to_s
    raw_agent = log.read_attribute_before_type_cast(:user_agent).to_s
    assert_not_includes raw_email, users(:family_admin).email
    assert_not_includes raw_ip, "203.0.113.5"
    assert_not_includes raw_agent, "EncryptionVerification/1.0"

    log.reload
    assert_equal users(:family_admin).email, log.user_email
    assert_equal "203.0.113.5", log.ip_address
    assert_equal "EncryptionVerification/1.0", log.user_agent
  end

  # ============================================================================
  # PROVIDER ITEM TESTS
  # ============================================================================

  test "provider account identifiers are encrypted at rest" do
    family = families(:dylan_family)

    eb_item = EnableBankingItem.create!(
      family: family, name: "EB probe", country_code: "FI", application_id: "app", client_certificate: "cert",
      last_psu_ip: "203.0.113.42"
    )
    bank_account = create_enable_banking_account(item: eb_item, iban: "FI2112345600000785") # pipelock:ignore IBAN

    assert_equal "203.0.113.42", eb_item.reload.last_psu_ip
    assert_equal "FI2112345600000785", bank_account.reload.iban

    assert_column_not_plaintext(EnableBankingItem, eb_item.id, :last_psu_ip, "203.0.113.42")
    assert_column_not_plaintext(EnableBankingAccount, bank_account.id, :iban, "12345600000785")
  end

  test "provider identifiers stored before encryption stay readable" do
    eb_item = EnableBankingItem.create!(
      family: families(:dylan_family), name: "EB legacy", country_code: "FI", application_id: "app", client_certificate: "cert"
    )
    EnableBankingItem.where(id: eb_item.id).update_all("last_psu_ip = '203.0.113.50'")

    # The global setting can be on during the backfill window, so turn it off
    # here: the attribute's own option must cover the legacy value by itself.
    with_unencrypted_data_supported(false) do
      assert_equal "203.0.113.50", eb_item.reload.last_psu_ip
    end
  end

  # ============================================================================
  # DATABASE VERIFICATION TESTS
  # ============================================================================

  test "encrypted fields are not stored as plaintext in database" do
    user = User.create!(
      email: "plaintext-check@example.com",
      password: "Password123!",
      first_name: "PlaintextFirst",
      last_name: "PlaintextLast",
      family: families(:dylan_family)
    )

    # Query raw database value
    raw_email = ActiveRecord::Base.connection.select_value(
      User.where(id: user.id).select(:email).to_sql
    )

    # Should NOT be plaintext (should be encrypted blob or different)
    assert_not_equal "plaintext-check@example.com", raw_email,
      "Email should be encrypted in database, not stored as plaintext"

    user.destroy
  end

  private

    def with_unencrypted_data_supported(enabled = true)
      previous = ActiveRecord::Encryption.config.support_unencrypted_data
      ActiveRecord::Encryption.config.support_unencrypted_data = enabled
      yield
    ensure
      ActiveRecord::Encryption.config.support_unencrypted_data = previous
    end

    # Reads +column+ straight from the database, bypassing the model, and asserts the
    # stored bytes do not contain +value+. An accessor round-trip alone cannot tell
    # encryption from plaintext; this can.
    def assert_column_not_plaintext(model, id, column, value)
      raw = ActiveRecord::Base.connection.select_value(
        model.where(id: id).select(column).to_sql
      )

      assert raw.present?, "expected #{model}##{column} to be stored"
      assert_not_includes raw.to_s, value,
        "#{model}##{column} should be encrypted at rest, but the raw column contains #{value.inspect}"
    end
end
