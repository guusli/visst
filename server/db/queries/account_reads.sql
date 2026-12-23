-- One account the user may see, with what Api::V1::AccountsController#show
-- adds to the list fields. Rails reads the provider through
-- account_providers.first, which orders by id.
-- name: GetAccessibleAccount :one
SELECT
  a.id, a.name, a.accountable_type,
  COALESCE(d.subtype, cc.subtype, l.subtype) AS subtype,
  a.classification,
  a.balance::text AS balance, a.currency,
  COALESCE(NULLIF(btrim(a.institution_name), ''), bank.institution_name) AS institution_name,
  a.status,
  (bank.account_provider_id IS NOT NULL)::boolean AS linked,
  a.institution_domain,
  bank.institution_domain AS provider_institution_domain,
  a.notes,
  a.exclude_from_reports,
  a.owner_id,
  cc.available_credit,
  sh.permission AS share_permission,
  sh.include_in_finances AS share_include_in_finances,
  bank.enable_banking_item_id
FROM accounts a
LEFT JOIN depositories d ON a.accountable_type = 'Depository' AND d.id = a.accountable_id
LEFT JOIN credit_cards cc ON a.accountable_type = 'CreditCard' AND cc.id = a.accountable_id
LEFT JOIN loans l ON a.accountable_type = 'Loan' AND l.id = a.accountable_id
LEFT JOIN account_shares sh ON sh.account_id = a.id AND sh.user_id = @user_id
LEFT JOIN LATERAL (
  SELECT
    ap.id AS account_provider_id,
    CASE WHEN jsonb_typeof(eba.institution_metadata) = 'object' AND eba.institution_metadata <> '{}'::jsonb
      THEN COALESCE(eba.institution_metadata ->> 'name', eba.institution_metadata ->> 'aspsp_name', ebi.aspsp_name) END AS institution_name,
    CASE WHEN jsonb_typeof(eba.institution_metadata) = 'object' AND eba.institution_metadata <> '{}'::jsonb
      THEN eba.institution_metadata -> 'domain' END AS institution_domain,
    ebi.id AS enable_banking_item_id
  FROM account_providers ap
  LEFT JOIN enable_banking_accounts eba ON ap.provider_type = 'EnableBankingAccount' AND eba.id = ap.provider_id
  LEFT JOIN enable_banking_items ebi ON ebi.id = eba.enable_banking_item_id
  WHERE ap.account_id = a.id
  ORDER BY ap.id
  LIMIT 1
) bank ON true
WHERE a.id = @account_id
  AND a.family_id = @family_id
  AND (a.owner_id = @user_id OR sh.id IS NOT NULL)
  AND (NOT @exclude_pending_deletion::boolean OR a.status <> 'pending_deletion');

-- Syncable#syncing? without preloaded syncs: the Sync.visible scope.
-- name: IsSyncing :one
SELECT EXISTS (
  SELECT 1 FROM syncs
  WHERE syncable_type = @syncable_type AND syncable_id = @syncable_id
    AND status IN ('pending', 'syncing')
    AND created_at > @visible_after::timestamp
    AND cancel_requested_at IS NULL
) AS syncing;

-- What the account details show about the bank connection an account is
-- linked through.
-- name: GetBankConnectionState :one
SELECT
  ebi.session_id, ebi.session_expires_at, ebi.status,
  (SELECT s.completed_at FROM syncs s
    WHERE s.syncable_type = 'EnableBankingItem' AND s.syncable_id = ebi.id AND s.status = 'completed'
    ORDER BY s.created_at DESC, s.id DESC LIMIT 1) AS last_synced_at
FROM enable_banking_items ebi
WHERE ebi.id = @id;

-- Valuations set by hand and the opening balance, not the current anchor.
-- name: CountBalanceUpdates :one
SELECT count(*)
FROM entries e
JOIN valuations v ON e.entryable_type = 'Valuation' AND v.id = e.entryable_id
WHERE e.account_id = @account_id AND v.kind <> 'current_anchor';

-- Entry.reverse_chronological; every row is a valuation, so its type
-- ordering adds nothing.
-- name: ListBalanceUpdates :many
SELECT e.id, e.date, e.amount::text AS amount, e.currency, e.notes, v.kind
FROM entries e
JOIN valuations v ON e.entryable_type = 'Valuation' AND v.id = e.entryable_id
WHERE e.account_id = @account_id AND v.kind <> 'current_anchor'
ORDER BY e.date DESC, e.created_at DESC, e.id DESC
LIMIT @page_limit OFFSET @page_offset;

-- The account an id names among those the user may see, deleted or not.
-- name: GetAccessibleAccountOwner :one
SELECT a.id, a.owner_id
FROM accounts a
WHERE a.id = @account_id
  AND a.family_id = @family_id
  AND (
    a.owner_id = @user_id
    OR EXISTS (SELECT 1 FROM account_shares sh WHERE sh.account_id = a.id AND sh.user_id = @user_id)
  );

