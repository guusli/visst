-- Transfer and duplicate writes: Transaction::TransferLink#link!,
-- #link_to_account! and #unlink!, Transaction#merge_into! and
-- #dismiss_duplicate_suggestion!.

-- A transfer leg as Transfer's validations and confirm! read it.
-- name: TransferLegFacts :one
SELECT t.id, t.kind, e.id AS entry_id, e.account_id, e.date, e.amount::numeric(19, 4)::text AS amount, e.currency,
  a.family_id, a.name AS account_name, a.accountable_type, (a.classification = 'liability')::boolean AS liability
FROM transactions t
JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
JOIN accounts a ON a.id = e.account_id
WHERE t.id = @id;

-- The entry of each of these transactions.
-- name: TransactionEntryIDs :many
SELECT e.entryable_id::uuid AS transaction_id, e.id
FROM entries e
WHERE e.entryable_type = 'Transaction' AND e.entryable_id = ANY(@transaction_ids::uuid[]);

-- Transfer.lock.find(id)
-- name: LockTransfer :one
SELECT id, status FROM transfers WHERE id = @id FOR UPDATE;

-- name: ConfirmTransfer :exec
UPDATE transfers SET status = 'confirmed', updated_at = @now WHERE id = @id;

-- name: InsertConfirmedTransfer :exec
INSERT INTO transfers (id, inflow_transaction_id, outflow_transaction_id, status, created_at, updated_at)
VALUES (gen_random_uuid(), @inflow_transaction_id, @outflow_transaction_id, 'confirmed', @now, @now);

-- Transaction#update!(kind:), which touches its entry when it changed.
-- name: SetTransactionKind :execrows
UPDATE transactions SET kind = @kind, updated_at = @now WHERE id = @id AND kind IS DISTINCT FROM @kind;

-- The side of a transfer that no bank reports, added by the user.
-- name: InsertTransferTransaction :one
INSERT INTO transactions (id, kind, created_at, updated_at) VALUES (gen_random_uuid(), @kind, @now, @now)
RETURNING id;

-- name: InsertTransferEntry :exec
INSERT INTO entries (id, account_id, amount, currency, date, entryable_id, entryable_type, name, user_modified, created_at, updated_at)
VALUES (gen_random_uuid(), @account_id, @amount::numeric, @currency, @date, @transaction_id, 'Transaction', @name, true, @now, @now);

-- Transaction::TransferLink#fee_accounts
-- name: TransferFeeAccountIDs :many
SELECT accounts.id FROM accounts
WHERE accounts.id IN (
  SELECT entries.account_id FROM transactions
  INNER JOIN entries ON entries.entryable_type = 'Transaction' AND entries.entryable_id = transactions.id
  WHERE transactions.transfer_id = @transfer_id
);

-- The fee transactions of a transfer, with their entries if any.
-- name: TransferFeeTransactions :many
SELECT t.id, e.id AS entry_id
FROM transactions t
LEFT JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
WHERE t.transfer_id = @transfer_id
ORDER BY t.id;

-- RejectedTransfer.find_or_create_by!
-- name: RejectTransferPair :exec
INSERT INTO rejected_transfers (id, inflow_transaction_id, outflow_transaction_id, created_at, updated_at)
SELECT gen_random_uuid(), @inflow_transaction_id, @outflow_transaction_id, @now, @now
WHERE NOT EXISTS (
  SELECT 1 FROM rejected_transfers
  WHERE inflow_transaction_id = @inflow_transaction_id AND outflow_transaction_id = @outflow_transaction_id
);

-- Transaction#merge_candidates.unscope(:limit).find_by(id:)
-- name: MergeCandidateEntry :one
SELECT e.id
FROM entries e
JOIN transactions t ON t.id = e.entryable_id AND e.entryable_type = 'Transaction'
WHERE e.account_id = @account_id
  AND e.id <> @entry_id
  AND e.currency IS NOT DISTINCT FROM sqlc.narg(currency)::text
  AND COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', '')
  AND e.parent_entry_id IS NULL
  AND e.id = @into_id
LIMIT 1;

-- What merge_with_duplicate! reads from the pending entry.
-- name: PendingMergeFacts :one
SELECT e.id, e.external_id, e.source, t.category_id,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Transaction' AND asa.record_id = t.id
  )::boolean AS has_attachments,
  (
    SELECT count(*) FROM active_storage_attachments asa
    WHERE asa.record_type = 'Transaction' AND asa.record_id = @posted_transaction_id::uuid AND asa.name = 'attachments'
  )::integer AS posted_attachments
FROM entries e
JOIN transactions t ON t.id = e.entryable_id AND e.entryable_type = 'Transaction'
WHERE e.id = @id;

-- Transaction.where(id: [pending, posted]).order(:id).lock
-- name: LockMergeTransactions :many
SELECT id FROM transactions WHERE id = ANY(@ids::uuid[]) ORDER BY id FOR UPDATE;

-- name: LockEntry :one
SELECT id FROM entries WHERE id = @id FOR UPDATE;

-- Appends a manual_merge record to the posted transaction's extra, turning
-- a legacy single record into a list.
-- name: AppendManualMerge :exec
UPDATE transactions
SET extra = extra || jsonb_build_object('manual_merge',
  CASE jsonb_typeof(extra -> 'manual_merge')
    WHEN 'array' THEN extra -> 'manual_merge'
    WHEN 'object' THEN jsonb_build_array(extra -> 'manual_merge')
    ELSE '[]'::jsonb
  END || jsonb_build_array(@record::jsonb)),
  updated_at = @now
WHERE id = @id;

-- name: SetMergedCategory :execrows
UPDATE transactions SET category_id = @category_id, updated_at = @now
WHERE id = @id AND category_id IS DISTINCT FROM @category_id;

-- Transaction#carry_over_user_additions: the pending transaction's tags the
-- posted one lacks, as from.tags.where.not(id: to.tags.select(:id)) reads them.
-- name: CarryOverTagIDs :many
SELECT tags.id FROM tags
INNER JOIN taggings ON tags.id = taggings.tag_id
WHERE taggings.taggable_id = @from_transaction_id AND taggings.taggable_type = 'Transaction'
  AND tags.id NOT IN (
    SELECT tags.id FROM tags
    INNER JOIN taggings ON tags.id = taggings.tag_id
    WHERE taggings.taggable_id = @to_transaction_id AND taggings.taggable_type = 'Transaction'
  );

-- The potential_posted_match of a transaction's extra, as stored.
-- name: PotentialPostedMatch :one
SELECT (extra -> 'potential_posted_match')::jsonb AS potential_posted_match
FROM transactions WHERE id = @id;

-- Transaction#dismiss_duplicate_suggestion!
-- name: DismissPotentialPostedMatch :execrows
UPDATE transactions
SET extra = jsonb_set(extra, '{potential_posted_match,dismissed}', 'true'::jsonb), updated_at = @now
WHERE id = @id AND (extra -> 'potential_posted_match' -> 'dismissed') IS DISTINCT FROM 'true'::jsonb;
