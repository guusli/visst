-- PATCH /api/v1/me: only the flagged columns change.
-- name: UpdateMe :exec
UPDATE users SET
  first_name = CASE WHEN @set_first_name::bool THEN @first_name ELSE first_name END,
  last_name = CASE WHEN @set_last_name::bool THEN @last_name ELSE last_name END,
  default_period = CASE WHEN @set_default_period::bool THEN @default_period::text ELSE default_period END,
  ai_enabled = CASE WHEN @set_ai_enabled::bool THEN @ai_enabled::bool ELSE ai_enabled END,
  theme = CASE WHEN @set_theme::bool THEN @theme ELSE theme END,
  updated_at = @updated_at
WHERE id = @id;

-- The columns Family validates on every save.
-- name: GetFamilyForUpdate :one
SELECT id, name, currency, country, timezone, month_start_day, default_account_sharing,
  auto_generate_transaction_names, date_format, moniker, enabled_currencies
FROM families
WHERE id = $1
FOR UPDATE;

-- name: UpdateFamilySettings :exec
UPDATE families SET
  name = CASE WHEN @set_name::bool THEN @name ELSE name END,
  default_account_sharing = CASE WHEN @set_default_account_sharing::bool THEN @default_account_sharing::text ELSE default_account_sharing END,
  timezone = CASE WHEN @set_timezone::bool THEN @timezone ELSE timezone END,
  auto_generate_transaction_names = CASE WHEN @set_auto_generate_transaction_names::bool THEN @auto_generate_transaction_names::bool ELSE auto_generate_transaction_names END,
  month_start_day = CASE WHEN @set_month_start_day::bool THEN @month_start_day::int ELSE month_start_day END,
  country = CASE WHEN @set_country::bool THEN @country ELSE country END,
  updated_at = @updated_at
WHERE id = @id;

-- Current.family.users.find(id): inactive members included.
-- name: FindFamilyUser :one
SELECT u.id, u.email, u.role, u.active,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'User' AND asa.record_id = u.id AND asa.name = 'profile_image'
  )::boolean AS has_picture
FROM users u
WHERE u.family_id = @family_id AND u.id = @id;

-- name: OwnsAccountsOutsideFamily :one
SELECT EXISTS (
  SELECT 1 FROM accounts WHERE owner_id = @user_id AND family_id <> @family_id
)::boolean;

-- name: CountFamilyUsers :one
SELECT count(*) FROM users WHERE family_id = $1;

-- name: OwnedAccountIDs :many
SELECT id FROM accounts WHERE owner_id = $1;

-- User#reassign_owned_accounts!: an admin first, else the oldest member.
-- Like Rails' find_by, the admin is whichever Postgres returns first.
-- name: FamilyAdminOtherThan :one
SELECT id FROM users
WHERE family_id = @family_id AND id <> @user_id AND role IN ('admin', 'super_admin')
LIMIT 1;

-- name: OldestFamilyUserOtherThan :one
SELECT id FROM users
WHERE family_id = @family_id AND id <> @user_id
ORDER BY created_at
LIMIT 1;

-- name: ReassignAccounts :exec
UPDATE accounts SET owner_id = @owner_id WHERE id = ANY(@ids::uuid[]);

-- name: DeleteAccountSharesOf :exec
DELETE FROM account_shares WHERE account_id = ANY(@account_ids::uuid[]) AND user_id = @user_id;

-- name: LockActiveSuperAdminIDs :many
SELECT id FROM users WHERE role = 'super_admin' AND active = TRUE ORDER BY id FOR UPDATE;

-- The user's dependent: :destroy associations, in the order Rails destroys them.
-- name: DeleteUserSessions :exec
DELETE FROM sessions WHERE user_id = $1;

-- name: DeleteUserWebauthnCredentials :exec
DELETE FROM webauthn_credentials WHERE user_id = $1;

-- name: DeleteInvitationsByInviter :exec
DELETE FROM invitations WHERE inviter_id = $1;

-- name: DeleteUserAccountShares :exec
DELETE FROM account_shares WHERE user_id = $1;

-- name: DeleteUser :exec
DELETE FROM users WHERE id = $1;

-- invitations.find_by(email:) with extend_queries: the encrypted value or,
-- for rows from before encryption, the plain one.
-- name: FindFamilyInvitationByEmail :one
SELECT id FROM invitations
WHERE family_id = @family_id AND email = ANY(@emails::text[])
LIMIT 1;

-- name: GetFamilyInvitation :one
SELECT id FROM invitations WHERE family_id = @family_id AND id = @id;

-- name: DeleteInvitation :exec
DELETE FROM invitations WHERE id = $1;

