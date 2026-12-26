-- The columns User validates on every save, and its password digest.
-- name: GetUserForAuthWrite :one
SELECT u.id, u.email, u.password_digest, u.default_period, u.default_account_order, u.role,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'User' AND asa.record_id = u.id AND asa.name = 'profile_image'
  )::boolean AS has_picture
FROM users u
WHERE u.id = $1;

-- name: UpdateUserPassword :exec
UPDATE users SET password_digest = @password_digest, updated_at = @updated_at WHERE id = @id;

-- name: InsertSecurityAuditLog :exec
INSERT INTO security_audit_logs (user_id, user_email, event_type, ip_address, user_agent, metadata, created_at, updated_at)
VALUES (@user_id, @user_email, @event_type, @ip_address, @user_agent, '{}'::jsonb, @now, @now);

-- Current.user.sessions.where.not(id: Current.session.id).destroy_all
-- name: DeleteOtherSessions :execrows
DELETE FROM sessions WHERE user_id = @user_id AND id <> @keep_id;

-- name: DeleteSession :execrows
DELETE FROM sessions WHERE id = $1;

-- The counter_cache decrement of each destroyed session.
-- name: DecrementSessionsCount :exec
UPDATE users SET sessions_count = COALESCE(sessions_count, 0) - @by::int WHERE id = @id;

-- name: DeactivateUser :exec
UPDATE users SET active = FALSE, email = @email, updated_at = @updated_at WHERE id = @id;

-- The email uniqueness validation with extend_queries: the encrypted value
-- or, for rows from before encryption, the plain one.
-- name: EmailTakenByOther :one
SELECT EXISTS (
  SELECT 1 FROM users WHERE email = ANY(@emails::text[]) AND id <> @id
)::boolean;

-- name: UpdateUserEmail :exec
UPDATE users SET email = @email, updated_at = @updated_at WHERE id = @id;
