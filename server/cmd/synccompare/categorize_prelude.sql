-- Helpers for the categorization scenarios (scenarios-categorize.yml),
-- created in the session that runs a scenario's setup. Everything is in the
-- Dylan family; ids come from labels, so both copies get the same rows.

CREATE OR REPLACE FUNCTION pg_temp.ct_id(label text) RETURNS uuid
LANGUAGE sql AS $$ SELECT md5(label)::uuid $$;

-- A category; parent is another ct_cat label or a fixture category id.
CREATE OR REPLACE FUNCTION pg_temp.ct_cat(label text, name text, parent uuid DEFAULT NULL) RETURNS uuid
LANGUAGE sql AS $$
  INSERT INTO categories (id, name, parent_id, family_id, created_at, updated_at)
  VALUES (pg_temp.ct_id('cat:' || label), name, parent, '0b631e3a-088a-52b3-a227-d61eba1c12fd',
    timestamp '2026-01-01 10:00:00', timestamp '2026-01-01 10:00:00');
  SELECT pg_temp.ct_id('cat:' || label);
$$;

CREATE OR REPLACE FUNCTION pg_temp.ct_merchant(label text, name text) RETURNS uuid
LANGUAGE sql AS $$
  INSERT INTO merchants (id, name, type, family_id, created_at, updated_at)
  VALUES (pg_temp.ct_id('merchant:' || label), name, 'FamilyMerchant', '0b631e3a-088a-52b3-a227-d61eba1c12fd',
    timestamp '2026-01-01 10:00:00', timestamp '2026-01-01 10:00:00');
  SELECT pg_temp.ct_id('merchant:' || label);
$$;