-- name: InvitationTokenExists :one
SELECT EXISTS (SELECT 1 FROM invitations WHERE token = ANY(@tokens::text[]))::boolean;

-- name: PendingInvitationInFamily :one
SELECT EXISTS (
  SELECT 1 FROM invitations
  WHERE accepted_at IS NULL AND expires_at > @now AND family_id = @family_id AND email = ANY(@emails::text[])
)::boolean;

-- name: PendingInvitationElsewhere :one
SELECT EXISTS (
  SELECT 1 FROM invitations
  WHERE accepted_at IS NULL AND expires_at > @now AND family_id <> @family_id AND email = ANY(@emails::text[])
)::boolean;

-- name: DeleteExpiredInvitationDuplicates :exec
DELETE FROM invitations
WHERE family_id = @family_id AND accepted_at IS NULL AND expires_at <= @now AND email = ANY(@emails::text[]);

-- name: InsertInvitation :one
INSERT INTO invitations (email, role, token, family_id, inviter_id, expires_at, created_at, updated_at)
VALUES (@email, @role, @token, @family_id, @inviter_id, @expires_at, @now, @now)
RETURNING id;

-- name: GetSettingRow :one
SELECT id, value FROM settings WHERE var = $1;

-- name: InsertSetting :exec
INSERT INTO settings (var, value, created_at, updated_at) VALUES (@var, @value, @now, @now);

-- name: UpdateSetting :exec
UPDATE settings SET value = @value, updated_at = @now WHERE id = @id;

-- Syncable#sync_later takes the family's row lock first.
-- name: LockFamily :exec
SELECT id FROM families WHERE id = $1 FOR UPDATE;

-- Sync.visible for the family.
-- name: FamilyHasVisibleSync :one
SELECT EXISTS (
  SELECT 1 FROM syncs
  WHERE syncable_type = 'Family' AND syncable_id = @family_id
    AND status IN ('pending', 'syncing') AND created_at > @visible_after AND cancel_requested_at IS NULL
)::boolean;

-- Sync.joinable without a parent, newest first; the visible ones are
-- already ruled out by the caller.
-- name: JoinableFamilySync :one
SELECT id, status, window_start_date, window_end_date
FROM syncs
WHERE syncable_type = 'Family' AND syncable_id = @family_id AND parent_id IS NULL
  AND (
    (status IN ('pending', 'syncing') AND created_at > @visible_after AND cancel_requested_at IS NULL)
    OR (status = 'pending' AND cancel_requested_at IS NULL AND last_attempted_at > @attempted_after AND created_at > @created_after)
  )
  AND COALESCE((data ->> 'balances_only')::boolean, false) = false
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- Sync#take_request: a sync locked by its job or finalizer takes no request.
-- name: LockSyncTakingRequests :one
SELECT status FROM syncs
WHERE id = $1 AND status IN ('pending', 'syncing')
FOR UPDATE SKIP LOCKED;

-- name: ClearSyncWindow :exec
UPDATE syncs SET window_start_date = NULL, window_end_date = NULL, updated_at = @now WHERE id = @id;

-- name: InsertFamilySync :one
INSERT INTO syncs (syncable_type, syncable_id, status, created_at, updated_at)
VALUES ('Family', @family_id, 'pending', @now, @now)
RETURNING id;

-- Sync#update_family_sync_timestamp
-- name: TouchFamilySyncActivity :exec
UPDATE families SET latest_sync_activity_at = @now, updated_at = @now WHERE id = @id;

-- name: VisibleFamilySyncs :many
SELECT id, status, parent_id, full_resync_requested
FROM syncs
WHERE syncable_type = 'Family' AND syncable_id = @family_id
  AND status IN ('pending', 'syncing') AND created_at > @visible_after AND cancel_requested_at IS NULL
FOR UPDATE;

-- Every sync below the given one, with its depth.
-- name: SyncDescendants :many
WITH RECURSIVE tree AS (
  SELECT s.id, s.parent_id, s.status, s.full_resync_requested, s.syncable_type, s.syncable_id
  FROM syncs s WHERE s.parent_id = @id
  UNION ALL
  SELECT s.id, s.parent_id, s.status, s.full_resync_requested, s.syncable_type, s.syncable_id
  FROM syncs s JOIN tree t ON s.parent_id = t.id
)
SELECT id, parent_id, status, full_resync_requested, syncable_type, syncable_id FROM tree;

-- name: RequestSyncCancel :exec
UPDATE syncs SET cancel_requested_at = @now, updated_at = @now WHERE id = @id;

-- name: MarkSyncStale :exec
UPDATE syncs SET status = 'stale', updated_at = @now WHERE id = @id;

-- name: RequestFullResync :exec
UPDATE syncs SET full_resync_requested = TRUE WHERE id = $1;
