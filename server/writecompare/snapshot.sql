-- Installs the write-compare snapshot in a copy of the visst database.
--
-- Copies every public table into the schema writecompare as it is now, and
-- adds functions that put the public tables back to that state while the
-- servers stay connected:
--
--   SELECT writecompare.changed_tables();       -- tables that differ from the snapshot
--   SELECT writecompare.reset();                -- reload the tables that differ
--   SELECT writecompare.reset(ARRAY['tags']);   -- reload these tables (and those referencing them)
--   SELECT * FROM writecompare.changes(ARRAY['tags']);  -- rows added (+) and removed (-)
--
-- A reload truncates the tables and inserts the snapshot rows again with
-- session_replication_role = replica, so no trigger or foreign key check runs
-- and the rows land in the same physical order every time, then analyzes
-- them. Autovacuum is off for the public tables and every table is analyzed
-- when the snapshot is taken, so both copies keep the same rows in the same
-- places with the same planner statistics: queries without a full ORDER BY
-- then return rows in the same order on both. Sequences go back to their
-- snapshot values. Running this file again takes a new snapshot.

DROP SCHEMA IF EXISTS writecompare CASCADE;
CREATE SCHEMA writecompare;

CREATE TABLE writecompare.wc_tables (
  name text PRIMARY KEY,
  insert_columns text NOT NULL,
  primary_key text[] NOT NULL
);

CREATE TABLE writecompare.wc_sequences (
  name text PRIMARY KEY,
  last_value bigint NOT NULL,
  is_called boolean NOT NULL
);

DO $$
DECLARE
  t record;
  s record;
BEGIN
  FOR t IN
    SELECT c.oid, c.relname FROM pg_class c
    WHERE c.relnamespace = 'public'::regnamespace AND c.relkind IN ('r', 'p')
    ORDER BY c.relname
  LOOP
    EXECUTE format('CREATE TABLE writecompare.%I AS TABLE public.%I', t.relname, t.relname);
    EXECUTE format('ALTER TABLE public.%I SET (autovacuum_enabled = false)', t.relname);
    EXECUTE format('ANALYZE public.%I', t.relname);
    INSERT INTO writecompare.wc_tables (name, insert_columns, primary_key)
    SELECT t.relname,
      (SELECT string_agg(quote_ident(a.attname), ', ' ORDER BY a.attnum)
         FROM pg_attribute a
        WHERE a.attrelid = t.oid AND a.attnum > 0 AND NOT a.attisdropped AND a.attgenerated = ''),
      coalesce((SELECT array_agg(a.attname::text ORDER BY array_position(i.indkey::int2[], a.attnum))
         FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY (i.indkey)
        WHERE i.indrelid = t.oid AND i.indisprimary), '{}');
  END LOOP;
  FOR s IN SELECT sequencename FROM pg_sequences WHERE schemaname = 'public' LOOP
    EXECUTE format('INSERT INTO writecompare.wc_sequences SELECT %L, last_value, is_called FROM public.%I',
      s.sequencename, s.sequencename);
  END LOOP;
END $$;

-- Whether a public table holds other rows than its snapshot (as multisets).
CREATE FUNCTION writecompare.table_changed(table_name text) RETURNS boolean
LANGUAGE plpgsql AS $$
DECLARE
  result boolean;
BEGIN
  EXECUTE format(
    'SELECT EXISTS (SELECT to_jsonb(c) FROM public.%1$I c EXCEPT ALL SELECT to_jsonb(s) FROM writecompare.%1$I s)
         OR EXISTS (SELECT to_jsonb(s) FROM writecompare.%1$I s EXCEPT ALL SELECT to_jsonb(c) FROM public.%1$I c)',
    table_name) INTO result;
  RETURN result;
END $$;

CREATE FUNCTION writecompare.changed_tables() RETURNS text[]
LANGUAGE sql AS $$
  SELECT coalesce(array_agg(name ORDER BY name), '{}') FROM writecompare.wc_tables
  WHERE writecompare.table_changed(name)
$$;

CREATE FUNCTION writecompare.sequences_changed() RETURNS text[]
LANGUAGE plpgsql AS $$
DECLARE
  s record;
  changed text[] := '{}';
  current_value bigint;
  current_called boolean;
BEGIN
  FOR s IN SELECT * FROM writecompare.wc_sequences ORDER BY name LOOP
    EXECUTE format('SELECT last_value, is_called FROM public.%I', s.name) INTO current_value, current_called;
    IF current_value <> s.last_value OR current_called <> s.is_called THEN
      changed := changed || s.name;
    END IF;
  END LOOP;
  RETURN changed;
END $$;

-- Rows of the given tables that are not in the snapshot (+) and snapshot rows
-- no longer in the table (-), as jsonb, generated columns included.
CREATE FUNCTION writecompare.changes(table_names text[])
RETURNS TABLE (table_name text, change text, row_data jsonb)
LANGUAGE plpgsql AS $$
DECLARE
  t text;
