# Who has agreed to what, at the level Ai::Routes declares for each feature. A `:user` feature
# needs the person's own AI switch, `users.ai_enabled`. A `:family` feature sends the household's
# data without anyone starting it, so it needs the family's consent (Family#ai_consented?).
#
# A `:family` feature asked with no family (an eval's dataset, a health probe) sends no household's data.
module Ai::Consent
  # @return [Symbol, nil] the reason the feature is denied, or nil when it's allowed
  def self.denial(feature, family:, user:)
    case Ai::Routes.fetch(feature)[:consent]
    when :user then :user_disabled unless switch_on?(user)
    when :family then :no_family_consent unless family.nil? || family.ai_consented?
    end
  end

  def self.switch_on?(user) = user&.ai_enabled
  private_class_method :switch_on?
end
