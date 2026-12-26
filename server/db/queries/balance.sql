-- Balance::Materializer and what it reads (Account::Syncer's balance step).
-- "excluding pending" is Entry.excluding_pending with
-- Transaction::PENDING_CHECK_SQL as Rails renders it.

-- account.lock! (a reload FOR UPDATE).
-- name: LockAccountForBalances :one
SELECT a.id, a.family_id, a.currency, a.accountable_type, a.classification, a.balance, a.cash_balance,
       a.owner_id, a.name, a.exclude_from_reports, f.currency AS family_currency
FROM accounts a
LEFT JOIN families f ON f.id = a.family_id
WHERE a.id = @id
LIMIT 1
FOR UPDATE OF a;

-- Account#linked?
-- name: AccountIsLinked :one
SELECT EXISTS (SELECT 1 FROM account_providers WHERE account_id = @account_id)::boolean;

-- Account::OpeningBalanceManager#opening_anchor_valuation:
-- account.valuations.opening_anchor.first (by valuations.id), with its entry.
-- name: OpeningAnchorEntry :one
SELECT e.date, e.amount
FROM entries e
WHERE e.entryable_type = 'Valuation'
  AND e.entryable_id = (
    SELECT v.id FROM valuations v
    INNER JOIN entries ae ON v.id = ae.entryable_id
    WHERE ae.account_id = @account_id AND ae.entryable_type = 'Valuation' AND v.kind = 'opening_anchor'
    ORDER BY v.id ASC
    LIMIT 1
  )
LIMIT 1;

-- Account::OpeningBalanceManager#opening_date without an anchor: the oldest
-- valuation, and the oldest other entry (pending and future ones included).
-- name: OldestEntryDates :one
SELECT
  (SELECT min(e.date) FROM entries e WHERE e.account_id = @account_id::uuid AND e.entryable_type = 'Valuation')::date AS oldest_valuation_date,
  (SELECT min(o.date) FROM entries o WHERE o.account_id = @account_id::uuid AND o.entryable_type != 'Valuation')::date AS oldest_other_date;

-- Account::CurrentBalanceManager#current_anchor_valuation: the newest by
-- [entry date, entry created_at, entry id].
-- name: CurrentAnchorEntry :one
SELECT e.date, e.amount
FROM valuations v
INNER JOIN entries ae ON v.id = ae.entryable_id
INNER JOIN LATERAL (
  SELECT x.date, x.amount, x.created_at, x.id FROM entries x
  WHERE x.entryable_type = 'Valuation' AND x.entryable_id = v.id
  LIMIT 1
) e ON true
WHERE ae.account_id = @account_id AND ae.entryable_type = 'Valuation' AND v.kind = 'current_anchor'
ORDER BY e.date DESC, e.created_at DESC, e.id DESC
LIMIT 1;

-- account.entries.excluding_pending.minimum(:date)
-- name: OldestNonPendingEntryDate :one
SELECT MIN("entries"."date")::date FROM "entries" WHERE "entries"."account_id" = @account_id AND (entries.entryable_type != 'Transaction' OR NOT EXISTS ( SELECT 1 FROM transactions t WHERE t.id = entries.entryable_id AND ((COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))) ));

-- account.entries.excluding_pending.where(date: ..today).maximum(:date)
-- name: NewestNonPendingEntryDateThrough :one
SELECT MAX("entries"."date")::date FROM "entries" WHERE "entries"."account_id" = @account_id AND (entries.entryable_type != 'Transaction' OR NOT EXISTS ( SELECT 1 FROM transactions t WHERE t.id = entries.entryable_id AND ((COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))) )) AND "entries"."date" <= @through::date;

-- account.entries.excluding_pending.where.not(currency: account.currency).exists?
-- name: HasNonPendingEntryInOtherCurrency :one
SELECT EXISTS (SELECT 1 AS one FROM "entries" WHERE "entries"."account_id" = @account_id AND (entries.entryable_type != 'Transaction' OR NOT EXISTS ( SELECT 1 FROM transactions t WHERE t.id = entries.entryable_id AND ((COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))) )) AND "entries"."currency" != @currency::text)::boolean;

-- Balance::ForwardCalculator#prior_balance
-- name: BalanceOnDate :one
SELECT end_cash_balance, end_non_cash_balance FROM balances
WHERE account_id = @account_id AND currency = @currency AND date = @date
LIMIT 1;

-- Balance::SyncCache#entries_scope, in Rails' order (by date only).
-- name: SyncCacheEntries :many
SELECT "entries"."id", "entries"."date", "entries"."amount", "entries"."currency", "entries"."entryable_type", "entries"."entryable_id"
FROM "entries" WHERE "entries"."account_id" = @account_id AND (entries.entryable_type != 'Transaction' OR NOT EXISTS ( SELECT 1 FROM transactions t WHERE t.id = entries.entryable_id AND ((COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))) )) AND (NOT EXISTS (SELECT 1 FROM entries ce WHERE ce.parent_entry_id = entries.id)) AND "entries"."date" <= @through::date
  AND (sqlc.narg('from_date')::date IS NULL OR "entries"."date" >= sqlc.narg('from_date')::date)
ORDER BY "entries"."date" ASC;

-- name: ValuationKinds :many
SELECT id, kind FROM valuations WHERE id = ANY(@ids::uuid[]);

