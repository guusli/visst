require "test_helper"

class ConfigurationHealthTest < ActiveSupport::TestCase
  setup do
    ApplicationMailer.stubs(:perform_deliveries).returns(true)
    ApplicationMailer.stubs(:delivery_method).returns(:smtp)
    ApplicationMailer.stubs(:smtp_settings).returns({ address: "smtp.example.test", port: "587" })
    ApplicationMailer.stubs(:default).returns({ from: "Sure <sender@example.test>" })
    ApplicationMailer.stubs(:default_url_options).returns({ host: "sure.example.test" })
  end

  test "missing SMTP address is not configured and never sends email" do
    ApplicationMailer.stubs(:smtp_settings).returns({ address: nil, port: nil })
    ApplicationMailer.expects(:mail).never

    check = ConfigurationHealth.new.smtp

    assert_equal :not_configured, check.status
    assert_equal [ :address ], check.issues
  end

  test "an unauthenticated SMTP relay is configured without requiring credentials" do
    check = ConfigurationHealth.new.smtp

    assert_equal :configured, check.status
    assert_empty check.issues
    assert_equal :neutral, check.tone
  end

  test "SMTP uses running mailer settings rather than changed environment variables" do
    ClimateControl.modify("SMTP_ADDRESS" => nil, "EMAIL_SENDER" => nil, "APP_DOMAIN" => nil) do
      assert_equal :configured, ConfigurationHealth.new.smtp.status
    end
  end

  test "SMTP credentials must be supplied together and are never included in results" do
    ApplicationMailer.stubs(:smtp_settings).returns({
      address: "private-smtp.example.test", port: 587, user_name: "private-username", password: nil
    })
    check = ConfigurationHealth.new.smtp
    assert_equal :incomplete, check.status
    assert_equal [ :authentication ], check.issues

    ApplicationMailer.stubs(:smtp_settings).returns({
      address: "private-smtp.example.test", port: 587, user_name: "private-username", password: "private-password"
    })
    check = ConfigurationHealth.new.smtp
    assert_equal :configured, check.status
    assert_no_match(/private-/, check.inspect)
  end

  test "missing or placeholder sender and missing link domain are incomplete" do
    [ nil, "", "Sure", "Sure <>", "not an email <", "Sure <sender@sure.local>" ].each do |sender|
      ApplicationMailer.stubs(:default).returns({ from: sender })
      ApplicationMailer.stubs(:default_url_options).returns({})

      check = ConfigurationHealth.new.smtp
      assert_equal :incomplete, check.status
      assert_equal [ :sender, :app_domain ], check.issues
    end
  end

  test "omitted SMTP port uses the SMTP default" do
    ApplicationMailer.stubs(:smtp_settings).returns({ address: "smtp.example.test", port: nil })
    assert_equal :configured, ConfigurationHealth.new.smtp.status
    assert_empty ConfigurationHealth.new.smtp.issues
  end

  test "SMTP port must be a valid port number" do
    [ "", "smtp", "0", "65536", -1 ].each do |port|
      ApplicationMailer.stubs(:smtp_settings).returns({ address: "smtp.example.test", port: port })
      assert_includes ConfigurationHealth.new.smtp.issues, :port
    end
  end

  test "disabled delivery is distinct from missing SMTP configuration" do
    ApplicationMailer.stubs(:perform_deliveries).returns(false)
    ApplicationMailer.expects(:smtp_settings).never

    assert_equal :disabled, ConfigurationHealth.new.smtp.status
  end

  test "non SMTP delivery methods are not assessed as missing SMTP" do
    ApplicationMailer.stubs(:delivery_method).returns(:letter_opener)
    ApplicationMailer.expects(:smtp_settings).never

    assert_equal :not_checked, ConfigurationHealth.new.smtp.status
  end
end
