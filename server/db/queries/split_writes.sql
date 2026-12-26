-- Transaction::Split#with_lock: the original's transaction, then the
-- original entry, then the parts' transfers and transactions.

-- name: LockSplitTransaction :one
SELECT id, kind, merchant_id, COALESCE((extra -> 'exchange_rate')::text, 'null')::text AS exchange_rate,
  (COALESCE(extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))::boolean AS pending
FROM transactions
WHERE id = @id
FOR UPDATE;

-- name: LockSplitEntry :one
SELECT e.id, e.account_id, e.date, e.amount::numeric(19, 4)::text AS amount, e.currency, e.import_locked,
  e.reconciled_status, e.excluded, e.user_modified,
  EXISTS (SELECT 1 FROM entries c WHERE c.parent_entry_id = e.id)::boolean AS split_parent
FROM entries e
WHERE e.id = @id
FOR UPDATE;

-- name: LockSplitPartTransfers :exec
SELECT tr.id FROM transfers tr
WHERE tr.outflow_transaction_id IN (SELECT p.entryable_id FROM entries p WHERE p.parent_entry_id = @parent_entry_id::uuid)
  OR tr.inflow_transaction_id IN (SELECT p.entryable_id FROM entries p WHERE p.parent_entry_id = @parent_entry_id::uuid)
ORDER BY tr.id
FOR UPDATE;

-- name: LockSplitPartTransactions :exec
SELECT t.id FROM transactions t
WHERE t.id IN (SELECT p.entryable_id FROM entries p WHERE p.parent_entry_id = @parent_entry_id::uuid)
ORDER BY t.id
FOR UPDATE;

-- Transaction::Split#parts, in the order they were added.
-- name: SplitPartsForSave :many
SELECT e.id, e.name, e.amount::numeric(19, 4)::text AS amount, t.id AS transaction_id, t.category_id, t.kind
FROM entries e
JOIN transactions t ON e.entryable_type = 'Transaction' AND t.id = e.entryable_id
WHERE e.parent_entry_id = @parent_entry_id
ORDER BY e.created_at, e.id;

-- name: InsertSplitPartTransaction :one
INSERT INTO transactions (id, category_id, merchant_id, kind, extra, locked_attributes, created_at, updated_at)
VALUES (gen_random_uuid(), @category_id, @merchant_id, @kind, @extra, @locked_attributes, @now, @now)
RETURNING id;

-- name: InsertSplitPartEntry :exec
INSERT INTO entries (id, account_id, parent_entry_id, date, currency, import_locked, reconciled_status, name, amount,
  entryable_type, entryable_id, created_at, updated_at)
VALUES (gen_random_uuid(), @account_id, @parent_entry_id, @date, @currency, @import_locked, @reconciled_status, @name,
  @amount::numeric, 'Transaction', @transaction_id, @now, @now);

-- name: UpdateSplitPartEntry :exec
UPDATE entries SET name = @name, amount = @amount::numeric, updated_at = @now WHERE id = @id;

-- Transaction#update!(category_id:), then lock_attr!(:category_id) when
-- there is one.
-- name: UpdateSplitPartCategory :exec
UPDATE transactions
SET category_id = @category_id,
  locked_attributes = CASE WHEN @lock::boolean
    THEN locked_attributes || jsonb_build_object('category_id', @stamp::text)
    ELSE locked_attributes END,
  updated_at = @now
WHERE id = @id;

-- name: UpdateSplitOriginal :exec
UPDATE entries SET excluded = @excluded, user_modified = @user_modified, updated_at = @now WHERE id = @id;
