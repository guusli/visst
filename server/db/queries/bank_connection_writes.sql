-- Writes of BankConnectionsController and of SyncsController for bank
-- connections.

-- Family#enable_banking_items.active.find, with what the writes read.
-- name: GetBankConnection :one
SELECT id, family_id, name, country_code, application_id, client_certificate, session_id,
  session_expires_at, aspsp_name, psu_type, aspsp_psu_types, aspsp_maximum_consent_validity,
  aspsp_required_psu_headers, aspsp_auth_approach, authorization_id, requested_consent_valid_until,
  status, sync_start_date, pending_account_setup, last_psu_ip
FROM enable_banking_items
WHERE id = @id AND family_id = @family_id AND scheduled_for_deletion = false;

-- name: SaveBankConnection :exec
UPDATE enable_banking_items SET
  country_code = @country_code, client_certificate = @client_certificate, application_id = @application_id, session_id = @session_id,
  session_expires_at = @session_expires_at, aspsp_name = @aspsp_name, psu_type = @psu_type,
  aspsp_psu_types = @aspsp_psu_types, aspsp_maximum_consent_validity = @aspsp_maximum_consent_validity,
  aspsp_required_psu_headers = @aspsp_required_psu_headers, aspsp_auth_approach = @aspsp_auth_approach,
  authorization_id = @authorization_id, requested_consent_valid_until = @requested_consent_valid_until,
  sync_start_date = @sync_start_date, pending_account_setup = @pending_account_setup,
  last_psu_ip = @last_psu_ip, updated_at = @now
WHERE id = @id;

-- name: InsertBankConnection :one
INSERT INTO enable_banking_items (family_id, name, aspsp_name, country_code, application_id,
  client_certificate, created_at, updated_at)
VALUES (@family_id, 'Enable Banking Connection', @aspsp_name, @country_code, @application_id,
  @client_certificate, @now, @now)
RETURNING id;

-- BankAuthorization#pending_connection_for: an earlier attempt at the bank
-- with the same credentials that never came back. The certificate is
-- compared as stored or in plain text, as the deterministic query with
-- extend_queries does.
-- name: PendingBankConnection :one
SELECT ebi.id FROM enable_banking_items ebi
WHERE ebi.family_id = @family_id AND ebi.scheduled_for_deletion = false
  AND ebi.id = ANY(@ids::uuid[])
  AND ebi.aspsp_name = @aspsp_name AND ebi.session_id IS NULL
  AND ebi.application_id = @application_id AND ebi.country_code = @country_code
  AND ebi.client_certificate IN (@client_certificate, @plain_certificate)
  AND NOT EXISTS (SELECT 1 FROM enable_banking_accounts eba WHERE eba.enable_banking_item_id = ebi.id)
ORDER BY ebi.created_at DESC
LIMIT 1;

-- EnableBankingItem::Unlinking#unlink_all!
-- name: DeleteBankConnectionLinks :exec
DELETE FROM account_providers ap
USING enable_banking_accounts eba
WHERE ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id
  AND eba.enable_banking_item_id = @item_id;

-- The syncs it started of its accounts go with it.
-- name: DeleteBankConnectionSyncs :exec
WITH RECURSIVE own AS (
  SELECT id FROM syncs WHERE syncable_type = 'EnableBankingItem' AND syncable_id = @item_id::uuid
  UNION
  SELECT child.id FROM syncs child JOIN own ON child.parent_id = own.id
)
DELETE FROM syncs WHERE id IN (SELECT id FROM own);

-- name: DeleteBankConnectionSchedule :exec
DELETE FROM sync_schedules WHERE syncable_type = 'EnableBankingItem' AND syncable_id = @item_id::uuid;

-- name: DeleteBankConnectionAccounts :exec
DELETE FROM enable_banking_accounts WHERE enable_banking_item_id = @item_id::uuid;

-- name: DeleteBankConnection :exec
DELETE FROM enable_banking_items WHERE id = @item_id::uuid;

-- name: GetSyncSchedule :one
SELECT id, interval_minutes, next_run_at FROM sync_schedules
WHERE syncable_type = @syncable_type AND syncable_id = @syncable_id;

-- name: InsertSyncSchedule :exec
INSERT INTO sync_schedules (syncable_type, syncable_id, interval_minutes, next_run_at, created_at, updated_at)
VALUES (@syncable_type, @syncable_id, @interval_minutes, @next_run_at, @now, @now);

-- name: UpdateSyncSchedule :exec
UPDATE sync_schedules SET interval_minutes = @interval_minutes, next_run_at = @next_run_at, updated_at = @now
WHERE id = @id;

