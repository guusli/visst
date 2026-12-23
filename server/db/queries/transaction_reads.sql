-- Api::V1::TransactionJson#transaction_json for any transactions, in no
-- particular order. The select list must stay identical to
-- SearchTransactionsPage: the rows convert to SearchTransactionsPageRow.
-- name: TransactionRowsByID :many
SELECT
  e.id AS entry_id, t.id AS transaction_id, e.date, e.name, e.amount::numeric(19, 4)::text AS amount, e.currency,
  (COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))::boolean AS pending,
  e.excluded, t.kind, (e.parent_entry_id IS NOT NULL)::boolean AS split_part,
  COALESCE(
    jsonb_typeof(t.extra -> 'potential_posted_match') = 'object'
    AND t.extra -> 'potential_posted_match' <> '{}'::jsonb
    AND (t.extra -> 'potential_posted_match' -> 'dismissed') IS DISTINCT FROM 'true'::jsonb,
    false
  )::boolean AS has_potential_duplicate,
  a.id AS account_id, a.name AS account_name,
  COALESCE(
    a.owner_id = @user_id
    OR EXISTS (
      SELECT 1 FROM account_shares sh
      WHERE sh.account_id = a.id AND sh.user_id = @user_id AND sh.permission IN ('full_control', 'read_write')
    ),
    false
  )::boolean AS annotatable,
  c.id AS category_id, c.name AS category_name, c.color AS category_color, c.parent_id AS category_parent_id, c.lucide_icon AS category_icon,
  ti.id AS inflow_transfer_id, ti.status AS inflow_transfer_status, COALESCE(a.accountable_type = 'Loan', false)::boolean AS inflow_transfer_categorizable,
  ti_outflow_entry.account_id AS outflow_leg_account_id,
  oc.id AS outflow_category_id, oc.name AS outflow_category_name, oc.color AS outflow_category_color,
  oc.parent_id AS outflow_category_parent_id, oc.lucide_icon AS outflow_category_icon,
  tout.id AS outflow_transfer_id, tout.status AS outflow_transfer_status,
  COALESCE(tout_inflow_account.accountable_type = 'Loan', false)::boolean AS outflow_transfer_categorizable,
  m.id AS merchant_id, m.name AS merchant_name, m.logo_url AS merchant_logo_url, m.type AS merchant_type,
  m.color AS merchant_color, m.website_url AS merchant_website_url,
  EXISTS (
    SELECT 1 FROM active_storage_attachments asa
    WHERE asa.record_type = 'Merchant' AND asa.record_id = m.id AND asa.name = 'logo'
  )::boolean AS merchant_uploaded_logo
FROM transactions t
JOIN entries e ON e.entryable_id = t.id AND e.entryable_type = 'Transaction'
JOIN accounts a ON a.id = e.account_id
LEFT JOIN categories c ON c.id = t.category_id
LEFT JOIN merchants m ON m.id = t.merchant_id
LEFT JOIN transfers ti ON ti.inflow_transaction_id = t.id
LEFT JOIN transactions ti_outflow ON ti_outflow.id = ti.outflow_transaction_id
LEFT JOIN entries ti_outflow_entry ON ti_outflow_entry.entryable_type = 'Transaction' AND ti_outflow_entry.entryable_id = ti.outflow_transaction_id
LEFT JOIN categories oc ON oc.id = ti_outflow.category_id
LEFT JOIN transfers tout ON tout.outflow_transaction_id = t.id
LEFT JOIN entries tout_inflow_entry ON tout_inflow_entry.entryable_type = 'Transaction' AND tout_inflow_entry.entryable_id = tout.inflow_transaction_id
LEFT JOIN accounts tout_inflow_account ON tout_inflow_account.id = tout_inflow_entry.account_id
WHERE t.id = ANY(@transaction_ids::uuid[]);

