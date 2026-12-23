-- What writes share: Syncable#sync_later, Entry.sync_account_from and
-- deleting an entry with its enrichments.

-- name: LockFamily :exec
SELECT id FROM families WHERE id = $1 FOR UPDATE;

-- name: LockEnableBankingItem :one
SELECT id FROM enable_banking_items WHERE id = @id FOR UPDATE;

-- The sync Syncable#sync_later joins: Sync.joinable with no parent first,
-- then a visible one with any parent, newest first.
-- name: FindJoinableSync :one
SELECT id FROM syncs
WHERE syncable_type = @syncable_type AND syncable_id = @syncable_id
  AND COALESCE((data ->> 'balances_only')::boolean, false) = false
  AND (
    (status IN ('pending', 'syncing') AND created_at > @visible_after::timestamp AND cancel_requested_at IS NULL)
    OR (status = 'pending' AND cancel_requested_at IS NULL
      AND last_attempted_at > @attempted_after::timestamp AND created_at > @created_after::timestamp)
  )
  AND (parent_id IS NULL
    OR (status IN ('pending', 'syncing') AND created_at > @visible_after::timestamp AND cancel_requested_at IS NULL))
ORDER BY (parent_id IS NULL) DESC, created_at DESC, id DESC
LIMIT 1;

-- Sync#take_request's claim: a sync locked by its job or finalizer takes no
-- request.
-- name: ClaimSync :one
SELECT id, status, window_start_date, window_end_date FROM syncs
WHERE id = @id AND status IN ('pending', 'syncing')
FOR UPDATE SKIP LOCKED;

-- name: SetSyncWindow :exec
UPDATE syncs SET window_start_date = @window_start_date, window_end_date = @window_end_date, updated_at = @now
WHERE id = @id;

-- update_columns(full_resync_requested: true): no timestamps.
-- name: RequestFullResyncColumns :exec
UPDATE syncs SET full_resync_requested = true WHERE id = @id;

-- update!(full_resync_requested: true)
-- name: RequestFullResync :exec
UPDATE syncs SET full_resync_requested = true, updated_at = @now WHERE id = @id;

-- name: InsertSync :one
INSERT INTO syncs (syncable_type, syncable_id, status, window_start_date, window_end_date, created_at, updated_at)
VALUES (@syncable_type, @syncable_id, 'pending', @window_start_date, @window_end_date, @now, @now)
RETURNING id;

-- Sync#update_family_sync_timestamp: family.touch(:latest_sync_activity_at).
-- name: TouchFamilySyncActivity :exec
UPDATE families SET latest_sync_activity_at = @now, updated_at = @now WHERE id = @id;

-- The running sync Entry.sync_account_from flags instead of queueing
-- another: account.syncs.visible.where(status: "syncing").first.
-- name: FindRunningAccountSync :one
SELECT id FROM syncs
WHERE syncable_type = 'Account' AND syncable_id = @account_id
  AND status = 'syncing' AND created_at > @visible_after::timestamp AND cancel_requested_at IS NULL
ORDER BY id
LIMIT 1;

-- name: LockSyncForFlag :one
SELECT status, full_resync_requested FROM syncs WHERE id = @id FOR UPDATE;

-- name: DeleteDataEnrichments :exec
DELETE FROM data_enrichments WHERE enrichable_type = @enrichable_type AND enrichable_id = @enrichable_id;

-- name: DeleteEntry :exec
DELETE FROM entries WHERE id = @id;
