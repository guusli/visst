require "test_helper"

class SessionsControllerTest < ActionDispatch::IntegrationTest
  setup do
    @user = users(:family_admin)
  end

  def with_origin_check
    original = ActionController::Base.allow_forgery_protection
    ActionController::Base.allow_forgery_protection = true
    yield
  ensure
    ActionController::Base.allow_forgery_protection = original
  end

  def with_codespaces_origin_check(&block)
    with_env_overrides(
      CODESPACES: "true",
      GITHUB_CODESPACES_PORT_FORWARDING_DOMAIN: "app.github.dev",
      CODESPACE_NAME: "shiny-guide-6vj6x5qpjf5wpv",
      PORT: "3000"
    ) do
      Rails.env.stubs(:development?).returns(true)
      host! "shiny-guide-6vj6x5qpjf5wpv-3000.app.github.dev"
      https!
      with_origin_check(&block)
    end
  end

  test "codespaces accepts its localhost preview origin with a valid CSRF token" do
    with_codespaces_origin_check do
      get new_session_url
      token = css_select("input[name=authenticity_token]").first["value"]

      post sessions_url,
        params: { email: @user.email, password: user_password_test, authenticity_token: token },
        headers: { "Origin" => "https://localhost:3000" }

      assert_redirected_to root_url
      assert Session.exists?(user_id: @user.id)
    end
  end

  test "codespaces still requires a valid CSRF token" do
    with_codespaces_origin_check do
      post sessions_url,
        params: { email: @user.email, password: user_password_test },
        headers: { "Origin" => "https://localhost:3000" }

      assert_response :unprocessable_content
    end
  end

  test "codespaces still rejects unrelated origins" do
    with_codespaces_origin_check do
      get new_session_url
      token = css_select("input[name=authenticity_token]").first["value"]

      post sessions_url,
        params: { email: @user.email, password: user_password_test, authenticity_token: token },
        headers: { "Origin" => "https://attacker.example" }

      assert_response :unprocessable_content
    end
  end

  test "codespaces rejects a mismatched forwarded host with a valid CSRF token" do
    with_codespaces_origin_check do
      host! "other-codespace-3000.app.github.dev"
      get new_session_url
      token = css_select("input[name=authenticity_token]").first["value"]

      post sessions_url,
        params: { email: @user.email, password: user_password_test, authenticity_token: token },
        headers: { "Origin" => "https://localhost:3000" }

      assert_response :unprocessable_content
    end
  end

  test "codespaces rejects a mismatched localhost port with a valid CSRF token" do
    with_codespaces_origin_check do
      get new_session_url
      token = css_select("input[name=authenticity_token]").first["value"]

      post sessions_url,
        params: { email: @user.email, password: user_password_test, authenticity_token: token },
        headers: { "Origin" => "https://localhost:3001" }

      assert_response :unprocessable_content
    end
  end

  test "ordinary local development keeps standard same-origin validation" do
    Rails.env.stubs(:development?).returns(true)

    with_origin_check do
      host! "localhost:3000"
      get new_session_url
      token = css_select("input[name=authenticity_token]").first["value"]

      post sessions_url,
        params: { email: @user.email, password: user_password_test, authenticity_token: token },
        headers: { "Origin" => "http://localhost:3000" }

      assert_redirected_to root_url
    end
  end

  test "login page" do
    get new_session_url
    assert_response :success
  end

  test "login page offers passkey sign-in" do
    get new_session_url

    assert_response :success
    assert_select "button", text: I18n.t("sessions.new.passkey_button")
    assert_select "[data-webauthn-authentication-conditional-value='true']"
    assert_select "[data-webauthn-authentication-unsupported-message-value=?]", I18n.t("sessions.new.passkey_unsupported")
    assert_select "[data-webauthn-authentication-error-fallback-value=?]", I18n.t("passkey_sessions.invalid_credential")
    # Browsers only surface passkeys from autofill when the field carries the
    # "webauthn" token.
    assert_select "input[type=email][autocomplete='username webauthn']"
  end

  test "can sign in" do
    sign_in @user
    assert_redirected_to root_url
    assert Session.exists?(user_id: @user.id)

    get root_url
    assert_response :success
  end

  test "password sign-in leaves a pending invitation for the user's address unaccepted" do
    invitation = Invitation.create!(
      email: "invitee-before-signup@example.com",
      role: "member",
      family: @user.family,
      inviter: @user
    )
    invitation.update_columns(email: @user.email)

    get new_session_url(invitation: invitation.token)
    post sessions_url, params: { email: @user.email, password: user_password_test }

    assert_redirected_to root_url
    assert_nil invitation.reload.accepted_at
    assert_equal "admin", @user.reload.role
  end

  test "does not issue a session when user is deleted before row locking" do
    @user.stubs(:with_lock).raises(ActiveRecord::RecordNotFound)
    User.stubs(:authenticate_by_email).returns(@user)

    assert_no_difference("Session.count") do
      post sessions_url, params: { email: @user.email, password: user_password_test }
    end

    assert_redirected_to new_session_url
    assert cookies[:session_token].blank?
  end

  test "signs in a user whose email row is still legacy plaintext" do
    email = store_legacy_plaintext_email(@user)

    post sessions_url, params: { email: email.upcase, password: user_password_test }

    assert_redirected_to root_url
    assert Session.exists?(user_id: @user.id)
  end

  test "rejects a bad password for a user whose email row is still legacy plaintext" do
    email = store_legacy_plaintext_email(@user)

    assert_no_difference "Session.count" do
      post sessions_url, params: { email: email, password: "bad" }
    end

    assert_response :unprocessable_entity
  end

  test "fails to sign in with bad password" do
    post sessions_url, params: { email: @user.email, password: "bad" }
    assert_response :unprocessable_entity
    assert_equal "Invalid email or password.", flash[:alert]
  end

  test "rejects fresh login for a deactivated user even with correct password" do
    # @user (family_admin) has a pre-existing fixture session (sessions.yml),
    # unrelated to this login attempt — clear it so the later assertion
    # actually proves no *new* session was created.
    @user.sessions.destroy_all

    # update_column bypasses the deactivation business rules (e.g. an admin
    # can't self-deactivate while other family members exist) since we're
    # testing the auth-layer guard, not User#deactivate itself.
    @user.update_column(:active, false)

    post sessions_url, params: { email: @user.email, password: user_password_test }

    assert_response :unprocessable_entity
    assert_equal "This account has been deactivated. Please contact an administrator.", flash[:alert]
    assert_not Session.exists?(user_id: @user.id)
  end

  test "an existing session stops working once the user is deactivated" do
    @user.sessions.destroy_all # Clean up the fixture session so the count below is exact
    sign_in @user
    assert Session.exists?(user_id: @user.id)

    @user.update_column(:active, false)

    get root_url
    assert_redirected_to new_session_path
    assert_not Session.exists?(user_id: @user.id), "stale session should be destroyed, not just skipped"
  end

  test "can sign out" do
    sign_in @user
    session_record = @user.sessions.last

    delete session_url(session_record)
    assert_redirected_to new_session_path
    assert_equal "You have signed out successfully.", flash[:notice]

    # Verify session is destroyed
    assert_nil Session.find_by(id: session_record.id)
  end

  # ── Mobile SSO: mobile_sso_start ──

  # ── Mobile SSO: openid_connect callback with mobile_sso session ──

  # ── Mobile SSO: failure action ──

  # ── Desktop SSO: browser handoff + PKCE code exchange ──

  test "a session inactive past the timeout is rejected and destroyed" do
    sign_in @user
    session_record = Session.order(created_at: :desc).first
    session_record.update_column(:updated_at, Session::INACTIVITY_TIMEOUT.ago - 1.day)

    get root_url
    assert_redirected_to new_session_url
    assert_not Session.exists?(session_record.id)
  end

  test "an active session is touched at most once per touch interval" do
    sign_in @user
    session_record = Session.order(created_at: :desc).first
    recent_activity = 5.minutes.ago
    session_record.update_column(:updated_at, recent_activity)

    get root_url
    assert_response :success
    session_record.reload
    assert_in_delta recent_activity, session_record.updated_at, 10.seconds
  end

  # `?return_to=` is written into the session by StoreLocation on any request,
  # including unauthenticated ones, so it is a pre-auth value a real browser
  # can actually carry into the sign-in POST. Writing to `session` directly
  # from an integration test does NOT reach the next request, so a sentinel
  # seeded that way would make these assertions vacuous.
  test "signing in discards pre-auth session state so a fixated session cannot survive" do
    get new_session_url(return_to: "/transactions")
    assert_equal "/transactions", session[:return_to], "the sentinel must really be in the pre-auth session"

    sign_in @user

    assert_nil session[:return_to], "pre-auth session state must not survive sign-in"
  end

  # Both flags come from the framework: httponly is set where the cookie is
  # written, and samesite from action_dispatch.cookies_same_site_protection,
  # which also gets a `; secure` from ActionDispatch::SSL wherever force_ssl
  # is on. Nothing in this app sets them per-cookie, so this guards against a
  # config change quietly dropping them rather than against a regression here.
  test "the session cookie is HttpOnly and SameSite=Lax" do
    sign_in @user

    # Set-Cookie is an array and Rails' own _sure_session cookie carries the
    # same flags, so a regex over the joined header matches across cookie
    # boundaries and passes even when session_token has neither. Isolate the
    # one cookie under test.
    session_cookie = Array(response.headers["Set-Cookie"])
      .flat_map { |header| header.to_s.split("\n") }
      .find { |cookie| cookie.start_with?("session_token=") }

    assert session_cookie, "the sign-in response must set a session_token cookie"
    assert_match(/;\s*httponly/i, session_cookie)
    assert_match(/;\s*samesite=lax/i, session_cookie)
  end
end
