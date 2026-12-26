-- Helpers for scenario setup SQL, created in the session that runs it.
-- Ids are given by the scenario, so both copies get the same rows.

-- An account of the first fixture family (owner: its admin), with its
-- accountable; linked adds an Enable Banking account provider.
CREATE OR REPLACE FUNCTION pg_temp.bc_account(id uuid, name text, type text, currency text, balance numeric,
  linked boolean DEFAULT false, family uuid DEFAULT '0b631e3a-088a-52b3-a227-d61eba1c12fd',
  owner uuid DEFAULT 'e9de5199-45cd-5b37-9e49-6ee5cd75a55b') RETURNS uuid
LANGUAGE plpgsql AS $$
BEGIN
  EXECUTE format('INSERT INTO %I (id, created_at, updated_at) VALUES ($1, $2, $2)',
    CASE type WHEN 'Depository' THEN 'depositories' WHEN 'CreditCard' THEN 'credit_cards' WHEN 'Loan' THEN 'loans' END)
    USING id, timestamp '2026-01-01 10:00:00';
  INSERT INTO accounts (id, name, accountable_type, accountable_id, currency, balance, cash_balance, family_id, owner_id,
    status, created_at, updated_at)
  VALUES (id, name, type, id, currency, balance, 0, family, owner, 'active', timestamp '2026-01-01 10:00:00',
    timestamp '2026-01-01 10:00:00');
  IF linked THEN
    INSERT INTO account_providers (id, account_id, provider_id, provider_type, created_at, updated_at)
    VALUES (md5(id::text || 'provider')::uuid, id, md5(id::text || 'eb')::uuid, 'EnableBankingAccount',
      timestamp '2026-01-01 10:00:00', timestamp '2026-01-01 10:00:00');
  END IF;
  RETURN id;
END $$;

-- A transaction entry. currency defaults to the account's.
CREATE OR REPLACE FUNCTION pg_temp.bc_txn(id uuid, account uuid, date date, amount numeric, currency text DEFAULT NULL,
  extra jsonb DEFAULT '{}', parent uuid DEFAULT NULL, created timestamp DEFAULT '2026-01-02 10:00:00') RETURNS uuid
LANGUAGE sql AS $$
  INSERT INTO transactions (id, extra, created_at, updated_at) VALUES (id, extra, created, created);
  INSERT INTO entries (id, account_id, entryable_type, entryable_id, date, amount, currency, name, parent_entry_id,
    created_at, updated_at)
  VALUES (id, account, 'Transaction', id, date, amount,
    COALESCE(currency, (SELECT a.currency FROM accounts a WHERE a.id = account)), 'Txn ' || amount, parent, created, created);
  SELECT id;
$$;

-- A valuation entry: kind reconciliation, opening_anchor or current_anchor.
CREATE OR REPLACE FUNCTION pg_temp.bc_val(id uuid, account uuid, date date, amount numeric, kind text,
  currency text DEFAULT NULL, created timestamp DEFAULT '2026-01-02 10:00:00') RETURNS uuid
LANGUAGE sql AS $$
  INSERT INTO valuations (id, kind, created_at, updated_at) VALUES (id, kind, created, created);
  INSERT INTO entries (id, account_id, entryable_type, entryable_id, date, amount, currency, name, created_at, updated_at)
  VALUES (id, account, 'Valuation', id, date, amount,
    COALESCE(currency, (SELECT a.currency FROM accounts a WHERE a.id = account)), kind, created, created);
  SELECT id;
$$;

-- A deterministic uuid from a label.
CREATE OR REPLACE FUNCTION pg_temp.bc_id(label text) RETURNS uuid
LANGUAGE sql AS $$ SELECT md5(label)::uuid $$;
