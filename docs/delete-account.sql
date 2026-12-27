-- Deletes one account with its transactions and balances. Make a backup first:
-- there is no undo. The id is the last part of the account page's address.
--
--   docker compose run --rm backup create
--   docker compose exec -T db sh -c 'psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" -v ON_ERROR_STOP=1 -v account=<id>' < docs/delete-account.sql
--
-- A connected account's bank connection stays, and offers the account again
-- under Settings > Banks. The household's other people are removed in the app.

BEGIN;

CREATE TEMP TABLE gone_account ON COMMIT DROP AS
  SELECT id, accountable_type, accountable_id FROM accounts WHERE id = :'account';

-- An unknown id stops here.
SELECT 1 / count(*) AS accounts_found FROM gone_account;

CREATE TEMP TABLE gone_entries ON COMMIT DROP AS
  SELECT id, entryable_type, entryable_id FROM entries WHERE account_id IN (SELECT id FROM gone_account);

CREATE TEMP TABLE gone_transfers ON COMMIT DROP AS
  SELECT id, inflow_transaction_id, outflow_transaction_id FROM transfers
  WHERE inflow_transaction_id IN (SELECT entryable_id FROM gone_entries WHERE entryable_type = 'Transaction')
     OR outflow_transaction_id IN (SELECT entryable_id FROM gone_entries WHERE entryable_type = 'Transaction');

-- The other side of a transfer becomes an ordinary transaction again.
UPDATE transactions SET transfer_id = NULL WHERE transfer_id IN (SELECT id FROM gone_transfers);
UPDATE transactions SET kind = 'standard', updated_at = now()
  WHERE kind IN ('funds_movement', 'cc_payment', 'loan_payment')
    AND id IN (SELECT inflow_transaction_id FROM gone_transfers UNION SELECT outflow_transaction_id FROM gone_transfers);
DELETE FROM transfers WHERE id IN (SELECT id FROM gone_transfers);

DELETE FROM taggings WHERE taggable_type = 'Transaction' AND taggable_id IN (SELECT entryable_id FROM gone_entries);
DELETE FROM data_enrichments
  WHERE enrichable_id IN (SELECT id FROM gone_entries UNION SELECT entryable_id FROM gone_entries UNION SELECT id FROM gone_account);

DELETE FROM account_shares WHERE account_id IN (SELECT id FROM gone_account);
DELETE FROM goal_pledges WHERE account_id IN (SELECT id FROM gone_account);
DELETE FROM goal_accounts WHERE account_id IN (SELECT id FROM gone_account);
UPDATE syncs SET parent_id = NULL
  WHERE parent_id IN (SELECT id FROM syncs WHERE syncable_type = 'Account' AND syncable_id IN (SELECT id FROM gone_account));
DELETE FROM syncs WHERE syncable_type = 'Account' AND syncable_id IN (SELECT id FROM gone_account);
DELETE FROM sync_schedules WHERE syncable_type = 'Account' AND syncable_id IN (SELECT id FROM gone_account);

-- Takes its entries, balances and link to the bank account along.
DELETE FROM accounts WHERE id IN (SELECT id FROM gone_account);

DELETE FROM transactions WHERE id IN (SELECT entryable_id FROM gone_entries WHERE entryable_type = 'Transaction');
DELETE FROM valuations WHERE id IN (SELECT entryable_id FROM gone_entries WHERE entryable_type = 'Valuation');
DELETE FROM depositories WHERE id IN (SELECT accountable_id FROM gone_account WHERE accountable_type = 'Depository');
DELETE FROM credit_cards WHERE id IN (SELECT accountable_id FROM gone_account WHERE accountable_type = 'CreditCard');
DELETE FROM loans WHERE id IN (SELECT accountable_id FROM gone_account WHERE accountable_type = 'Loan');

COMMIT;
