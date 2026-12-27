-- The encrypted email, or the plain one of a row from before encryption.
-- name: FindUserForSignIn :one
SELECT id, active, password_digest FROM users
WHERE email = ANY(@emails::text[])
LIMIT 1;

-- name: FindUserByWebauthnID :one
SELECT id, active FROM users WHERE webauthn_id = @webauthn_id::text;

-- name: LockUserForSignIn :one
SELECT active, password_digest FROM users WHERE id = $1 FOR UPDATE;

-- name: LockPasskeyForSignIn :one
SELECT id, public_key, sign_count FROM webauthn_credentials
WHERE user_id = $1 AND credential_id = $2
FOR UPDATE;

-- name: RecordPasskeyUse :exec
UPDATE webauthn_credentials
SET sign_count = @sign_count, last_used_at = @used_at, updated_at = @used_at
WHERE id = @id;

-- name: InsertSession :one
INSERT INTO sessions (user_id, user_agent, ip_address, ip_address_digest, created_at, updated_at)
VALUES (@user_id, @user_agent, @ip_address, @ip_address_digest, @now, @now)
RETURNING id;

-- name: RecordSignIn :exec
UPDATE users SET sessions_count = COALESCE(sessions_count, 0) + 1, last_login_at = @now
WHERE id = @id;
