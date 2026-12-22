# frozen_string_literal: true

# Audit trail for security-sensitive account operations: password changes and
# passkey add/remove. Console-only: nothing in app/views reads this table. Rows
# are kept indefinitely, including after the user they're about is deleted.
class SecurityAuditLog < ApplicationRecord
  include Encryptable

  belongs_to :user, optional: true

  # Non-deterministic: none of these columns are ever queried by value, only
  # ever displayed to an investigator, so there's no reason to give up the
  # stronger (non-deterministic) ciphertext for lookup capability we don't
  # need. Keeping them out of `metadata` (plain jsonb) matters because these
  # rows deliberately survive the user's deletion (see the FK comment in the
  # migration) — plaintext copies would otherwise outlive and bypass the
  # encryption boundary `User#email` and `Session#user_agent` are under, and
  # the IP/user agent would otherwise be a GDPR-erasure gap for an account
  # that's supposed to be gone. Guarded like every other encrypted column in
  # the app (`User#email`, `Session#user_agent`): if encryption isn't
  # explicitly configured, these stay plaintext rather than silently
  # encrypting under a `SECRET_KEY_BASE`-derived key that later breaks when
  # the operator sets explicit keys (see `encryption_warning.rb`).
  if encryption_ready?
    encrypts :user_email
    encrypts :ip_address
    encrypts :user_agent
  end

  EVENT_TYPES = %w[
    password_changed
    webauthn_credential_added
    webauthn_credential_removed
  ].freeze

  validates :event_type, presence: true, inclusion: { in: EVENT_TYPES }

  scope :recent, -> { order(created_at: :desc) }
  scope :for_user, ->(user) { where(user: user) }
  scope :by_event, ->(event) { where(event_type: event) }

  class << self
    def log_webauthn_credential_added!(user:, credential:, request:, actor: nil)
      create!(
        user: user,
        user_email: user.email,
        event_type: "webauthn_credential_added",
        ip_address: request.remote_ip,
        user_agent: request.user_agent&.truncate(500),
        metadata: actor_metadata(actor, user, credential_id: credential.id, nickname: credential.nickname)
      )
    end

    def log_webauthn_credential_removed!(user:, credential:, request:, actor: nil)
      create!(
        user: user,
        user_email: user.email,
        event_type: "webauthn_credential_removed",
        ip_address: request.remote_ip,
        user_agent: request.user_agent&.truncate(500),
        metadata: actor_metadata(actor, user, credential_id: credential.id, nickname: credential.nickname)
      )
    end

    def log_password_changed!(user:, request:, actor: nil)
      create!(
        user: user,
        user_email: user.email,
        event_type: "password_changed",
        ip_address: request.remote_ip,
        user_agent: request.user_agent&.truncate(500),
        metadata: actor_metadata(actor, user)
      )
    end

    private

      def actor_metadata(actor, user, extra = {})
        metadata = extra.dup
        metadata[:actor_user_id] = actor.id if actor && actor.id != user.id
        metadata
      end
  end
end
