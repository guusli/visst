-- name: GetUserPasswordDigest :one
SELECT password_digest FROM users WHERE id = $1;

-- User#ensure_webauthn_id!: with_lock reloads the user under a row lock.
-- name: LockUserWebauthnID :one
SELECT webauthn_id FROM users WHERE id = $1 FOR UPDATE;

-- name: SetUserWebauthnID :exec
UPDATE users SET webauthn_id = $2, updated_at = $3 WHERE id = $1;

-- Current.user.webauthn_credentials.pluck(:credential_id), in the order
-- Postgres returns them, as Rails asks without ORDER BY.
-- name: ListPasskeyCredentialIDs :many
SELECT credential_id FROM webauthn_credentials WHERE user_id = $1;

-- name: InsertPasskey :one
INSERT INTO webauthn_credentials
  (user_id, credential_id, public_key, sign_count, nickname, transports, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7)
RETURNING id;

-- name: DeletePasskey :one
DELETE FROM webauthn_credentials WHERE id = $1 AND user_id = $2
RETURNING id, nickname;

-- name: InsertPasskeyAuditLog :exec
INSERT INTO security_audit_logs
  (user_id, user_email, event_type, ip_address, user_agent, metadata, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $7);