-- A transaction on the Checking account (or account). category and
-- merchant are ct_cat / ct_merchant labels (netflix is the fixture's); created orders the training
-- sets (newest first).
CREATE OR REPLACE FUNCTION pg_temp.ct_txn(label text, name text, amount numeric, category text DEFAULT NULL,
  merchant text DEFAULT NULL, notes text DEFAULT NULL, kind text DEFAULT 'standard', locked jsonb DEFAULT '{}',
  excluded boolean DEFAULT false, date date DEFAULT '2026-12-10', created timestamp DEFAULT '2026-12-10 10:00:00',
  account uuid DEFAULT '720db67d-edd7-5941-9160-d7f03e14fdac', currency text DEFAULT 'USD') RETURNS uuid
LANGUAGE sql AS $$
  INSERT INTO transactions (id, category_id, merchant_id, kind, locked_attributes, created_at, updated_at)
  VALUES (pg_temp.ct_id('txn:' || label),
    CASE WHEN category IS NULL THEN NULL ELSE pg_temp.ct_id('cat:' || category) END,
    CASE WHEN merchant IS NULL THEN NULL WHEN merchant = 'netflix' THEN '7994fbef-1110-5334-b430-6385a5315894'::uuid
      ELSE pg_temp.ct_id('merchant:' || merchant) END,
    kind, locked, created, created);
  INSERT INTO entries (id, account_id, entryable_type, entryable_id, date, amount, currency, name, notes, excluded,
    created_at, updated_at)
  VALUES (pg_temp.ct_id('entry:' || label), account, 'Transaction', pg_temp.ct_id('txn:' || label), date, amount,
    currency, name, notes, excluded, created, created);
  SELECT pg_temp.ct_id('txn:' || label);
$$;

-- A family with a history to learn from: 34 categorized transactions over
-- five categories with merchants, and the categories AI can pick.
CREATE OR REPLACE FUNCTION pg_temp.ct_seed() RETURNS void
LANGUAGE plpgsql AS $$
DECLARE
  i int;
BEGIN
  PERFORM pg_temp.ct_cat('groceries', 'Groceries');
  PERFORM pg_temp.ct_cat('transport', 'Transport');
  PERFORM pg_temp.ct_cat('subscriptions', 'Subscriptions');
  PERFORM pg_temp.ct_cat('salary', 'Salary');
  PERFORM pg_temp.ct_cat('restaurants2', 'Lunch', '00af9db3-bbd2-5eb6-a7da-8054d96d1b9c');
  PERFORM pg_temp.ct_merchant('ica', 'ICA');
  PERFORM pg_temp.ct_merchant('sl', 'SL');
  PERFORM pg_temp.ct_merchant('spotify', 'Spotify');
  PERFORM pg_temp.ct_merchant('employer', 'Acme AB');
  PERFORM pg_temp.ct_merchant('pelikan', 'Pelikan');
  FOR i IN 1..8 LOOP
    PERFORM pg_temp.ct_txn('ica' || i, 'ICA SUPERMARKET STOCKHOLM ' || (1000 + i * 37), 120 + i * 53.25, 'groceries', 'ica',
      created => timestamp '2026-11-01 10:00:00' + i * interval '1 hour');
  END LOOP;
  FOR i IN 1..6 LOOP
    PERFORM pg_temp.ct_txn('sl' || i, 'SL ACCESS 30 DAGAR ' || i, 970, 'transport', 'sl',
      created => timestamp '2026-11-02 10:00:00' + i * interval '1 hour');
  END LOOP;
  FOR i IN 1..6 LOOP
    PERFORM pg_temp.ct_txn('spotify' || i, 'SPOTIFY P' || (4000 + i), 119, 'subscriptions', 'spotify',
      created => timestamp '2026-11-03 10:00:00' + i * interval '1 hour');
  END LOOP;
  FOR i IN 1..5 LOOP
    PERFORM pg_temp.ct_txn('netflix' || i, 'NETFLIX.COM 88' || i, 149, 'subscriptions', 'netflix',
      created => timestamp '2026-11-04 10:00:00' + i * interval '1 hour');
  END LOOP;
  FOR i IN 1..5 LOOP
    PERFORM pg_temp.ct_txn('salary' || i, 'LON ACME AB', -32000 - i, 'salary', 'employer',
      created => timestamp '2026-11-05 10:00:00' + i * interval '1 hour');
  END LOOP;
  FOR i IN 1..4 LOOP
    PERFORM pg_temp.ct_txn('pelikan' || i, 'RESTAURANG PELIKAN', 345 + i, 'restaurants2', 'pelikan', notes => 'lunch with team',
      created => timestamp '2026-11-06 10:00:00' + i * interval '1 hour');
  END LOOP;
END $$;

-- The transactions a sync brought in: some near-duplicates of the history
-- (merchant and category follow), some the classifier cannot place, and the
-- ones nothing may touch.
CREATE OR REPLACE FUNCTION pg_temp.ct_new() RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
  PERFORM pg_temp.ct_txn('new-ica', 'ICA SUPERMARKET STOCKHOLM 5521', 233.4, created => '2026-12-20 10:00:00');
  PERFORM pg_temp.ct_txn('new-netflix', 'Netflix com 4411', 149, created => '2026-12-20 10:01:00');
  PERFORM pg_temp.ct_txn('new-sl', 'SL ACCESS 30 DAGAR', 970, merchant => 'sl', created => '2026-12-20 10:02:00');
  PERFORM pg_temp.ct_txn('new-unknown', 'KIOSK 7 HORNET', 42, created => '2026-12-20 10:03:00');
  PERFORM pg_temp.ct_txn('new-cafe', 'Café Ålö & Co', 65.5, notes => 'fika', created => '2026-12-20 10:04:00');
  PERFORM pg_temp.ct_txn('new-refund', 'Refund <online> order', -19.99, created => '2026-12-20 10:05:00');
  PERFORM pg_temp.ct_txn('locked-ica', 'ICA SUPERMARKET STOCKHOLM 7777', 88,
    locked => '{"category_id": "2026-12-01T10:00:00.000Z", "merchant_id": "2026-12-01T10:00:00.000Z"}',
    created => '2026-12-20 10:06:00');
  PERFORM pg_temp.ct_txn('locked-cat', 'SPOTIFY P4999', 119, locked => '{"category_id": "2026-12-01T10:00:00.000Z"}',
    created => '2026-12-20 10:07:00');
  PERFORM pg_temp.ct_txn('transfer', 'Move to ICA savings', 500, kind => 'funds_movement', created => '2026-12-20 10:08:00');
  PERFORM pg_temp.ct_txn('excluded', 'ICA SUPERMARKET STOCKHOLM 1', 50, excluded => true, created => '2026-12-20 10:09:00');
END $$;
