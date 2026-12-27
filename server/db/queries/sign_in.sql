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

-- An invitation by its token, encrypted or, from before encryption, plain.
-- name: FindPendingInvitation :one
SELECT i.id, i.email, i.role, i.family_id, f.name AS family_name
FROM invitations i JOIN families f ON f.id = i.family_id
WHERE i.token = ANY(@tokens::text[]) AND i.accepted_at IS NULL AND i.expires_at > @now;

-- Claims the invitation: no row when someone else just accepted it.
-- name: AcceptInvitation :execrows
UPDATE invitations SET accepted_at = @now, updated_at = @now
WHERE id = @id AND accepted_at IS NULL AND expires_at > @now;

-- name: InsertUser :one
INSERT INTO users (family_id, email, password_digest, role, first_name, last_name,
  onboarded_at, set_onboarding_preferences_at, set_onboarding_goals_at, created_at, updated_at)
VALUES (@family_id, @email, @password_digest, @role, @first_name, @last_name, @now, @now, @now, @now, @now)
RETURNING id;

-- The accounts a family shares by default, shared with a new member.
-- name: ShareFamilyAccountsWithUser :exec
INSERT INTO account_shares (account_id, user_id, permission, include_in_finances, created_at, updated_at)
SELECT a.id, @user_id, @permission, true, @now, @now
FROM accounts a JOIN families f ON f.id = a.family_id
WHERE a.family_id = @family_id AND f.default_account_sharing = 'shared' AND a.owner_id IS DISTINCT FROM @user_id
ON CONFLICT (account_id, user_id) DO NOTHING;

-- name: InsertFamily :one
INSERT INTO families (name, created_at, updated_at) VALUES (@name, @now, @now) RETURNING id;

-- name: AnyUserExists :one
SELECT EXISTS (SELECT 1 FROM users);

-- name: LockFirstUser :exec
SELECT pg_advisory_xact_lock(8391247);

-- name: EndUserSessions :execrows
DELETE FROM sessions WHERE user_id = $1;
