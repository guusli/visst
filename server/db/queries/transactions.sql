-- name: AccessibleAccountIDs :many
SELECT a.id
FROM accounts a
WHERE a.family_id = @family_id
  AND (
    a.owner_id = @user_id
    OR EXISTS (SELECT 1 FROM account_shares sh WHERE sh.account_id = a.id AND sh.user_id = @user_id)
  );

-- The filters of Transaction::Search that the API offers. Every optional
-- filter is off when its parameter is empty. Keep in sync with
-- SearchTransactionsPage, which repeats the same WHERE clause.
-- name: CountTransactions :one
SELECT count(*)
FROM transactions t
JOIN entries e ON e.entryable_id = t.id AND e.entryable_type = 'Transaction'
JOIN accounts a ON a.id = e.account_id
LEFT JOIN categories c ON c.id = t.category_id
WHERE a.family_id = @family_id
  AND NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = e.id)
  AND e.account_id = ANY(@accessible_account_ids::uuid[])
  AND a.status IN ('draft', 'active')
  AND (
    NOT @filter_categories::boolean
    OR c.id = ANY(@category_ids::uuid[])
    OR c.parent_id = ANY(@category_ids::uuid[])
    OR (@include_uncategorized::boolean AND c.id IS NULL AND t.kind NOT IN ('funds_movement', 'cc_payment'))
  )
  AND (
    NOT @filter_types::boolean
    OR (@want_transfer::boolean AND t.kind IN ('funds_movement', 'cc_payment', 'loan_payment'))
    OR (@want_expense::boolean AND e.amount >= 0 AND t.kind NOT IN ('funds_movement', 'cc_payment', 'loan_payment'))
    OR (@want_income::boolean AND e.amount < 0 AND t.kind NOT IN ('funds_movement', 'cc_payment', 'loan_payment'))
  )
  AND (
    @status::text = ''
    OR (@status::text = 'pending') = (COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))
  )
  AND (@search_pattern::text = '' OR e.name ILIKE @search_pattern::text OR e.notes ILIKE @search_pattern::text)
  AND (@start_date::date IS NULL OR e.date >= @start_date::date)
  AND (@end_date::date IS NULL OR e.date <= @end_date::date)
  AND (cardinality(@account_ids::uuid[]) = 0 OR a.id = ANY(@account_ids::uuid[]));

-- name: SearchTransactionsPage :many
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
WHERE a.family_id = @family_id
  AND NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = e.id)
  AND e.account_id = ANY(@accessible_account_ids::uuid[])
  AND a.status IN ('draft', 'active')
  AND (
    NOT @filter_categories::boolean
    OR c.id = ANY(@category_ids::uuid[])
    OR c.parent_id = ANY(@category_ids::uuid[])
    OR (@include_uncategorized::boolean AND c.id IS NULL AND t.kind NOT IN ('funds_movement', 'cc_payment'))
  )
  AND (
    NOT @filter_types::boolean
    OR (@want_transfer::boolean AND t.kind IN ('funds_movement', 'cc_payment', 'loan_payment'))
    OR (@want_expense::boolean AND e.amount >= 0 AND t.kind NOT IN ('funds_movement', 'cc_payment', 'loan_payment'))
    OR (@want_income::boolean AND e.amount < 0 AND t.kind NOT IN ('funds_movement', 'cc_payment', 'loan_payment'))
  )
  AND (
    @status::text = ''
    OR (@status::text = 'pending') = (COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))
  )
  AND (@search_pattern::text = '' OR e.name ILIKE @search_pattern::text OR e.notes ILIKE @search_pattern::text)
  AND (@start_date::date IS NULL OR e.date >= @start_date::date)
  AND (@end_date::date IS NULL OR e.date <= @end_date::date)
  AND (cardinality(@account_ids::uuid[]) = 0 OR a.id = ANY(@account_ids::uuid[]))
ORDER BY e.date DESC, e.created_at DESC, e.id DESC
LIMIT @page_limit OFFSET @page_offset;

-- name: CategoryIDsInFamily :many
SELECT id FROM categories WHERE family_id = @family_id AND id = ANY(@ids::uuid[]);

-- name: TransactionDateRange :one
SELECT min(e.date)::date AS first, max(e.date)::date AS last
FROM entries e
WHERE e.entryable_type = 'Transaction' AND e.entryable_id = ANY(@transaction_ids::uuid[]);

-- name: TransferLegs :many
SELECT t.id, t.category_id, e.account_id
FROM transactions t
JOIN entries e ON e.entryable_type = 'Transaction' AND e.entryable_id = t.id
WHERE t.id = ANY(@ids::uuid[]);

-- name: WritableAccountIDs :many
SELECT a.id
FROM accounts a
WHERE a.family_id = @family_id
  AND (
    a.owner_id = @user_id
    OR EXISTS (
      SELECT 1 FROM account_shares sh
      WHERE sh.account_id = a.id AND sh.user_id = @user_id AND sh.permission = 'full_control'
    )
  );

-- name: GetSetting :one
SELECT value FROM settings WHERE var = $1;