-- The family's active members other than the account's owner, with the
-- permission each has on the account.
-- name: ListSharingMembers :many
SELECT u.id, u.first_name, u.last_name, u.email, sh.permission
FROM users u
LEFT JOIN account_shares sh ON sh.account_id = @account_id AND sh.user_id = u.id
WHERE u.family_id = @family_id
  AND u.active = true
  AND (sqlc.narg(owner_id)::uuid IS NULL OR u.id <> sqlc.narg(owner_id)::uuid)
ORDER BY u.created_at, u.id;

-- Balance::ChartSeriesBuilder#query for one account in its own currency.
-- name: AccountBalanceSeries :many
WITH dates AS (
  SELECT generate_series(@start_date::date, @end_date::date, sqlc.arg(step)::interval)::date AS date
  UNION DISTINCT
  SELECT @end_date::date
)
SELECT
  d.date::date AS date,
  COALESCE(SUM(last_bal.end_balance * last_bal.flows_factor
    * (CASE WHEN accounts.currency = @target_currency::text THEN 1 WHEN er.rate > 0 THEN er.rate END)
    * @sign_multiplier::integer), 0)::text AS end_balance
FROM dates d
LEFT JOIN accounts ON accounts.id = @account_id::uuid
LEFT JOIN LATERAL (
  SELECT b.date, b.end_balance, b.flows_factor
  FROM balances b
  WHERE b.account_id = accounts.id
    AND b.currency = accounts.currency
    AND b.date <= d.date
  ORDER BY b.date DESC
  LIMIT 1
) last_bal ON TRUE
LEFT JOIN LATERAL (
  SELECT COALESCE(
    (SELECT er.rate FROM exchange_rates er
     WHERE er.from_currency = accounts.currency AND er.to_currency = @target_currency::text
       AND er.date <= d.date AND er.rate > 0
     ORDER BY er.date DESC LIMIT 1),
    (SELECT er.rate FROM exchange_rates er
     WHERE er.from_currency = accounts.currency AND er.to_currency = @target_currency::text
       AND er.date > d.date AND er.rate > 0
     ORDER BY er.date ASC LIMIT 1)
  ) AS rate
) er ON TRUE
GROUP BY d.date
ORDER BY d.date;

-- Family#enable_banking_items.active.ordered, with what connection_json
-- needs from each item's syncs and schedule.
-- name: ListBankConnections :many
SELECT
  ebi.id, ebi.aspsp_name, ebi.country_code, ebi.session_id, ebi.session_expires_at,
  ebi.status, ebi.sync_start_date,
  sch.interval_minutes AS sync_interval_minutes,
  EXISTS (
    SELECT 1 FROM syncs s
    WHERE s.syncable_type = 'EnableBankingItem' AND s.syncable_id = ebi.id
      AND s.status IN ('pending', 'syncing')
      AND s.created_at > @visible_after::timestamp
      AND s.cancel_requested_at IS NULL
  ) AS syncing,
  (SELECT s.completed_at FROM syncs s
    WHERE s.syncable_type = 'EnableBankingItem' AND s.syncable_id = ebi.id AND s.status = 'completed'
    ORDER BY s.created_at DESC, s.id DESC LIMIT 1) AS last_synced_at,
  latest.error AS latest_sync_error,
  latest.sync_stats AS latest_sync_stats,
  (SELECT c.error FROM syncs c WHERE c.parent_id = latest.id AND c.error IS NOT NULL LIMIT 1) AS child_sync_error
FROM enable_banking_items ebi
LEFT JOIN sync_schedules sch ON sch.syncable_type = 'EnableBankingItem' AND sch.syncable_id = ebi.id
LEFT JOIN LATERAL (
  SELECT s.id, s.error, s.sync_stats FROM syncs s
  WHERE s.syncable_type = 'EnableBankingItem' AND s.syncable_id = ebi.id
  ORDER BY s.created_at DESC, s.id DESC LIMIT 1
) latest ON true
WHERE ebi.family_id = @family_id AND ebi.scheduled_for_deletion = false
ORDER BY ebi.created_at DESC;

-- The bank accounts of the family's connections, with the account each is
-- linked to.
-- name: ListBankConnectionAccounts :many
SELECT
  eba.id, eba.enable_banking_item_id, eba.name, eba.iban,
  eba.current_balance, eba.currency, eba.ignored, eba.account_type,
  linked.id AS linked_account_id, linked.name AS linked_account_name
FROM enable_banking_accounts eba
JOIN enable_banking_items ebi ON ebi.id = eba.enable_banking_item_id
LEFT JOIN account_providers ap ON ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
LEFT JOIN accounts linked ON linked.id = ap.account_id
WHERE ebi.family_id = @family_id AND ebi.scheduled_for_deletion = false;
