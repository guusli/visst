-- Transaction writes: Transaction::UserEdit, Transaction::BulkEdit,
-- Entry#destroy and Entry#unlock_for_sync!, and the account syncs they ask for.

-- An entry as the writes read and change it.
-- name: WriteEntry :one
SELECT
  e.id, e.account_id, e.entryable_id AS transaction_id, e.date, e.amount::numeric(19, 4)::text AS amount,
  e.name, e.notes, e.excluded, e.user_modified, e.import_locked, e.locked_attributes, e.parent_entry_id
FROM entries e
WHERE e.id = @id AND e.entryable_type = 'Transaction';

-- Transaction#lock!
-- name: LockWriteTransaction :one
SELECT id, category_id, merchant_id, kind, locked_attributes,
  (extra ? 'auto_excluded_stale_pending')::boolean AS auto_excluded_mark
FROM transactions
WHERE id = @id
FOR UPDATE;

-- name: SaveEntryEdit :exec
UPDATE entries
SET name = @name, date = @date, amount = @amount::numeric, notes = @notes, excluded = @excluded,
  user_modified = @user_modified, import_locked = @import_locked, locked_attributes = @locked_attributes,
  updated_at = @updated_at
WHERE id = @id;

-- name: SaveTransactionEdit :exec
UPDATE transactions
SET category_id = @category_id, merchant_id = @merchant_id, kind = @kind, locked_attributes = @locked_attributes,
  updated_at = @updated_at
WHERE id = @id;

-- Entry#clear_auto_excluded_pending_mark
-- name: ClearAutoExcludedPendingMark :exec
UPDATE transactions
SET extra = extra - 'auto_excluded_stale_pending'::text
WHERE id = @id AND transactions.extra ->> 'auto_excluded_stale_pending' IS NOT NULL;

-- Transaction.supersede_automatic_category_claims!
-- name: SupersedeAutomaticCategoryClaims :exec
UPDATE data_enrichments
SET metadata = COALESCE(metadata, '{}'::jsonb) || '{"superseded": true}'::jsonb
WHERE enrichable_type = 'Transaction' AND enrichable_id = @transaction_id
  AND attribute_name = 'category_id' AND source IN ('ai', 'bayes');

-- Transaction#clear_merchant_unlinked_association
-- name: ClearMerchantUnlinkedAssociation :exec
DELETE FROM family_merchant_associations fma
WHERE fma.family_id = @family_id AND fma.merchant_id = @merchant_id
  AND EXISTS (SELECT 1 FROM merchants m WHERE m.id = @merchant_id AND m.type = 'ProviderMerchant');

-- Transaction#record_category_usage!
-- name: TouchCategoryLastUsed :exec
UPDATE categories SET last_used_at = @now, updated_at = @now WHERE id = @id;

-- name: FamilyCategoryID :one
SELECT id FROM categories WHERE family_id = @family_id AND id = @id;

-- name: FamilyTagIDs :many
SELECT id FROM tags WHERE family_id = @family_id AND id = ANY(@ids::uuid[]);

-- name: TransactionTaggedIDs :many
SELECT tag_id FROM taggings WHERE taggable_type = 'Transaction' AND taggable_id = @transaction_id;

-- name: DeleteTransactionTaggings :exec
DELETE FROM taggings
WHERE taggable_type = 'Transaction' AND taggable_id = @transaction_id AND tag_id = ANY(@tag_ids::uuid[]);

-- name: InsertTransactionTagging :exec
INSERT INTO taggings (id, tag_id, taggable_id, taggable_type, created_at, updated_at)
VALUES (gen_random_uuid(), @tag_id, @transaction_id, 'Transaction', @now, @now);

-- Transaction::BulkEdit#update!: the selected entries the user may annotate,
-- split parents left out, and whether the user may also write to each.
-- name: BulkEditableEntries :many
SELECT DISTINCT e.id,
  (a.owner_id = @user_id OR (sh.user_id = @user_id AND sh.permission = 'full_control'))::boolean AS writable