-- One transaction's entry with what the details need, and the user's
-- Account#permission_for on its account: 'owner', a share's permission, or
-- '' when the account is not shared with them.
-- name: TransactionEntry :one
SELECT
  e.id, e.entryable_id AS transaction_id, e.account_id, a.family_id, e.name, e.amount::numeric(19, 4)::text AS amount,
  (e.amount < 0)::boolean AS negative, e.currency, e.notes, e.excluded, e.user_modified, e.import_locked,
  e.external_id, e.parent_entry_id,
  EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = e.id)::boolean AS split_parent,
  t.kind, t.category_id,
  (COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))::boolean AS pending,
  COALESCE(CASE
    WHEN jsonb_typeof(t.extra -> 'potential_posted_match') = 'object'
      AND t.extra -> 'potential_posted_match' <> '{}'::jsonb
      AND (t.extra -> 'potential_posted_match' -> 'dismissed') IS DISTINCT FROM 'true'::jsonb
    THEN t.extra -> 'potential_posted_match' ->> 'entry_id'
  END, '')::text AS potential_duplicate_entry_id,
  COALESCE(CASE
    WHEN a.owner_id = @user_id THEN 'owner'
    ELSE (SELECT sh.permission FROM account_shares sh WHERE sh.account_id = a.id AND sh.user_id = @user_id LIMIT 1)
  END, '')::text AS permission
FROM entries e
JOIN accounts a ON a.id = e.account_id
JOIN transactions t ON t.id = e.entryable_id
WHERE e.id = @entry_id AND e.entryable_type = 'Transaction';

-- name: EntryTransactionID :one
SELECT entryable_id, entryable_type FROM entries WHERE id = @entry_id;

-- Account#permission_for for each account, '' for none.
-- name: AccountPermissions :many
SELECT
  a.id,
  COALESCE(CASE
    WHEN a.owner_id = @user_id THEN 'owner'
    ELSE (SELECT sh.permission FROM account_shares sh WHERE sh.account_id = a.id AND sh.user_id = @user_id LIMIT 1)
  END, '')::text AS permission
FROM accounts a
WHERE a.id = ANY(@account_ids::uuid[]);

-- name: TransactionTags :many
SELECT tg.id, tg.name, tg.color
FROM taggings tgg
JOIN tags tg ON tg.id = tgg.tag_id
WHERE tgg.taggable_type = 'Transaction' AND tgg.taggable_id = @transaction_id;

-- name: TransactionAttachments :many
SELECT asa.id, b.filename, b.content_type, b.byte_size
FROM active_storage_attachments asa
JOIN active_storage_blobs b ON b.id = asa.blob_id
WHERE asa.record_type = 'Transaction' AND asa.record_id = @transaction_id AND asa.name = 'attachments'
ORDER BY asa.created_at, asa.id;

-- Transaction::Split#parts with their categories.
-- name: SplitParts :many
SELECT
  e.id, e.name, e.amount::numeric(19, 4)::text AS amount,
  c.id AS category_id, c.name AS category_name, c.color AS category_color, c.parent_id AS category_parent_id,
  c.lucide_icon AS category_icon
FROM entries e
LEFT JOIN transactions t ON e.entryable_type = 'Transaction' AND t.id = e.entryable_id
LEFT JOIN categories c ON c.id = t.category_id
WHERE e.parent_entry_id = @parent_entry_id
ORDER BY e.created_at, e.id;

-- Transaction#transfer (transfer_as_inflow first), its legs' entries and
-- fees: Transfer#has_fees? and the accounts of its fee transactions.
-- name: TransactionTransfer :one
SELECT
  tr.id, tr.status, tr.inflow_transaction_id, tr.outflow_transaction_id,
  ie.id AS inflow_entry_id, ie.account_id AS inflow_account_id,
  oe.id AS outflow_entry_id, oe.account_id AS outflow_account_id,
  (
    COALESCE((
      SELECT sum(fe.amount) FROM transactions ft
      JOIN entries fe ON fe.entryable_type = 'Transaction' AND fe.entryable_id = ft.id
      WHERE ft.transfer_id = tr.id AND fe.account_id = oe.account_id
    ), 0) > 0
    OR COALESCE((
      SELECT sum(fe.amount) FROM transactions ft
      JOIN entries fe ON fe.entryable_type = 'Transaction' AND fe.entryable_id = ft.id
      WHERE ft.transfer_id = tr.id AND fe.account_id = ie.account_id
    ), 0) > 0
  )::boolean AS has_fees,
  ARRAY(
    SELECT DISTINCT fe.account_id FROM transactions ft
    JOIN entries fe ON fe.entryable_type = 'Transaction' AND fe.entryable_id = ft.id
    JOIN accounts fa ON fa.id = fe.account_id
    WHERE ft.transfer_id = tr.id
  )::uuid[] AS fee_account_ids