-- Transaction#exchange_rate (extra.dig("exchange_rate")), as raw JSON.
-- name: TransactionExchangeRates :many
SELECT id, COALESCE(jsonb_typeof(extra), '')::text AS extra_type, COALESCE((extra -> 'exchange_rate')::text, '')::text AS exchange_rate
FROM transactions WHERE id = ANY(@ids::uuid[]);

-- ExchangeRate.find_or_fetch_rate without the provider: the day's usable
-- rate, else the newest usable one in the five days before.
-- name: StoredExchangeRateOn :one
SELECT rate FROM exchange_rates
WHERE exchange_rates.rate > 0 AND from_currency = @from_currency AND to_currency = @to_currency AND date = @date
LIMIT 1;

-- name: NearestStoredExchangeRate :one
SELECT rate FROM exchange_rates
WHERE exchange_rates.rate > 0 AND from_currency = @from_currency AND to_currency = @to_currency
  AND date BETWEEN @from_date::date AND @to_date::date
ORDER BY date DESC
LIMIT 1;

-- account.balances.upsert_all(..., unique_by: [account_id, date, currency]),
-- one batch; created_at is CURRENT_TIMESTAMP in the session's UTC, as Rails
-- writes it.
-- name: UpsertBalances :exec
INSERT INTO balances (date, currency, balance, cash_balance, start_cash_balance, start_non_cash_balance,
  cash_inflows, cash_outflows, non_cash_inflows, non_cash_outflows, cash_adjustments, non_cash_adjustments,
  flows_factor, updated_at, account_id, created_at)
SELECT u.date, @currency::text, u.balance, u.cash_balance, u.start_cash_balance, u.start_non_cash_balance,
  u.cash_inflows, u.cash_outflows, u.non_cash_inflows, u.non_cash_outflows, u.cash_adjustments, u.non_cash_adjustments,
  @flows_factor::integer, @updated_at::timestamp, @account_id::uuid, (CURRENT_TIMESTAMP AT TIME ZONE 'UTC')
FROM (
  SELECT unnest(@dates::date[]) AS date, unnest(@balances::numeric[]) AS balance,
    unnest(@cash_balances::numeric[]) AS cash_balance, unnest(@start_cash_balances::numeric[]) AS start_cash_balance,
    unnest(@start_non_cash_balances::numeric[]) AS start_non_cash_balance, unnest(@cash_inflows::numeric[]) AS cash_inflows,
    unnest(@cash_outflows::numeric[]) AS cash_outflows, unnest(@non_cash_inflows::numeric[]) AS non_cash_inflows,
    unnest(@non_cash_outflows::numeric[]) AS non_cash_outflows, unnest(@cash_adjustments::numeric[]) AS cash_adjustments,
    unnest(@non_cash_adjustments::numeric[]) AS non_cash_adjustments
) u
ON CONFLICT (account_id, date, currency) DO UPDATE SET balance = excluded.balance, cash_balance = excluded.cash_balance,
  start_cash_balance = excluded.start_cash_balance, start_non_cash_balance = excluded.start_non_cash_balance,
  cash_inflows = excluded.cash_inflows, cash_outflows = excluded.cash_outflows, non_cash_inflows = excluded.non_cash_inflows,
  non_cash_outflows = excluded.non_cash_outflows, cash_adjustments = excluded.cash_adjustments,
  non_cash_adjustments = excluded.non_cash_adjustments, flows_factor = excluded.flows_factor, updated_at = excluded.updated_at;

-- account.balances.delete_by("date < ? OR date > ?", ...), every currency.
-- name: DeleteBalancesOutside :execrows
DELETE FROM balances WHERE account_id = @account_id AND (date < @oldest::date OR date > @newest::date);

-- Balance::Materializer#update_account_info
-- name: LatestBalanceThrough :one
SELECT end_balance, end_cash_balance FROM balances
WHERE account_id = @account_id AND currency = @currency AND date <= @through::date
ORDER BY date DESC
LIMIT 1;

-- Account#assign_default_owner without Current.user: the oldest admin, else
-- super admin, else any user of the family.
-- name: DefaultAccountOwner :one
SELECT id FROM users
WHERE family_id = @family_id
ORDER BY CASE role WHEN 'admin' THEN 0 WHEN 'super_admin' THEN 1 ELSE 2 END, created_at, id
LIMIT 1;

-- Account#owner_belongs_to_family: User.lock.find_by(id: owner_id)
-- name: LockAccountOwner :one
SELECT family_id FROM users WHERE id = @id LIMIT 1 FOR UPDATE;

-- account.update!(balance:, cash_balance:): only the attributes that changed.
-- name: UpdateAccountCachedBalances :exec
UPDATE accounts SET
  balance = CASE WHEN @set_balance::boolean THEN @balance::numeric ELSE balance END,
  cash_balance = CASE WHEN @set_cash_balance::boolean THEN @cash_balance::numeric ELSE cash_balance END,
  owner_id = CASE WHEN @set_owner::boolean THEN sqlc.narg('owner_id')::uuid ELSE owner_id END,
  updated_at = @updated_at::timestamp
WHERE id = @id;

-- DebugLogEntry.capture from Balance::SyncCache#report_missing_rates.
-- name: InsertBalanceDebugLogEntry :exec
INSERT INTO debug_log_entries (category, level, message, source, metadata, family_id, account_id, provider_key, created_at, updated_at)
VALUES ('sync', 'warn', @message, 'Balance::SyncCache', @metadata::jsonb, sqlc.narg('family_id')::uuid, @account_id::uuid, 'frankfurter', @now::timestamp, @now::timestamp);