FROM entries e
INNER JOIN accounts a ON a.id = e.account_id
LEFT OUTER JOIN account_shares sh ON sh.account_id = a.id
WHERE a.family_id = @family_id
  AND (a.owner_id = @user_id OR (sh.user_id = @user_id AND sh.permission IN ('full_control', 'read_write')))
  AND NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = e.id)
  AND e.id = ANY(@entry_ids::uuid[]);

-- Current.accessible_entries.transactions.where(id:)
-- name: AccessibleTransactionEntryIDs :many
SELECT DISTINCT e.id
FROM entries e
INNER JOIN accounts a ON a.id = e.account_id
LEFT OUTER JOIN account_shares sh ON sh.account_id = a.id
WHERE a.family_id = @family_id
  AND (a.owner_id = @user_id OR sh.user_id = @user_id)
  AND e.entryable_type = 'Transaction'
  AND e.id = ANY(@entry_ids::uuid[]);

-- Entry.lock_for_bulk_update!: transactions first, then entries, by id.
-- name: LockBulkTransactions :many
SELECT t.id FROM transactions t
WHERE t.id IN (SELECT e.entryable_id FROM entries e WHERE e.id = ANY(@entry_ids::uuid[]) AND e.entryable_type = 'Transaction')
ORDER BY t.id
FOR UPDATE;

-- name: LockBulkEntries :many
SELECT e.id FROM entries e WHERE e.id = ANY(@entry_ids::uuid[]) ORDER BY e.id FOR UPDATE OF e;

-- The entries among these that are a leg of a transfer.
-- name: TransferLegEntryIDs :many
SELECT e.id FROM entries e
JOIN transactions t ON t.id = e.entryable_id
WHERE e.id = ANY(@entry_ids::uuid[]) AND e.entryable_type = 'Transaction'
  AND EXISTS (SELECT 1 FROM transfers tr WHERE tr.inflow_transaction_id = t.id OR tr.outflow_transaction_id = t.id);

-- EntryScheduledSyncJob.schedule_for_entries: one entry per account and date.
-- name: ScheduledSyncCandidates :many
SELECT DISTINCT ON (entries.account_id, entries.date) entries.id, entries.account_id, entries.date
FROM entries
WHERE entries.id = ANY(@entry_ids::uuid[]) AND entries.date >= @since
ORDER BY entries.account_id, entries.date;

-- Transaction::BulkEdit#destroy!: the selected entries in accounts the user
-- may write to, split parts left out, as Rails loads them.
-- name: BulkDestroyableEntries :many
SELECT entries.id, entries.account_id
FROM entries
INNER JOIN accounts ON entries.account_id = accounts.id
WHERE accounts.family_id = @family_id
  AND entries.account_id = ANY(@account_ids::uuid[])
  AND entries.parent_entry_id IS NULL
  AND entries.id = ANY(@entry_ids::uuid[]);

-- What destroying an entry takes with it.
-- name: DestroyEntryFacts :one
SELECT
  e.id, e.entryable_type, e.entryable_id,
  ARRAY(SELECT ce.id FROM entries ce WHERE ce.parent_entry_id = e.id ORDER BY ce.id)::uuid[] AS child_ids,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Transaction' AND asa.record_id = e.entryable_id
  )::boolean AS has_attachments
FROM entries e
WHERE e.id = @id;

-- The transfers a transaction is a leg of, with the other leg.
-- name: TransactionTransfersForDestroy :many
SELECT tr.id, tr.status,
  CASE WHEN tr.inflow_transaction_id = @transaction_id THEN tr.outflow_transaction_id ELSE tr.inflow_transaction_id END::uuid AS other_transaction_id,
  EXISTS (SELECT 1 FROM transactions f WHERE f.transfer_id = tr.id)::boolean AS has_fees
FROM transfers tr
WHERE tr.inflow_transaction_id = @transaction_id OR tr.outflow_transaction_id = @transaction_id
ORDER BY (tr.inflow_transaction_id = @transaction_id) DESC;

-- Transfer#release_transactions: the surviving leg goes back to standard.
-- name: ReleaseTransferLegKind :execrows
UPDATE transactions
SET kind = 'standard', updated_at = @now
WHERE id = @id AND kind IN ('funds_movement', 'cc_payment', 'loan_payment');

