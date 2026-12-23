-- name: GetSessionUser :one
SELECT
  s.updated_at AS session_updated_at,
  u.id, u.family_id, u.active, u.email, u.unconfirmed_email, u.first_name, u.last_name,
  u.role, u.default_period, u.theme, u.ai_enabled
FROM sessions s
JOIN users u ON u.id = s.user_id
WHERE s.id = $1;

-- name: TouchSession :exec
UPDATE sessions SET updated_at = now() WHERE id = $1;

-- name: GetFamily :one
SELECT id, name, currency, timezone, month_start_day
FROM families
WHERE id = $1;

-- name: HasProfileImage :one
SELECT EXISTS (
  SELECT 1 FROM active_storage_attachments
  WHERE record_type = 'User' AND record_id = $1 AND name = 'profile_image'
);

-- name: CountFamiliesUpToTwo :one
SELECT count(*) FROM (SELECT 1 FROM families LIMIT 2) f;
