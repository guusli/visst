# frozen_string_literal: true

# A read-only snapshot of optional installation configuration. Resolving a
# provider constructs its client; it never tests credentials or fetches data.
class ConfigurationHealth
  Check = Data.define(:key, :status, :issues, :providers, :backend) do
    def tone
      status.in?([ :not_configured, :incomplete ]) ? :warning : :neutral
    end
  end

  def smtp
    return check(:smtp, :disabled) unless ApplicationMailer.perform_deliveries
    return check(:smtp, :not_checked) unless ApplicationMailer.delivery_method == :smtp

    settings = ApplicationMailer.smtp_settings.symbolize_keys
    issues = []
    issues << :address if settings[:address].blank?
    unless settings[:port].nil?
      port = Integer(settings[:port], exception: false)
      issues << :port unless port && (1..65_535).cover?(port)
    end
    issues << :sender unless email_sender_configured?
    issues << :app_domain if ApplicationMailer.default_url_options[:host].blank?
    # Unauthenticated relays are supported; a half-configured credential pair
    # is different from intentionally supplying neither field.
    issues << :authentication if settings[:user_name].present? != settings[:password].present?

    status = if issues.include?(:address)
      :not_configured
    elsif issues.any?
      :incomplete
    else
      :configured
    end
    check(:smtp, status, issues: issues)
  end

  private
    def check(key, status, issues: [], providers: [], backend: nil)
      Check.new(key: key, status: status, issues: issues, providers: providers, backend: backend)
    end

    def email_sender_configured?
      sender = Mail::Address.new(ApplicationMailer.default[:from].to_s)
      sender.local.present? && sender.domain.present? && sender.address != "sender@sure.local"
    rescue Mail::Field::ParseError
      false
    end

end
