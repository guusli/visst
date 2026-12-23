-- name: ListTags :many
SELECT id, name, color
FROM tags
WHERE family_id = $1
ORDER BY name, id;

-- Category.alphabetically_by_hierarchy: each parent followed by its children.
-- name: ListCategoriesByHierarchy :many
SELECT c.id, c.name, c.color, c.parent_id, c.lucide_icon
FROM categories c
LEFT OUTER JOIN categories parents_categories ON parents_categories.id = c.parent_id
WHERE c.family_id = $1
ORDER BY COALESCE(parents_categories.name, c.name), parents_categories.name IS NOT NULL, c.name, c.id;

-- name: GetFamilySettings :one
SELECT id, name, currency, country, timezone, month_start_day, default_account_sharing,
  auto_generate_transaction_names, categories_locked, auto_sync_on_login
FROM families
WHERE id = $1;

-- Family#assigned_merchants_for: merchants on transactions in accounts the
-- user can see, whatever the account's status.
-- name: AssignedMerchantIDs :many
SELECT DISTINCT t.merchant_id::uuid AS merchant_id
FROM transactions t
JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
WHERE e.account_id IN (
    SELECT DISTINCT a.id
    FROM accounts a
    LEFT OUTER JOIN account_shares sh ON sh.account_id = a.id
    WHERE a.family_id = @family_id
      AND (a.owner_id = @user_id OR sh.user_id = @user_id)
  )
  AND t.merchant_id IS NOT NULL;

-- FamilyMerchantAssociation.recently_unlinked
-- name: RecentlyUnlinkedMerchantIDs :many
SELECT merchant_id
FROM family_merchant_associations
WHERE family_id = @family_id
  AND unlinked_at >= @since
  AND unlinked_at IS NOT NULL;

-- name: FamilyMerchantIDs :many
SELECT id FROM merchants WHERE type = 'FamilyMerchant' AND family_id = $1;

-- Merchant.alphabetically, as Rails asks for it: ties on name keep the order
-- Postgres gives the same query.
-- name: ListMerchantsByID :many
SELECT m.id, m.name, m.logo_url, m.type, m.color, m.website_url,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Merchant' AND asa.record_id = m.id AND asa.name = 'logo'
  )::boolean AS uploaded_logo
FROM merchants m
WHERE m.id = ANY(@ids::uuid[])
ORDER BY m.name;

-- name: ListActiveMembers :many
SELECT u.id, u.first_name, u.last_name, u.email, u.role,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'User' AND asa.record_id = u.id AND asa.name = 'profile_image'
  )::boolean AS has_picture
FROM users u
WHERE u.family_id = $1 AND u.active = TRUE
ORDER BY u.created_at;

-- Invitation.pending
-- name: ListPendingInvitations :many
SELECT id, email, role, expires_at, token
FROM invitations
WHERE family_id = @family_id AND accepted_at IS NULL AND expires_at > @now
ORDER BY created_at;

-- name: ListSettings :many
SELECT var, value FROM settings;

-- name: ListPasskeys :many
SELECT id, nickname, created_at, last_used_at
FROM webauthn_credentials
WHERE user_id = $1
ORDER BY created_at;

-- name: FamilyHasActiveAccounts :one
SELECT EXISTS (SELECT 1 FROM accounts WHERE family_id = $1 AND status = 'active');

-- Syncable#syncing? and #latest_sync_record for the family.
-- name: FamilySyncState :one
SELECT
  EXISTS (
    SELECT 1 FROM syncs v
    WHERE v.syncable_type = 'Family' AND v.syncable_id = sqlc.arg(family_id)::uuid
      AND v.status IN ('pending', 'syncing')
      AND v.created_at > sqlc.arg(visible_after)::timestamp
      AND v.cancel_requested_at IS NULL
  )::boolean AS syncing,
  (SELECT l.created_at FROM syncs l
    WHERE l.syncable_type = 'Family' AND l.syncable_id = sqlc.arg(family_id)::uuid
    ORDER BY l.created_at DESC, l.id DESC LIMIT 1)::timestamp AS last_created_at,
  (SELECT c.completed_at FROM syncs c
    WHERE c.syncable_type = 'Family' AND c.syncable_id = sqlc.arg(family_id)::uuid AND c.status = 'completed'
    ORDER BY c.created_at DESC, c.id DESC LIMIT 1)::timestamp AS last_completed_at;