-- name: TouchTransactionEntry :exec
UPDATE entries SET updated_at = @now WHERE entryable_type = 'Transaction' AND entryable_id = @transaction_id;

-- name: ClearTransactionEntryIdempotencyKey :exec
UPDATE entries
SET idempotency_key = NULL, updated_at = @now
WHERE entryable_type = 'Transaction' AND entryable_id = @transaction_id
  AND idempotency_key IS NOT NULL AND btrim(idempotency_key, E' \t\n\r\f\v') <> '';

-- name: DeleteTransfer :exec
DELETE FROM transfers WHERE id = @id;

-- name: DeleteAllTransactionTaggings :exec
DELETE FROM taggings WHERE taggable_type = 'Transaction' AND taggable_id = @transaction_id;

-- name: DeleteDataEnrichments :exec
DELETE FROM data_enrichments WHERE enrichable_type = @enrichable_type AND enrichable_id = @enrichable_id;

-- name: DeleteRejectedTransfers :exec
DELETE FROM rejected_transfers WHERE inflow_transaction_id = @transaction_id OR outflow_transaction_id = @transaction_id;

-- name: DeleteTransaction :exec
DELETE FROM transactions WHERE id = @id;

-- name: DeleteEntry :exec
DELETE FROM entries WHERE id = @id;

-- Syncable#sync_later for an account.

-- name: LockAccount :exec
SELECT id FROM accounts WHERE id = @id FOR UPDATE;

-- Entry.sync_account_from: a visible sync of the account that is running.
-- name: RunningAccountSync :one
SELECT id FROM syncs
WHERE syncable_type = 'Account' AND syncable_id = @account_id
  AND status IN ('pending', 'syncing') AND created_at > @visible_since AND cancel_requested_at IS NULL
  AND status = 'syncing'
ORDER BY id
LIMIT 1;

-- name: LockSyncStatus :one
SELECT status, full_resync_requested FROM syncs WHERE id = @id FOR UPDATE;

-- name: RequestFullResync :exec
UPDATE syncs SET full_resync_requested = true, updated_at = @now WHERE id = @id;

-- name: RequestFullResyncColumns :exec
UPDATE syncs SET full_resync_requested = true WHERE id = @id;

-- Sync.joinable, newest first, optionally only syncs without a parent or
-- only visible ones.
-- name: JoinableAccountSync :one
SELECT id FROM syncs
WHERE syncable_type = 'Account' AND syncable_id = @account_id
  AND (
    (status IN ('pending', 'syncing') AND created_at > @visible_since AND cancel_requested_at IS NULL)
    OR (status = 'pending' AND cancel_requested_at IS NULL AND last_attempted_at > @attempted_since AND created_at > @max_age_since)
  )
  AND COALESCE((data ->> 'balances_only')::boolean, false) = false
  AND (NOT sqlc.arg(without_parent)::boolean OR parent_id IS NULL)
  AND (NOT sqlc.arg(visible_only)::boolean OR (status IN ('pending', 'syncing') AND created_at > @visible_since AND cancel_requested_at IS NULL))
ORDER BY created_at DESC, id DESC
LIMIT 1;

-- Sync#take_request
-- name: TakeSyncRequest :one
SELECT status, window_start_date, window_end_date FROM syncs
WHERE id = @id AND status IN ('pending', 'syncing')
FOR UPDATE SKIP LOCKED;

-- name: SetSyncWindow :exec
UPDATE syncs SET window_start_date = @window_start_date, window_end_date = @window_end_date, updated_at = @now WHERE id = @id;

-- name: InsertAccountSync :one
INSERT INTO syncs (id, syncable_type, syncable_id, status, window_start_date, created_at, updated_at)
VALUES (gen_random_uuid(), 'Account', @account_id, 'pending', @window_start_date, @now, @now)
RETURNING id;

-- Sync#update_family_sync_timestamp
-- name: TouchFamilySyncActivity :exec
UPDATE families SET latest_sync_activity_at = @now, updated_at = @now WHERE id = @id;

-- name: AccountFamilyID :one
SELECT family_id FROM accounts WHERE id = @id;
