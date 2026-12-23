-- Account writes: PATCH/DELETE /accounts/{id}, POST /accounts/{id}/sync,
-- PATCH /accounts/{id}/sharing and the balance update writes.

-- The account row as a write changes it, under Account#with_lock.
-- name: LockAccountForWrite :one
SELECT id, family_id, status, disabled_at, COALESCE(balance::text, '')::text AS balance, currency,
  name, institution_name, institution_domain, notes, exclude_from_reports
FROM accounts
WHERE id = @id
FOR UPDATE;

-- The editable columns of an account, written in one statement with the
-- attributes Enrichable#lock_saved_attributes! locks.
-- name: UpdateAccountForWrite :exec
UPDATE accounts SET
  name = @name,
  institution_name = @institution_name,
  institution_domain = @institution_domain,
  notes = @notes,
  exclude_from_reports = @exclude_from_reports,
  balance = sqlc.arg(balance)::text::numeric,
  status = @status,
  disabled_at = @disabled_at,
  locked_attributes = CASE WHEN @locks::jsonb = '{}'::jsonb THEN locked_attributes
    ELSE COALESCE(locked_attributes, '{}'::jsonb) || @locks::jsonb END,
  updated_at = @updated_at
WHERE id = @id;

-- Account#mark_for_deletion! and the other status events.
-- name: UpdateAccountStatus :exec
UPDATE accounts SET status = @status, disabled_at = @disabled_at, updated_at = @updated_at WHERE id = @id;

-- Account#destroy_later's enqueue failed: the account goes back to the
-- status it had, unless something else changed it since.
-- name: RestoreAccountStatus :exec
UPDATE accounts SET status = @status WHERE id = @id AND status = 'pending_deletion';

-- AccountValidations#owner_belongs_to_family reads the owner's family.
-- name: GetUserFamilyForUpdate :one
SELECT family_id FROM users WHERE id = @id FOR UPDATE;

-- name: UpdateDepositoryForWrite :exec
UPDATE depositories SET
  subtype = @subtype,
  locked_attributes = CASE WHEN @locks::jsonb = '{}'::jsonb THEN locked_attributes
    ELSE COALESCE(locked_attributes, '{}'::jsonb) || @locks::jsonb END,
  updated_at = @updated_at
WHERE id = @id;

-- name: UpdateCreditCardForWrite :exec
UPDATE credit_cards SET
  subtype = @subtype,
  available_credit = sqlc.narg(available_credit)::text::numeric,
  locked_attributes = CASE WHEN @locks::jsonb = '{}'::jsonb THEN locked_attributes
    ELSE COALESCE(locked_attributes, '{}'::jsonb) || @locks::jsonb END,
  updated_at = @updated_at
WHERE id = @id;

-- name: UpdateLoanForWrite :exec
UPDATE loans SET
  subtype = @subtype,
  locked_attributes = CASE WHEN @locks::jsonb = '{}'::jsonb THEN locked_attributes
    ELSE COALESCE(locked_attributes, '{}'::jsonb) || @locks::jsonb END,
  updated_at = @updated_at
WHERE id = @id;

-- The accountable's own columns an account update may change.
-- name: GetAccountableForWrite :one
SELECT
  COALESCE(d.subtype, cc.subtype, l.subtype) AS subtype,
  cc.available_credit,
  (d.id IS NOT NULL OR cc.id IS NOT NULL OR l.id IS NOT NULL)::boolean AS found
FROM accounts a
LEFT JOIN depositories d ON a.accountable_type = 'Depository' AND d.id = a.accountable_id
LEFT JOIN credit_cards cc ON a.accountable_type = 'CreditCard' AND cc.id = a.accountable_id
LEFT JOIN loans l ON a.accountable_type = 'Loan' AND l.id = a.accountable_id
WHERE a.id = @account_id;

-- The account's own row values Rails validates on save.
-- name: GetAccountWriteState :one
SELECT owner_id, COALESCE(balance::text, '')::text AS balance, currency, accountable_type, accountable_id, institution_domain
FROM accounts WHERE id = @id;

-- account.valuations.reconciliation.exists?
-- name: AccountHasReconciliation :one
SELECT EXISTS (
  SELECT 1 FROM entries e
  JOIN valuations v ON v.id = e.entryable_id
  WHERE e.account_id = @account_id AND e.entryable_type = 'Valuation' AND v.kind = 'reconciliation'
) AS present;

-- account.valuations.opening_anchor.includes(:entry).first
-- name: GetOpeningAnchor :one
SELECT e.id, e.amount::text AS amount, e.date, e.currency, e.name
FROM valuations v
JOIN entries e ON e.entryable_type = 'Valuation' AND e.entryable_id = v.id
WHERE e.account_id = @account_id AND v.kind = 'opening_anchor'
ORDER BY v.id
LIMIT 1;

-- The oldest entry's date, without the entry an id names (the anchor).
-- name: AccountOldestEntryDate :one
SELECT min(date)::date AS date FROM entries
WHERE account_id = @account_id AND (sqlc.narg(except_id)::uuid IS NULL OR id <> sqlc.narg(except_id)::uuid);

-- account.entries.valuations.find_by(date:)
-- name: FindValuationEntryOnDate :one
SELECT e.id, e.date, e.amount::text AS amount, e.currency, e.name, e.notes, COALESCE(v.kind, '') AS kind
FROM entries e
LEFT JOIN valuations v ON v.id = e.entryable_id
WHERE e.account_id = @account_id AND e.entryable_type = 'Valuation' AND e.date = @date
LIMIT 1;

