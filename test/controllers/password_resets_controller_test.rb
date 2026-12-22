require "test_helper"

class PasswordResetsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:family_admin)
  end

  test "new" do
    get new_password_reset_path
    assert_response :ok
  end

  test "create" do
    assert_enqueued_emails 1 do
      post password_reset_path, params: { email: @user.email }
      assert_redirected_to new_password_reset_url(step: "pending")
    end
  end

  test "create sends a reset email to a user whose email row is still legacy plaintext" do
    email = store_legacy_plaintext_email(@user)

    assert_enqueued_emails 1 do
      post password_reset_path, params: { email: email }
    end
  end

  test "edit" do
    get edit_password_reset_path(token: @user.generate_token_for(:password_reset))
    assert_response :ok
    assert_select "button[type=submit]", text: "Reset password"
  end

  test "update" do
    patch password_reset_path(token: @user.generate_token_for(:password_reset)),
      params: { user: { password: "NewSecure1!", password_confirmation: "NewSecure1!" } }
    assert_redirected_to new_session_url
    assert @user.reload.authenticate("NewSecure1!")
    assert SecurityAuditLog.exists?(user: @user, event_type: "password_changed")
  end

  test "update with an invalid password does not write an audit log" do
    assert_no_difference "SecurityAuditLog.count" do
      patch password_reset_path(token: @user.generate_token_for(:password_reset)),
        params: { user: { password: "short", password_confirmation: "short" } }
    end
    assert_response :unprocessable_entity
  end

  test "update rejects a password that does not meet the sign-up rules" do
    patch password_reset_path(token: @user.generate_token_for(:password_reset)),
      params: { user: { password: "password", password_confirmation: "password" } }

    assert_response :unprocessable_entity
    assert_not @user.reload.authenticate("password")
    assert_select "p.text-destructive", text: /uppercase and lowercase/
    assert_select "p.text-destructive", text: /at least one number/
    assert_select "p.text-destructive", text: /at least one special character/
    assert_select "button[type=submit]", text: "Reset password"
  end

  test "update rejects a password longer than 72 bytes" do
    too_long = "Aa1!" + "a" * 69

    patch password_reset_path(token: @user.generate_token_for(:password_reset)),
      params: { user: { password: too_long, password_confirmation: too_long } }

    assert_response :unprocessable_entity
    assert @user.reload.authenticate(user_password_test)
    assert_select "p.text-destructive", text: /maximum is 72 bytes/
  end

  test "update rejects a mismatched confirmation" do
    assert_no_difference "SecurityAuditLog.count" do
      patch password_reset_path(token: @user.generate_token_for(:password_reset)),
        params: { user: { password: "NewSecure1!", password_confirmation: "Different1!" } }
    end

    assert_response :unprocessable_entity
    assert @user.reload.authenticate(user_password_test)
    assert_select "p.text-destructive", text: /doesn't match Password/
  end

  test "update rejects a blank password and keeps the reset link valid" do
    token = @user.generate_token_for(:password_reset)

    assert_no_difference "SecurityAuditLog.count" do
      patch password_reset_path(token: token),
        params: { user: { password: "", password_confirmation: "" } }
    end

    assert_response :unprocessable_entity
    assert @user.reload.authenticate(user_password_test)
    assert_select "p.text-destructive", text: /can't be blank/
    assert_equal @user, User.find_by_token_for(:password_reset, token)
  end

  test "rolls back the password change when the audit log write fails" do
    SecurityAuditLog.stubs(:log_password_changed!).raises(ActiveRecord::RecordInvalid.new(SecurityAuditLog.new))
    original_digest = @user.password_digest

    patch password_reset_path(token: @user.generate_token_for(:password_reset)),
      params: { user: { password: "NewSecure1!", password_confirmation: "NewSecure1!" } }

    assert_response :unprocessable_entity
    assert_equal original_digest, @user.reload.password_digest
  end

  test "create sends email" do
    assert_enqueued_emails 1 do
      post password_reset_path, params: { email: @user.email }
    end

    assert_redirected_to new_password_reset_url(step: "pending")
  end

  test "update lets a user without a password set one" do
    @user.update_columns(password_digest: nil)

    patch password_reset_path(token: @user.generate_token_for(:password_reset)),
      params: { user: { password: "NewSecure1!", password_confirmation: "NewSecure1!" } }

    assert_redirected_to new_session_path
    assert @user.reload.authenticate("NewSecure1!")
  end

  test "update signs the user out everywhere" do
    sign_in @user
    @user.sessions.create!
    assert_operator @user.sessions.count, :>=, 2

    patch password_reset_path(token: @user.generate_token_for(:password_reset)),
      params: { user: { password: "NewPassword123!", password_confirmation: "NewPassword123!" } }

    assert_redirected_to new_session_path
    assert_equal 0, @user.sessions.reload.count
  end
end