-- name: DeleteSyncSchedule :exec
DELETE FROM sync_schedules WHERE id = @id;

-- connection.enable_banking_accounts.lock.find
-- name: LockBankAccount :one
SELECT eba.id, eba.name, eba.currency, eba.uid, eba.ignored, eba.current_balance,
  (eba.raw_payload IS NOT NULL)::boolean AS has_raw_payload,
  (eba.raw_transactions_payload IS NOT NULL)::boolean AS has_raw_transactions_payload,
  EXISTS (SELECT 1 FROM account_providers ap
    WHERE ap.provider_type = 'EnableBankingAccount' AND ap.provider_id = eba.id)::boolean AS linked
FROM enable_banking_accounts eba
WHERE eba.id = @id AND eba.enable_banking_item_id = @item_id
FOR UPDATE OF eba;

-- name: BankAccountUIDTaken :one
SELECT EXISTS (
  SELECT 1 FROM enable_banking_accounts
  WHERE uid = @uid AND enable_banking_item_id = @item_id AND id <> @id
)::boolean;

-- IgnorableProviderAccount#ignore! with ignored_snapshot_reset.
-- name: IgnoreBankAccount :exec
UPDATE enable_banking_accounts SET ignored = true, current_balance = NULL,
  raw_payload = NULL, raw_transactions_payload = NULL, updated_at = @now
WHERE id = @id;

-- AccountProvider#stop_ignoring_provider_account
-- name: StopIgnoringBankAccount :exec
UPDATE enable_banking_accounts SET ignored = false, updated_at = @now WHERE id = @id;

-- name: InsertAccountProvider :exec
INSERT INTO account_providers (account_id, provider_type, provider_id, created_at, updated_at)
VALUES (@account_id, 'EnableBankingAccount', @provider_id, @now, @now);

-- AccountsController#unlink
-- name: DeleteAccountLinks :exec
DELETE FROM account_providers WHERE account_id = @account_id;

-- The account set_up_accounts may link: Current.user.accessible_accounts.find.
-- name: GetLinkableAccount :one
SELECT a.id, a.name, a.accountable_type, a.status, a.owner_id, sh.permission AS share_permission,
  EXISTS (SELECT 1 FROM account_providers ap WHERE ap.account_id = a.id)::boolean AS linked
FROM accounts a
LEFT JOIN account_shares sh ON sh.account_id = a.id AND sh.user_id = @user_id
WHERE a.id = @account_id AND a.family_id = @family_id
  AND (a.owner_id = @user_id OR sh.id IS NOT NULL);

-- Account#owner_belongs_to_family's User.lock.find_by.
-- name: LockUserFamily :one
SELECT family_id FROM users WHERE id = @id FOR UPDATE;

-- name: InsertDepositoryAccountable :one
INSERT INTO depositories (subtype, created_at, updated_at) VALUES (@subtype, @now, @now)
RETURNING id;

-- name: InsertCreditCardAccountable :one
INSERT INTO credit_cards (subtype, created_at, updated_at) VALUES (@subtype, @now, @now)
RETURNING id;

-- name: InsertBankLinkedAccount :one
INSERT INTO accounts (family_id, owner_id, name, balance, cash_balance, currency,
  accountable_type, accountable_id, created_at, updated_at)
VALUES (@family_id, @owner_id, @name, @balance, @balance, @currency,
  @accountable_type, @accountable_id, @now, @now)
RETURNING id;

-- Account#auto_share_with_family!
-- name: AutoShareAccount :exec
INSERT INTO account_shares (account_id, user_id, permission, include_in_finances, created_at, updated_at)
SELECT @account_id, u.id, CASE WHEN u.role = 'guest' THEN 'read_only' ELSE 'read_write' END, true, @now, @now
FROM users u WHERE u.family_id = @family_id AND u.id <> @owner_id
ORDER BY u.id
ON CONFLICT (account_id, user_id) DO NOTHING;

-- name: FamilySharesByDefault :one
SELECT default_account_sharing = 'shared' FROM families WHERE id = @id;

-- The visible syncs of one syncable, which SyncsController#destroy cancels.
-- name: VisibleSyncIDsOf :many
SELECT id
FROM syncs
WHERE syncable_type = @syncable_type AND syncable_id = @syncable_id
  AND status IN ('pending', 'syncing') AND created_at > @visible_after AND cancel_requested_at IS NULL;

-- name: InsertLoanAccountable :one
INSERT INTO loans (subtype, created_at, updated_at) VALUES (@subtype, @now, @now)
RETURNING id;