-- Entry's uniqueness validation of a valuation's date.
-- name: ValuationDateTaken :one
SELECT EXISTS (
  SELECT 1 FROM entries
  WHERE account_id = @account_id AND entryable_type = 'Valuation' AND date = @date
    AND (sqlc.narg(except_id)::uuid IS NULL OR id <> sqlc.narg(except_id)::uuid)
) AS taken;

-- name: InsertValuation :one
INSERT INTO valuations (kind, created_at, updated_at)
VALUES (@kind, @now, @now)
RETURNING id;

-- name: InsertValuationEntry :one
INSERT INTO entries (account_id, date, name, amount, currency, entryable_type, entryable_id, created_at, updated_at)
VALUES (@account_id, @date, @name, sqlc.arg(amount)::text::numeric, @currency, 'Valuation', @valuation_id, @now, @now)
RETURNING id;

-- name: UpdateValuationEntry :exec
UPDATE entries SET date = @date, amount = sqlc.arg(amount)::text::numeric, currency = @currency, name = @name, updated_at = @now
WHERE id = @id;

-- name: UpdateEntryNotes :exec
UPDATE entries SET notes = @notes, updated_at = @now WHERE id = @id;

-- A balance update the user may see: a valuation that is not the current
-- anchor, on an account of the family they own or were shared.
-- name: GetAccessibleBalanceUpdate :one
SELECT e.id, e.account_id, e.date, e.amount::text AS amount, e.currency, e.notes, e.name, v.id AS valuation_id, v.kind,
  a.owner_id, a.family_id, a.currency AS account_currency, a.accountable_type, sh.permission AS share_permission,
  EXISTS (SELECT 1 FROM entries c WHERE c.parent_entry_id = e.id)::boolean AS has_children
FROM entries e
JOIN valuations v ON v.id = e.entryable_id
JOIN accounts a ON a.id = e.account_id
LEFT JOIN account_shares sh ON sh.account_id = a.id AND sh.user_id = @user_id
WHERE e.id = @entry_id
  AND e.entryable_type = 'Valuation'
  AND v.kind <> 'current_anchor'
  AND a.family_id = @family_id
  AND (a.owner_id = @user_id OR sh.id IS NOT NULL);

-- name: DeleteDataEnrichments :exec
DELETE FROM data_enrichments WHERE enrichable_type = @enrichable_type AND enrichable_id = @enrichable_id;

-- name: DeleteEntry :exec
DELETE FROM entries WHERE id = @id;

-- name: DeleteValuation :exec
DELETE FROM valuations WHERE id = @id;

-- What a write needs of an account the user may see, deleted or not:
-- AccountPolicy's permission and whether it is linked to a bank.
-- name: GetAccessibleAccountForWrite :one
SELECT a.id, a.owner_id, a.status, a.family_id, a.currency, a.accountable_type,
  sh.permission AS share_permission,
  EXISTS (SELECT 1 FROM account_providers ap WHERE ap.account_id = a.id)::boolean AS linked
FROM accounts a
LEFT JOIN account_shares sh ON sh.account_id = a.id AND sh.user_id = @user_id
WHERE a.id = @account_id
  AND a.family_id = @family_id
  AND (a.owner_id = @user_id OR sh.id IS NOT NULL);

-- The bank connection behind each of the account's links, as
-- account.account_providers.map { |link| link.provider.enable_banking_item }.
-- name: ListAccountBankConnections :many
SELECT ap.provider_type, eba.enable_banking_item_id, ebi.family_id
FROM account_providers ap
LEFT JOIN enable_banking_accounts eba ON ap.provider_type = 'EnableBankingAccount' AND eba.id = ap.provider_id
LEFT JOIN enable_banking_items ebi ON ebi.id = eba.enable_banking_item_id
WHERE ap.account_id = @account_id
ORDER BY ap.id;

-- Syncable#latest_completed_sync_record's completed_at.
-- name: LatestCompletedSyncAt :one
SELECT completed_at FROM syncs
WHERE syncable_type = @syncable_type AND syncable_id = @syncable_id AND status = 'completed'
ORDER BY created_at DESC, id DESC
LIMIT 1;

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

-- Sync#take_request's claim.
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

-- name: RequestFullResync :exec
UPDATE syncs SET full_resync_requested = true, updated_at = @now WHERE id = @id;

-- A member an account can be shared with: active, in the family, not the owner.
-- name: GetShareableMember :one
SELECT id FROM users
WHERE id = @user_id AND family_id = @family_id AND active = true
  AND (sqlc.narg(owner_id)::uuid IS NULL OR id <> sqlc.narg(owner_id)::uuid);

-- name: GetAccountShare :one
SELECT id, permission, include_in_finances FROM account_shares
WHERE account_id = @account_id AND user_id = @user_id;

-- name: InsertAccountShare :exec
INSERT INTO account_shares (account_id, user_id, permission, created_at, updated_at)
VALUES (@account_id, @user_id, @permission, @now, @now);

-- name: UpdateAccountSharePermission :exec
UPDATE account_shares SET permission = @permission, updated_at = @now WHERE id = @id;

-- name: UpdateAccountShareFinances :exec
UPDATE account_shares SET include_in_finances = @include_in_finances, updated_at = @now WHERE id = @id;

-- name: DeleteAccountShare :exec
DELETE FROM account_shares WHERE id = @id;

-- BalanceUpdatesController#balance_update_json of an entry.
-- name: GetBalanceUpdateForJSON :one
SELECT e.id, e.date, e.amount::text AS amount, e.currency, e.notes, COALESCE(v.kind, '') AS kind
FROM entries e
LEFT JOIN valuations v ON e.entryable_type = 'Valuation' AND v.id = e.entryable_id
WHERE e.id = @id;