FROM transfers tr
LEFT JOIN entries ie ON ie.entryable_type = 'Transaction' AND ie.entryable_id = tr.inflow_transaction_id
LEFT JOIN entries oe ON oe.entryable_type = 'Transaction' AND oe.entryable_id = tr.outflow_transaction_id
WHERE tr.inflow_transaction_id = @transaction_id OR tr.outflow_transaction_id = @transaction_id
ORDER BY (tr.inflow_transaction_id = @transaction_id) DESC
LIMIT 1;

-- Transaction#merge_candidates: booked entries of the same account and
-- currency, newest first.
-- name: MergeCandidateTransactionIDs :many
SELECT e.entryable_id::uuid AS transaction_id
FROM entries e
JOIN transactions t ON t.id = e.entryable_id AND e.entryable_type = 'Transaction'
WHERE e.account_id = @account_id
  AND e.id <> @entry_id
  AND e.currency IS NOT DISTINCT FROM sqlc.narg(currency)::text
  AND COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', '')
  AND e.parent_entry_id IS NULL
ORDER BY e.date DESC, e.created_at DESC
LIMIT 50;

-- Transaction::TransferLink#target_accounts, alphabetically.
-- name: TransferTargetAccounts :many
SELECT DISTINCT a.id, a.name
FROM accounts a
LEFT JOIN account_shares sh ON sh.account_id = a.id
WHERE a.family_id = @family_id
  AND (a.owner_id = @user_id OR (sh.user_id = @user_id AND sh.permission = 'full_control'))
  AND a.status IN ('draft', 'active')
  AND a.id <> @account_id
ORDER BY a.name;

-- The other side of every pair with this transaction the user rejected.
-- name: RejectedCounterpartIDs :many
SELECT rt.outflow_transaction_id AS counterpart_id FROM rejected_transfers rt WHERE rt.inflow_transaction_id = @transaction_id::uuid
UNION ALL
SELECT ro.inflow_transaction_id FROM rejected_transfers ro WHERE ro.outflow_transaction_id = @transaction_id::uuid;

-- Current.annotatable_entries.excluding_split_parents.uncategorized_transactions,
-- newest first, with what Transaction::Grouper::ByMerchantOrName groups by.
-- name: UncategorizedEntries :many
SELECT e.id, e.entryable_id::uuid AS transaction_id, e.name, (e.amount < 0)::boolean AS negative,
  m.id AS merchant_id, m.name AS merchant_name
FROM entries e
JOIN accounts a ON a.id = e.account_id
JOIN transactions t ON t.id = e.entryable_id AND e.entryable_type = 'Transaction'
LEFT JOIN merchants m ON m.id = t.merchant_id
WHERE a.family_id = @family_id
  AND (
    a.owner_id = @user_id
    OR EXISTS (
      SELECT 1 FROM account_shares sh
      WHERE sh.account_id = a.id AND sh.user_id = @user_id AND sh.permission IN ('full_control', 'read_write')
    )
  )
  AND NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = e.id)
  AND a.status IN ('draft', 'active')
  AND t.category_id IS NULL
  AND t.kind NOT IN ('funds_movement', 'cc_payment')
  AND e.excluded = false
-- Rails orders by date alone, so same-day rows come in whatever order
-- Postgres yields. Go breaks the tie as the transaction list does.
ORDER BY e.date DESC, e.created_at DESC, e.id DESC;

-- name: FamilyHasCategories :one
SELECT EXISTS (SELECT 1 FROM categories WHERE family_id = @family_id)::boolean;