BEGIN
  FOREACH t IN ARRAY table_names LOOP
    RETURN QUERY EXECUTE format(
      'SELECT %1$L, ''+'', d FROM (SELECT to_jsonb(c) d FROM public.%1$I c EXCEPT ALL SELECT to_jsonb(s) FROM writecompare.%1$I s) x
       UNION ALL
       SELECT %1$L, ''-'', d FROM (SELECT to_jsonb(s) d FROM writecompare.%1$I s EXCEPT ALL SELECT to_jsonb(c) FROM public.%1$I c) y',
      t);
  END LOOP;
END $$;

-- The given tables plus every table that references one of them by foreign
-- key, directly or not: TRUNCATE needs those in the same statement.
CREATE FUNCTION writecompare.with_referencing(table_names text[]) RETURNS text[]
LANGUAGE sql AS $$
  WITH RECURSIVE closure(oid) AS (
    SELECT c.oid FROM pg_class c
     WHERE c.relnamespace = 'public'::regnamespace AND c.relname = ANY (table_names)
    UNION
    SELECT con.conrelid FROM pg_constraint con JOIN closure ON con.confrelid = closure.oid
     WHERE con.contype = 'f'
  )
  SELECT coalesce(array_agg(c.relname::text ORDER BY c.relname), '{}')
    FROM closure JOIN pg_class c ON c.oid = closure.oid
   WHERE c.relname IN (SELECT name FROM writecompare.wc_tables)
$$;

-- Reloads the given tables (and those referencing them) from the snapshot and
-- resets every sequence. Returns the tables reloaded.
CREATE FUNCTION writecompare.reset(table_names text[]) RETURNS text[]
LANGUAGE plpgsql AS $$
DECLARE
  targets text[];
  t record;
  s record;
BEGIN
  SET LOCAL session_replication_role = replica;
  targets := writecompare.with_referencing(table_names);
  IF cardinality(targets) > 0 THEN
    EXECUTE 'TRUNCATE ' || (SELECT string_agg('public.' || quote_ident(n), ', ') FROM unnest(targets) n);
    FOR t IN SELECT * FROM writecompare.wc_tables WHERE name = ANY (targets) ORDER BY name LOOP
      EXECUTE format('INSERT INTO public.%1$I (%2$s) SELECT %2$s FROM writecompare.%1$I', t.name, t.insert_columns);
      EXECUTE format('ANALYZE public.%I', t.name);
    END LOOP;
  END IF;
  FOR s IN SELECT * FROM writecompare.wc_sequences LOOP
    PERFORM setval(format('public.%I', s.name), s.last_value, s.is_called);
  END LOOP;
  RETURN targets;
END $$;

-- Reloads every table that differs from the snapshot.
CREATE FUNCTION writecompare.reset() RETURNS text[]
LANGUAGE sql AS $$
  SELECT writecompare.reset(writecompare.changed_tables())
$$;

-- Sequences whose value differs from the snapshot, with their current value.
CREATE FUNCTION writecompare.sequence_values()
RETURNS TABLE (name text, last_value bigint, is_called boolean)
LANGUAGE plpgsql AS $$
DECLARE
  s record;
BEGIN
  FOR s IN SELECT * FROM writecompare.wc_sequences wc ORDER BY wc.name LOOP
    RETURN QUERY EXECUTE format(
      'SELECT %L::text, last_value, is_called FROM public.%I WHERE (last_value, is_called) <> (%s, %L::boolean)',
      s.name, s.name, s.last_value, s.is_called);
  END LOOP;
END $$;

-- Every UUID anywhere in the snapshot (ids, foreign keys, inside JSON and
-- text): writecompare treats any other UUID as made by the request.
CREATE FUNCTION writecompare.snapshot_uuids() RETURNS SETOF text
LANGUAGE plpgsql AS $$
DECLARE
  t text;
BEGIN
  FOR t IN SELECT name FROM writecompare.wc_tables LOOP
    RETURN QUERY EXECUTE format(
      'SELECT DISTINCT lower((regexp_matches(to_jsonb(s)::text, %L, %L))[1]) FROM writecompare.%I s',
      '([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})', 'g', t);
  END LOOP;
END $$;

-- A digest of the snapshot, to check that two copies start from the same data.
CREATE FUNCTION writecompare.snapshot_digest() RETURNS text
LANGUAGE plpgsql AS $$
DECLARE
  t text;
  table_digest text;
  digests text := '';
BEGIN
  FOR t IN SELECT name FROM writecompare.wc_tables ORDER BY name LOOP
    EXECUTE format(
      'SELECT md5(coalesce(string_agg(r, E''\n'' ORDER BY r), '''')) FROM (SELECT to_jsonb(s)::text r FROM writecompare.%I s) x', t)
      INTO table_digest;
    digests := digests || t || ':' || table_digest || E'\n';
  END LOOP;
  RETURN md5(digests);
END $$;
