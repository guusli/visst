--
-- PostgreSQL database dump
--

\restrict IIjmFg5DQQbLJfWTLJsvOWDifjrxOnO8COQ6rpcFsMSV9ywuygHr3LCjIgIUiFm

-- Dumped from database version 18.7 (Debian 18.7-1.pgdg13+5)
-- Dumped by pg_dump version 19.0

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

--
-- Name: pgcrypto; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS pgcrypto WITH SCHEMA public;


--
-- Name: EXTENSION pgcrypto; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION pgcrypto IS 'cryptographic functions';


--
-- Name: account_status; Type: TYPE; Schema: public; Owner: -
--

CREATE TYPE public.account_status AS ENUM (
    'ok',
    'syncing',
    'error'
);


--
-- Name: goal_pledge_kind; Type: TYPE; Schema: public; Owner: -
--

CREATE TYPE public.goal_pledge_kind AS ENUM (
    'transfer',
    'manual_save'
);


--
-- Name: goal_pledge_status; Type: TYPE; Schema: public; Owner: -
--

CREATE TYPE public.goal_pledge_status AS ENUM (
    'open',
    'matched',
    'cancelled',
    'expired'
);


SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: account_providers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_providers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    provider_id uuid NOT NULL,
    provider_type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: account_shares; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_shares (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    include_in_finances boolean DEFAULT true NOT NULL,
    permission character varying DEFAULT 'read_only'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL,
    CONSTRAINT chk_account_shares_permission CHECK (((permission)::text = ANY (ARRAY[('full_control'::character varying)::text, ('read_write'::character varying)::text, ('read_only'::character varying)::text])))
);


--
-- Name: account_statements; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.account_statements (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid,
    account_last4_hint character varying(4),
    account_name_hint character varying(200),
    byte_size bigint NOT NULL,
    checksum character varying(64) NOT NULL,
    closing_balance numeric(19,4),
    content_sha256 character varying,
    content_type character varying(100) NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying(3),
    family_id uuid NOT NULL,
    filename character varying(255) NOT NULL,
    institution_name_hint character varying(200),
    match_confidence numeric(5,4),
    opening_balance numeric(19,4),
    parser_confidence numeric(5,4),
    period_end_on date,
    period_start_on date,
    review_status character varying DEFAULT 'unmatched'::character varying NOT NULL,
    sanitized_parser_output jsonb DEFAULT '{}'::jsonb NOT NULL,
    source character varying DEFAULT 'manual_upload'::character varying NOT NULL,
    suggested_account_id uuid,
    updated_at timestamp(6) without time zone NOT NULL,
    upload_status character varying DEFAULT 'stored'::character varying NOT NULL,
    uploader_id uuid,
    CONSTRAINT chk_account_statements_account_last4_hint_length CHECK (((account_last4_hint IS NULL) OR (char_length((account_last4_hint)::text) <= 4))),
    CONSTRAINT chk_account_statements_account_name_hint_length CHECK (((account_name_hint IS NULL) OR (char_length((account_name_hint)::text) <= 200))),
    CONSTRAINT chk_account_statements_byte_size_max CHECK ((byte_size <= 26214400)),
    CONSTRAINT chk_account_statements_byte_size_positive CHECK ((byte_size > 0)),
    CONSTRAINT chk_account_statements_checksum_length CHECK ((char_length((checksum)::text) <= 64)),
    CONSTRAINT chk_account_statements_content_sha256 CHECK (((content_sha256 IS NULL) OR ((content_sha256)::text ~ '^[0-9a-f]{64}$'::text))),
    CONSTRAINT chk_account_statements_content_type_length CHECK ((char_length((content_type)::text) <= 100)),
    CONSTRAINT chk_account_statements_currency_length CHECK (((currency IS NULL) OR (char_length((currency)::text) <= 3))),
    CONSTRAINT chk_account_statements_filename_length CHECK ((char_length((filename)::text) <= 255)),
    CONSTRAINT chk_account_statements_institution_hint_length CHECK (((institution_name_hint IS NULL) OR (char_length((institution_name_hint)::text) <= 200))),
    CONSTRAINT chk_account_statements_match_confidence CHECK (((match_confidence IS NULL) OR ((match_confidence >= (0)::numeric) AND (match_confidence <= (1)::numeric)))),
    CONSTRAINT chk_account_statements_parser_confidence CHECK (((parser_confidence IS NULL) OR ((parser_confidence >= (0)::numeric) AND (parser_confidence <= (1)::numeric)))),
    CONSTRAINT chk_account_statements_period_order CHECK (((period_start_on IS NULL) OR (period_end_on IS NULL) OR (period_start_on <= period_end_on))),
    CONSTRAINT chk_account_statements_review_status CHECK (((review_status)::text = ANY (ARRAY[('unmatched'::character varying)::text, ('linked'::character varying)::text, ('rejected'::character varying)::text]))),
    CONSTRAINT chk_account_statements_source CHECK (((source)::text = 'manual_upload'::text)),
    CONSTRAINT chk_account_statements_upload_status CHECK (((upload_status)::text = ANY (ARRAY[('stored'::character varying)::text, ('failed'::character varying)::text])))
);


--
-- Name: accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_providers_count integer DEFAULT 0 NOT NULL,
    accountable_id uuid,
    accountable_type character varying,
    balance numeric(19,4),
    cash_balance numeric(19,4) DEFAULT 0.0,
    classification character varying GENERATED ALWAYS AS (
CASE
    WHEN ((accountable_type)::text = ANY (ARRAY[('Loan'::character varying)::text, ('CreditCard'::character varying)::text, ('OtherLiability'::character varying)::text])) THEN 'liability'::text
    ELSE 'asset'::text
END) STORED,
    cost_basis_method character varying DEFAULT 'average'::character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    disabled_at timestamp(6) without time zone,
    enable_category_matcher boolean DEFAULT true NOT NULL,
    exclude_from_reports boolean DEFAULT false NOT NULL,
    family_id uuid NOT NULL,
    import_id uuid,
    institution_domain character varying,
    institution_name character varying,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    logo_selection character varying DEFAULT 'automatic'::character varying NOT NULL,
    name character varying,
    notes text,
    owner_id uuid,
    plaid_account_id uuid,
    simplefin_account_id uuid,
    status character varying DEFAULT 'active'::character varying,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT accounts_cost_basis_method_known CHECK (((cost_basis_method)::text = ANY (ARRAY[('average'::character varying)::text, ('fifo'::character varying)::text])))
);


--
-- Name: active_storage_attachments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.active_storage_attachments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    blob_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    name character varying NOT NULL,
    record_id uuid NOT NULL,
    record_type character varying NOT NULL
);


--
-- Name: active_storage_blobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.active_storage_blobs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    byte_size bigint NOT NULL,
    checksum character varying,
    content_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    filename character varying NOT NULL,
    key character varying NOT NULL,
    metadata text,
    service_name character varying NOT NULL
);


--
-- Name: active_storage_variant_records; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.active_storage_variant_records (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    blob_id uuid NOT NULL,
    variation_digest character varying NOT NULL
);


--
-- Name: addresses; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.addresses (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    addressable_id uuid,
    addressable_type character varying,
    country character varying,
    county character varying,
    created_at timestamp(6) without time zone NOT NULL,
    line1 character varying,
    line2 character varying,
    locality character varying,
    postal_code character varying,
    region character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: ai_comparisons; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ai_comparisons (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    agreed boolean NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    feature character varying NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    primary_confidence numeric(5,4),
    primary_route jsonb DEFAULT '{}'::jsonb NOT NULL,
    primary_value character varying,
    shadow_confidence numeric(5,4),
    shadow_route jsonb DEFAULT '{}'::jsonb NOT NULL,
    shadow_value character varying,
    subject_id uuid,
    subject_type character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: ai_generation_run_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ai_generation_run_items (
    run_id uuid NOT NULL,
    "position" integer NOT NULL,
    item_id uuid NOT NULL
);


--
-- Name: ai_generation_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ai_generation_runs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    family_id uuid NOT NULL,
    feature character varying NOT NULL,
    item_count integer NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    step integer DEFAULT 0 NOT NULL,
    next_job jsonb
);


--
-- Name: akahu_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.akahu_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_status character varying,
    account_type character varying,
    akahu_item_id uuid NOT NULL,
    available_balance numeric(19,4),
    balance_limit numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    formatted_account character varying,
    institution_metadata jsonb,
    name character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: akahu_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.akahu_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    app_token text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL,
    user_token text
);


--
-- Name: api_keys; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.api_keys (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    display_key character varying NOT NULL,
    expires_at timestamp(6) without time zone,
    last_used_at timestamp(6) without time zone,
    name character varying,
    revoked_at timestamp(6) without time zone,
    scopes json,
    source character varying DEFAULT 'web'::character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL
);


--
-- Name: ar_internal_metadata; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ar_internal_metadata (
    key character varying NOT NULL,
    value character varying,
    created_at timestamp(6) without time zone NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: archived_exports; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.archived_exports (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    download_token_digest character varying NOT NULL,
    email character varying NOT NULL,
    expires_at timestamp(6) without time zone NOT NULL,
    family_name character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: balances; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.balances (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    balance numeric(19,4) NOT NULL,
    cash_adjustments numeric(19,4) DEFAULT 0.0 NOT NULL,
    cash_balance numeric(19,4) DEFAULT 0.0,
    cash_inflows numeric(19,4) DEFAULT 0.0 NOT NULL,
    cash_outflows numeric(19,4) DEFAULT 0.0 NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying DEFAULT 'USD'::character varying NOT NULL,
    date date NOT NULL,
    end_balance numeric(19,4) GENERATED ALWAYS AS ((((start_cash_balance + ((cash_inflows - cash_outflows) * (flows_factor)::numeric)) + cash_adjustments) + (((start_non_cash_balance + ((non_cash_inflows - non_cash_outflows) * (flows_factor)::numeric)) + net_market_flows) + non_cash_adjustments))) STORED,
    end_cash_balance numeric(19,4) GENERATED ALWAYS AS (((start_cash_balance + ((cash_inflows - cash_outflows) * (flows_factor)::numeric)) + cash_adjustments)) STORED,
    end_non_cash_balance numeric(19,4) GENERATED ALWAYS AS ((((start_non_cash_balance + ((non_cash_inflows - non_cash_outflows) * (flows_factor)::numeric)) + net_market_flows) + non_cash_adjustments)) STORED,
    flows_factor integer DEFAULT 1 NOT NULL,
    holdings_valued_at_parity boolean DEFAULT false NOT NULL,
    net_market_flows numeric(19,4) DEFAULT 0.0 NOT NULL,
    non_cash_adjustments numeric(19,4) DEFAULT 0.0 NOT NULL,
    non_cash_inflows numeric(19,4) DEFAULT 0.0 NOT NULL,
    non_cash_outflows numeric(19,4) DEFAULT 0.0 NOT NULL,
    start_balance numeric(19,4) GENERATED ALWAYS AS ((start_cash_balance + start_non_cash_balance)) STORED,
    start_cash_balance numeric(19,4) DEFAULT 0.0 NOT NULL,
    start_non_cash_balance numeric(19,4) DEFAULT 0.0 NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: binance_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.binance_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_type character varying,
    binance_item_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    extra jsonb DEFAULT '{}'::jsonb NOT NULL,
    institution_metadata jsonb,
    name character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: binance_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.binance_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key text,
    api_secret text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: brex_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.brex_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying NOT NULL,
    account_kind character varying DEFAULT 'cash'::character varying NOT NULL,
    account_limit numeric(19,4),
    account_status character varying,
    account_type character varying,
    available_balance numeric(19,4),
    brex_item_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying DEFAULT 'USD'::character varying NOT NULL,
    current_balance numeric(19,4),
    institution_metadata jsonb,
    name character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: brex_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.brex_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    base_url character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying NOT NULL,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    token text NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: budget_categories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.budget_categories (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    budget_id uuid NOT NULL,
    budgeted_spending numeric(19,4) NOT NULL,
    category_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    rolled_over_amount numeric(19,4) DEFAULT 0.0 NOT NULL,
    rollover_enabled boolean DEFAULT false NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_budget_categories_rolled_over_amount_non_negative CHECK ((rolled_over_amount >= (0)::numeric))
);


--
-- Name: budget_shares; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.budget_shares (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    owner_id uuid NOT NULL,
    permission character varying DEFAULT 'read_only'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    viewer_id uuid NOT NULL
);


--
-- Name: budgets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.budgets (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    budgeted_spending numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    end_date date NOT NULL,
    expected_income numeric(19,4),
    family_id uuid NOT NULL,
    start_date date NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid
);


--
-- Name: categories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.categories (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    classification_unused character varying DEFAULT 'expense'::character varying NOT NULL,
    color character varying DEFAULT '#6172F3'::character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    last_used_at timestamp(6) without time zone,
    lucide_icon character varying DEFAULT 'shapes'::character varying NOT NULL,
    name character varying NOT NULL,
    parent_id uuid,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: chats; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.chats (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    error jsonb,
    instructions character varying,
    latest_assistant_response_id character varying,
    title character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL
);


--
-- Name: coinbase_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.coinbase_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_status character varying,
    account_type character varying,
    coinbase_item_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(34,18),
    institution_metadata jsonb,
    name character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: coinbase_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.coinbase_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key text,
    api_secret text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: coinspot_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.coinspot_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying NOT NULL,
    account_type character varying,
    coinspot_item_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    extra jsonb DEFAULT '{}'::jsonb NOT NULL,
    institution_metadata jsonb,
    name character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: coinspot_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.coinspot_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key text,
    api_secret text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_name character varying,
    institution_url character varying,
    last_nonce bigint DEFAULT 0 NOT NULL,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: coinstats_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.coinstats_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_status character varying,
    account_type character varying,
    coinstats_item_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    institution_metadata jsonb,
    name character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    updated_at timestamp(6) without time zone NOT NULL,
    wallet_address character varying
);


--
-- Name: coinstats_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.coinstats_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    exchange_connection_id character varying,
    exchange_portfolio_id character varying,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: credit_cards; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.credit_cards (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    after_intro_apr numeric(10,2),
    annual_fee numeric(10,2),
    apr numeric(10,2),
    available_credit numeric(10,2),
    created_at timestamp(6) without time zone NOT NULL,
    credit_limit numeric(10,2),
    day_count_convention character varying DEFAULT 'actual_365'::character varying NOT NULL,
    due_day integer,
    due_days_after_close integer,
    expiration_date date,
    intro_apr_expires_on date,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    minimum_payment numeric(10,2),
    minimum_payment_floor numeric(10,2),
    minimum_payment_percent numeric(5,2),
    statement_close_day integer,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_credit_cards_day_count_convention CHECK (((day_count_convention)::text = ANY (ARRAY[('actual_365'::character varying)::text, ('actual_360'::character varying)::text]))),
    CONSTRAINT chk_credit_cards_due_day CHECK (((due_day >= 1) AND (due_day <= 31))),
    CONSTRAINT chk_credit_cards_due_days_after_close CHECK (((due_days_after_close >= 1) AND (due_days_after_close <= 60))),
    CONSTRAINT chk_credit_cards_minimum_payment_percent CHECK (((minimum_payment_percent >= (0)::numeric) AND (minimum_payment_percent <= (100)::numeric))),
    CONSTRAINT chk_credit_cards_statement_close_day CHECK (((statement_close_day >= 1) AND (statement_close_day <= 31)))
);


--
-- Name: cryptos; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cryptos (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    subtype character varying,
    tax_treatment character varying DEFAULT 'taxable'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: data_enrichments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.data_enrichments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    attribute_name character varying,
    created_at timestamp(6) without time zone NOT NULL,
    enrichable_id uuid NOT NULL,
    enrichable_type character varying NOT NULL,
    metadata jsonb,
    source character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    value jsonb
);


--
-- Name: debug_log_entries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.debug_log_entries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid,
    account_provider_id uuid,
    category character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid,
    level character varying NOT NULL,
    message text NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    provider_key character varying,
    source character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid,
    CONSTRAINT chk_debug_log_entries_level CHECK (((level)::text = ANY (ARRAY[('debug'::character varying)::text, ('info'::character varying)::text, ('warn'::character varying)::text, ('error'::character varying)::text])))
);


--
-- Name: depositories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.depositories (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: enable_banking_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.enable_banking_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_status character varying,
    account_type character varying,
    anchor_pending_total numeric(19,4),
    balance_evidence_verified boolean DEFAULT false NOT NULL,
    balance_verified boolean DEFAULT false NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    credit_limit numeric(19,4),
    currency character varying,
    current_balance numeric(19,4),
    early_fetched_at timestamp(6) without time zone,
    enable_banking_item_id uuid NOT NULL,
    iban character varying,
    identification_hashes jsonb DEFAULT '[]'::jsonb,
    ignored boolean DEFAULT false NOT NULL,
    institution_metadata jsonb,
    name character varying,
    pending_total numeric(19,4),
    product character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    treat_balance_as_available_credit boolean DEFAULT false CONSTRAINT enable_banking_accounts_treat_balance_as_available_cre_not_null NOT NULL,
    uid character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: enable_banking_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.enable_banking_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    application_id character varying,
    aspsp_auth_approach character varying,
    aspsp_id character varying,
    aspsp_maximum_consent_validity integer,
    aspsp_name character varying,
    aspsp_psu_types jsonb DEFAULT '[]'::jsonb,
    aspsp_required_psu_headers jsonb DEFAULT '[]'::jsonb,
    authorization_id character varying,
    client_certificate text,
    country_code character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    full_history_fetch_requested_at timestamp(6) without time zone,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    last_psu_ip character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    psu_type character varying,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    requested_consent_valid_until timestamp(6) without time zone,
    scheduled_for_deletion boolean DEFAULT false,
    session_expires_at timestamp(6) without time zone,
    session_id character varying,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: entries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.entries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    amount numeric(19,4) NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    date date,
    entryable_id uuid,
    entryable_type character varying,
    excluded boolean DEFAULT false NOT NULL,
    external_id character varying,
    idempotency_key character varying,
    import_id uuid,
    import_locked boolean DEFAULT false NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    name character varying NOT NULL,
    notes text,
    parent_entry_id uuid,
    reconciled_status character varying DEFAULT 'unreconciled'::character varying NOT NULL,
    plaid_id character varying,
    reconciled_at timestamp(6) without time zone,
    reconciled_by_import_id uuid,
    reconciled_by_statement_id uuid,
    source character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    user_modified boolean DEFAULT false NOT NULL,
    CONSTRAINT chk_entries_reconciled_at_present_when_statement_set CHECK (((reconciled_by_statement_id IS NULL) OR (reconciled_at IS NOT NULL))),
    CONSTRAINT chk_entries_reconciled_status CHECK (((reconciled_status)::text = ANY (ARRAY[('unreconciled'::character varying)::text, ('cleared'::character varying)::text, ('reconciled'::character varying)::text])))
);


--
-- Name: eval_datasets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.eval_datasets (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    active boolean DEFAULT true,
    created_at timestamp(6) without time zone NOT NULL,
    description character varying,
    eval_type character varying NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb,
    name character varying NOT NULL,
    sample_count integer DEFAULT 0,
    updated_at timestamp(6) without time zone NOT NULL,
    version character varying DEFAULT '1.0'::character varying NOT NULL
);


--
-- Name: eval_results; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.eval_results (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    actual_output jsonb NOT NULL,
    alternative_match boolean DEFAULT false,
    completion_tokens integer,
    correct boolean NOT NULL,
    cost numeric(10,6),
    created_at timestamp(6) without time zone NOT NULL,
    eval_run_id uuid NOT NULL,
    eval_sample_id uuid NOT NULL,
    exact_match boolean DEFAULT false,
    fuzzy_score double precision,
    hierarchical_match boolean DEFAULT false,
    latency_ms integer,
    metadata jsonb DEFAULT '{}'::jsonb,
    null_expected boolean DEFAULT false,
    null_returned boolean DEFAULT false,
    prompt_tokens integer,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: eval_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.eval_runs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    completed_at timestamp(6) without time zone,
    created_at timestamp(6) without time zone NOT NULL,
    error_message text,
    eval_dataset_id uuid NOT NULL,
    metrics jsonb DEFAULT '{}'::jsonb,
    model character varying NOT NULL,
    name character varying,
    provider character varying NOT NULL,
    provider_config jsonb DEFAULT '{}'::jsonb,
    started_at timestamp(6) without time zone,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    total_completion_tokens integer DEFAULT 0,
    total_cost numeric(10,6) DEFAULT 0.0,
    total_prompt_tokens integer DEFAULT 0,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: eval_samples; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.eval_samples (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    context_data jsonb DEFAULT '{}'::jsonb,
    created_at timestamp(6) without time zone NOT NULL,
    difficulty character varying DEFAULT 'medium'::character varying,
    eval_dataset_id uuid NOT NULL,
    expected_output jsonb NOT NULL,
    input_data jsonb NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb,
    tags character varying[] DEFAULT '{}'::character varying[],
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: exchange_rate_pairs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.exchange_rate_pairs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    first_provider_rate_on date,
    from_currency character varying NOT NULL,
    provider_name character varying,
    quoted_directly boolean DEFAULT false NOT NULL,
    to_currency character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: exchange_rates; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.exchange_rates (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    date date NOT NULL,
    from_currency character varying NOT NULL,
    rate numeric NOT NULL,
    to_currency character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_exchange_rates_rate_positive CHECK (((rate > (0)::numeric) AND (rate <> 'NaN'::numeric) AND ((rate)::text <> 'Infinity'::text)))
);


--
-- Name: families; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.families (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    ai_prompt_overrides jsonb DEFAULT '{}'::jsonb NOT NULL,
    assistant_type character varying DEFAULT 'builtin'::character varying NOT NULL,
    auto_generate_transaction_names boolean DEFAULT false NOT NULL,
    auto_match_transfers_disabled boolean DEFAULT false NOT NULL,
    auto_sync_on_login boolean DEFAULT true NOT NULL,
    bayes_settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    bills_feed_token character varying,
    categories_locked boolean DEFAULT false NOT NULL,
    categorization_confidence_threshold numeric(3,2) DEFAULT 0.7 NOT NULL,
    categorization_shadow_rate numeric(3,2) DEFAULT 0.0 NOT NULL,
    country character varying DEFAULT 'US'::character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying DEFAULT 'USD'::character varying,
    data_enrichment_enabled boolean DEFAULT false,
    date_format character varying DEFAULT '%m-%d-%Y'::character varying,
    default_account_sharing character varying DEFAULT 'shared'::character varying NOT NULL,
    early_access boolean DEFAULT false,
    enabled_currencies character varying[],
    household_budget_enabled boolean DEFAULT true NOT NULL,
    investment_contributions_as_spending boolean DEFAULT true NOT NULL,
    last_sync_all_attempted_at timestamp(6) without time zone,
    latest_sync_activity_at timestamp(6) without time zone DEFAULT CURRENT_TIMESTAMP,
    latest_sync_completed_at timestamp(6) without time zone DEFAULT CURRENT_TIMESTAMP,
    locale character varying DEFAULT 'en'::character varying,
    manual_reconciliation boolean DEFAULT false NOT NULL,
    moniker character varying DEFAULT 'Family'::character varying NOT NULL,
    month_start_day integer DEFAULT 1 NOT NULL,
    name character varying,
    personal_budgets boolean DEFAULT false NOT NULL,
    recurring_transactions_disabled boolean DEFAULT false NOT NULL,
    stripe_customer_id character varying,
    timezone character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    vector_store_endpoint character varying,
    vector_store_id character varying,
    CONSTRAINT chk_families_categorization_confidence_threshold CHECK (((categorization_confidence_threshold >= (0)::numeric) AND (categorization_confidence_threshold <= (1)::numeric))),
    CONSTRAINT chk_families_categorization_shadow_rate CHECK (((categorization_shadow_rate >= (0)::numeric) AND (categorization_shadow_rate <= (1)::numeric))),
    CONSTRAINT chk_families_default_account_sharing CHECK (((default_account_sharing)::text = ANY (ARRAY[('shared'::character varying)::text, ('private'::character varying)::text]))),
    CONSTRAINT month_start_day_range CHECK (((month_start_day >= 1) AND (month_start_day <= 28)))
);


--
-- Name: family_documents; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.family_documents (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid,
    content_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    file_size integer,
    filename character varying NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb,
    provider_file_id character varying,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    uploader_id uuid
);


--
-- Name: family_exports; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.family_exports (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: family_merchant_associations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.family_merchant_associations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    merchant_id uuid NOT NULL,
    unlinked_at timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: financekit_account_lineages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_account_lineages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid,
    account_origin character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    status character varying DEFAULT 'active'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT financekit_lineage_account_origin CHECK (((account_origin IS NULL) OR ((account_origin)::text = ANY (ARRAY[('created'::character varying)::text, ('linked'::character varying)::text]))))
);


--
-- Name: financekit_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    accountable_type character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    financekit_account_lineage_id uuid NOT NULL,
    financekit_item_id uuid NOT NULL,
    institution_name character varying,
    ledger_timezone character varying NOT NULL,
    mapping_digest character varying NOT NULL,
    mapping_version integer DEFAULT 1 NOT NULL,
    name character varying NOT NULL,
    source_id uuid NOT NULL,
    subtype character varying NOT NULL,
    unavailable_at timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: financekit_balance_observations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_balance_observations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    amount numeric(19,4) NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    direction character varying NOT NULL,
    financekit_account_id uuid,
    financekit_account_lineage_id uuid CONSTRAINT financekit_balance_observat_financekit_account_lineage_not_null NOT NULL,
    kind character varying NOT NULL,
    observed_at timestamp(6) without time zone NOT NULL,
    source_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: financekit_batches; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_batches (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    accepted_at timestamp(6) without time zone NOT NULL,
    applied_at timestamp(6) without time zone,
    attempts integer DEFAULT 0 NOT NULL,
    batch_id uuid NOT NULL,
    capture_id uuid NOT NULL,
    capture_mode character varying NOT NULL,
    captured_at timestamp(6) without time zone NOT NULL,
    chunk_count integer NOT NULL,
    chunk_index integer NOT NULL,
    counts jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    downstream_completed_at timestamp(6) without time zone,
    error_code character varying,
    financekit_item_id uuid NOT NULL,
    generation bigint NOT NULL,
    payload bytea,
    payload_digest character varying NOT NULL,
    predecessor_digest character varying,
    retry_at timestamp(6) without time zone,
    sequence bigint NOT NULL,
    snapshot_complete boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'accepted'::character varying NOT NULL,
    stream_id uuid NOT NULL,
    sync_id uuid,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT financekit_batch_stream_values CHECK (((sequence > 0) AND (generation > 0) AND (chunk_index >= 0) AND (chunk_count > 0) AND (chunk_index < chunk_count)))
);


--
-- Name: financekit_conflicts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_conflicts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    details jsonb DEFAULT '{}'::jsonb NOT NULL,
    family_id uuid NOT NULL,
    financekit_account_lineage_id uuid,
    financekit_item_id uuid NOT NULL,
    financekit_transaction_id uuid,
    kind character varying NOT NULL,
    resolution character varying,
    resolved_at timestamp(6) without time zone,
    resolved_by_id uuid,
    status character varying DEFAULT 'open'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: financekit_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    consent jsonb NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    credential_digest character varying,
    enrollment_digest character varying NOT NULL,
    enrollment_id uuid NOT NULL,
    family_id uuid NOT NULL,
    generation bigint DEFAULT 1 NOT NULL,
    last_accepted_at timestamp(6) without time zone,
    last_captured_at timestamp(6) without time zone,
    last_device_contact_at timestamp(6) without time zone,
    last_downstream_at timestamp(6) without time zone,
    last_imported_at timestamp(6) without time zone,
    next_sequence bigint DEFAULT 1 NOT NULL,
    predecessor_digest character varying,
    publisher_id uuid NOT NULL,
    purge_completed_at timestamp(6) without time zone,
    purge_requested_at timestamp(6) without time zone,
    repair_reason character varying,
    replaces_financekit_item_id uuid,
    status character varying DEFAULT 'pending_mapping'::character varying NOT NULL,
    stream_id uuid,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL,
    CONSTRAINT financekit_items_positive_stream CHECK (((generation > 0) AND (next_sequence > 0)))
);


--
-- Name: financekit_transactions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.financekit_transactions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    entry_id uuid,
    financekit_account_id uuid,
    financekit_account_lineage_id uuid NOT NULL,
    generation bigint NOT NULL,
    ledger_imported boolean DEFAULT false NOT NULL,
    raw_payload jsonb,
    review_required boolean DEFAULT false NOT NULL,
    sequence bigint NOT NULL,
    source_id uuid NOT NULL,
    status character varying NOT NULL,
    tombstoned_at timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: fio_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.fio_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    bank_id character varying,
    bic character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    fio_account_id character varying,
    fio_item_id uuid NOT NULL,
    history_synced_from date,
    iban character varying,
    ignored boolean DEFAULT false NOT NULL,
    institution_metadata jsonb,
    name character varying NOT NULL,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    sync_start_date date,
    transactions_synced_through date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: fio_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.fio_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    history_unlock_required_at timestamp(6) without time zone,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date date,
    token text,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: goal_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.goal_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    allocated_amount numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    goal_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_goal_accounts_allocation_non_negative CHECK (((allocated_amount IS NULL) OR (allocated_amount >= (0)::numeric)))
);


--
-- Name: goal_pledges; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.goal_pledges (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    amount numeric(19,4) NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    expires_at timestamp(6) without time zone NOT NULL,
    goal_id uuid NOT NULL,
    kind public.goal_pledge_kind NOT NULL,
    matched_transaction_id uuid,
    status public.goal_pledge_status DEFAULT 'open'::public.goal_pledge_status NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_goal_pledges_amount_positive CHECK ((amount > (0)::numeric))
);


--
-- Name: goals; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.goals (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    color character varying,
    completed_amount numeric(19,4),
    completed_at timestamp(6) without time zone,
    consumed_amount numeric(19,4) DEFAULT 0.0 NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    family_id uuid NOT NULL,
    icon character varying,
    kind character varying DEFAULT 'one_off'::character varying NOT NULL,
    name character varying NOT NULL,
    notes text,
    progress_basis character varying DEFAULT 'balance'::character varying NOT NULL,
    state character varying DEFAULT 'active'::character varying NOT NULL,
    target_amount numeric(19,4) NOT NULL,
    target_date date,
    target_mode character varying DEFAULT 'fixed'::character varying NOT NULL,
    target_months integer,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_goals_consumed_amount_non_negative CHECK ((consumed_amount >= (0)::numeric)),
    CONSTRAINT chk_goals_kind_enum CHECK (((kind)::text = ANY (ARRAY[('one_off'::character varying)::text, ('maintained'::character varying)::text]))),
    CONSTRAINT chk_goals_progress_basis_enum CHECK (((progress_basis)::text = ANY (ARRAY[('balance'::character varying)::text, ('contributions'::character varying)::text]))),
    CONSTRAINT chk_goals_target_mode_enum CHECK (((target_mode)::text = ANY (ARRAY[('fixed'::character varying)::text, ('months_of_expenses'::character varying)::text]))),
    CONSTRAINT chk_savings_goals_name_length CHECK ((char_length((name)::text) <= 255)),
    CONSTRAINT chk_savings_goals_state_enum CHECK (((state)::text = ANY (ARRAY[('active'::character varying)::text, ('paused'::character varying)::text, ('completed'::character varying)::text, ('archived'::character varying)::text]))),
    CONSTRAINT chk_savings_goals_target_amount_positive CHECK ((target_amount > (0)::numeric))
);


--
-- Name: holding_lot_disposals; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.holding_lot_disposals (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    lot_source_entry_id uuid,
    qty numeric(34,18) NOT NULL,
    sale_entry_id uuid NOT NULL,
    unit_cost numeric(25,10),
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT holding_lot_disposals_qty_positive CHECK ((qty > (0)::numeric))
);


--
-- Name: holding_lots; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.holding_lots (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    acquired_on date,
    clamped boolean DEFAULT false NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    manual_total_cost numeric(19,4),
    origin_security_id uuid,
    qty numeric(34,18) NOT NULL,
    security_id uuid NOT NULL,
    source_entry_id uuid,
    unit_cost numeric(25,10),
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT holding_lots_manual_total_cost_non_negative CHECK ((manual_total_cost >= (0)::numeric)),
    CONSTRAINT holding_lots_qty_non_negative CHECK ((qty >= (0)::numeric))
);


--
-- Name: holdings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.holdings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    account_provider_id uuid,
    amount numeric(19,4) NOT NULL,
    cost_basis numeric(19,4),
    cost_basis_carried boolean DEFAULT false NOT NULL,
    cost_basis_locked boolean DEFAULT false NOT NULL,
    cost_basis_locked_at timestamp(6) without time zone,
    cost_basis_locked_qty numeric(34,18),
    cost_basis_locked_unit_cost numeric(19,4),
    cost_basis_source character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    date date NOT NULL,
    external_id character varying,
    price numeric(19,4) NOT NULL,
    price_at_parity boolean DEFAULT false NOT NULL,
    provider_security_id uuid,
    qty numeric(34,18) NOT NULL,
    security_id uuid NOT NULL,
    security_locked boolean DEFAULT false NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: ibkr_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ibkr_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    cash_balance numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    ibkr_account_id character varying,
    ibkr_item_id uuid NOT NULL,
    institution_metadata jsonb,
    last_activities_sync timestamp(6) without time zone,
    last_holdings_sync timestamp(6) without time zone,
    name character varying,
    raw_activities_payload jsonb DEFAULT '{}'::jsonb,
    raw_cash_report_payload jsonb DEFAULT '[]'::jsonb,
    raw_equity_summary_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_holdings_payload jsonb DEFAULT '[]'::jsonb,
    report_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: ibkr_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.ibkr_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    query_id character varying,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    token character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: impersonation_session_logs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.impersonation_session_logs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    action character varying,
    controller character varying,
    created_at timestamp(6) without time zone NOT NULL,
    impersonation_session_id uuid NOT NULL,
    ip_address character varying,
    method character varying,
    path text,
    updated_at timestamp(6) without time zone NOT NULL,
    user_agent text
);


--
-- Name: impersonation_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.impersonation_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    impersonated_id uuid NOT NULL,
    impersonator_id uuid NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: import_mappings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.import_mappings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    create_when_empty boolean DEFAULT true,
    created_at timestamp(6) without time zone NOT NULL,
    import_id uuid NOT NULL,
    key character varying,
    mappable_id uuid,
    mappable_type character varying,
    type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    value character varying
);


--
-- Name: import_rows; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.import_rows (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account character varying,
    actions text,
    active boolean,
    amount character varying,
    category character varying,
    category_classification character varying,
    category_color character varying,
    category_icon character varying,
    category_parent character varying,
    conditions text,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    date character varying,
    effective_date character varying,
    entity_type character varying,
    exchange_operating_mic character varying,
    import_id uuid NOT NULL,
    merchant_color character varying,
    merchant_website character varying,
    name character varying,
    notes text,
    price character varying,
    qty character varying,
    resource_type character varying,
    rule_group character varying,
    source_row_number integer NOT NULL,
    tags character varying,
    ticker character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_import_rows_source_row_number_positive CHECK ((source_row_number > 0))
);


--
-- Name: import_sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.import_sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    client_session_id character varying(255),
    created_at timestamp(6) without time zone NOT NULL,
    error_details jsonb DEFAULT '{}'::jsonb NOT NULL,
    expected_chunks integer,
    family_id uuid NOT NULL,
    import_type character varying DEFAULT 'SureImport'::character varying NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    summary jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_import_sessions_client_session_id_present CHECK (((client_session_id IS NULL) OR (btrim((client_session_id)::text) <> ''::text))),
    CONSTRAINT chk_import_sessions_error_details_object CHECK ((jsonb_typeof(error_details) = 'object'::text)),
    CONSTRAINT chk_import_sessions_expected_chunks_positive CHECK (((expected_chunks IS NULL) OR (expected_chunks > 0))),
    CONSTRAINT chk_import_sessions_import_type CHECK (((import_type)::text = 'SureImport'::text)),
    CONSTRAINT chk_import_sessions_status CHECK (((status)::text = ANY (ARRAY[('pending'::character varying)::text, ('importing'::character varying)::text, ('complete'::character varying)::text, ('failed'::character varying)::text]))),
    CONSTRAINT chk_import_sessions_summary_object CHECK ((jsonb_typeof(summary) = 'object'::text))
);


--
-- Name: import_source_mappings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.import_source_mappings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    import_session_id uuid NOT NULL,
    source_id character varying(255) NOT NULL,
    source_type character varying(64) NOT NULL,
    target_id uuid NOT NULL,
    target_type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_import_source_mappings_source_id_present CHECK ((btrim((source_id)::text) <> ''::text)),
    CONSTRAINT chk_import_source_mappings_source_type CHECK (((source_type)::text = ANY (ARRAY[('Account'::character varying)::text, ('Category'::character varying)::text, ('Tag'::character varying)::text, ('Merchant'::character varying)::text, ('RecurringTransaction'::character varying)::text, ('RecurringOccurrence'::character varying)::text, ('Transaction'::character varying)::text, ('Budget'::character varying)::text, ('Security'::character varying)::text, ('Rule'::character varying)::text]))),
    CONSTRAINT chk_import_source_mappings_source_type_present CHECK ((btrim((source_type)::text) <> ''::text)),
    CONSTRAINT chk_import_source_mappings_target_type CHECK (((target_type)::text = ANY (ARRAY[('Account'::character varying)::text, ('Category'::character varying)::text, ('Tag'::character varying)::text, ('Merchant'::character varying)::text, ('RecurringTransaction'::character varying)::text, ('RecurringOccurrence'::character varying)::text, ('Transaction'::character varying)::text, ('Budget'::character varying)::text, ('Security'::character varying)::text, ('Rule'::character varying)::text]))),
    CONSTRAINT chk_import_source_mappings_target_type_present CHECK ((btrim((target_type)::text) <> ''::text))
);


--
-- Name: imports; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.imports (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_col_label character varying,
    account_id uuid,
    account_statement_id uuid,
    ai_summary text,
    amount_col_label character varying,
    amount_type_identifier_value character varying,
    amount_type_inflow_value character varying,
    amount_type_strategy character varying DEFAULT 'signed_amount'::character varying,
    category_col_label character varying,
    checksum character varying(64),
    claim character varying,
    client_chunk_id character varying(255),
    col_sep character varying DEFAULT ','::character varying,
    column_mappings jsonb,
    created_at timestamp(6) without time zone NOT NULL,
    currency_col_label character varying,
    date_col_label character varying,
    date_format character varying DEFAULT '%m/%d/%Y'::character varying,
    document_type character varying,
    entity_type_col_label character varying,
    error character varying,
    error_details jsonb DEFAULT '{}'::jsonb NOT NULL,
    exchange_operating_mic_col_label character varying,
    expected_record_counts jsonb DEFAULT '{}'::jsonb NOT NULL,
    extracted_data jsonb,
    extraction_checks jsonb,
    family_id uuid NOT NULL,
    import_session_id uuid,
    name_col_label character varying,
    normalized_csv_str character varying,
    notes_col_label character varying,
    number_format character varying,
    price_col_label character varying,
    qty_col_label character varying,
    raw_file_str character varying,
    read_as character varying,
    read_model character varying,
    read_with character varying,
    readback_verification jsonb DEFAULT '{}'::jsonb NOT NULL,
    reread_token character varying,
    rows_count integer DEFAULT 0 NOT NULL,
    rows_to_skip integer DEFAULT 0 NOT NULL,
    sequence integer,
    signage_convention character varying DEFAULT 'inflows_positive'::character varying,
    source_import_id uuid,
    source_pdf_import_id uuid,
    status character varying,
    summary jsonb DEFAULT '{}'::jsonb NOT NULL,
    tags_col_label character varying,
    ticker_col_label character varying,
    type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_imports_checksum_sha256_length CHECK (((checksum IS NULL) OR (length((checksum)::text) = 64))),
    CONSTRAINT chk_imports_client_chunk_id_present CHECK (((client_chunk_id IS NULL) OR (btrim((client_chunk_id)::text) <> ''::text))),
    CONSTRAINT chk_imports_error_details_object CHECK ((jsonb_typeof(error_details) = 'object'::text)),
    CONSTRAINT chk_imports_session_checksum_present CHECK (((import_session_id IS NULL) OR (checksum IS NOT NULL))),
    CONSTRAINT chk_imports_session_sequence_positive CHECK (((sequence IS NULL) OR (sequence > 0))),
    CONSTRAINT chk_imports_session_sequence_present CHECK (((import_session_id IS NULL) OR (sequence IS NOT NULL))),
    CONSTRAINT chk_imports_summary_object CHECK ((jsonb_typeof(summary) = 'object'::text))
);


--
-- Name: indexa_capital_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.indexa_capital_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_number character varying,
    account_status character varying,
    account_type character varying,
    activities_fetch_pending boolean DEFAULT false,
    cash_balance numeric(19,4) DEFAULT 0.0,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    ignored boolean DEFAULT false NOT NULL,
    indexa_capital_account_id character varying,
    indexa_capital_authorization_id character varying,
    indexa_capital_item_id uuid NOT NULL,
    institution_metadata jsonb,
    last_activities_sync timestamp(6) without time zone,
    last_holdings_sync timestamp(6) without time zone,
    name character varying,
    provider character varying,
    raw_activities_payload jsonb DEFAULT '[]'::jsonb,
    raw_holdings_payload jsonb DEFAULT '[]'::jsonb,
    raw_payload jsonb,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: indexa_capital_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.indexa_capital_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_token text,
    created_at timestamp(6) without time zone NOT NULL,
    document character varying,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    password text,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL,
    username character varying
);


--
-- Name: insights; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.insights (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    body text NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying DEFAULT 'USD'::character varying NOT NULL,
    dedup_key character varying NOT NULL,
    dismissed_at timestamp(6) without time zone,
    facts jsonb DEFAULT '{}'::jsonb NOT NULL,
    family_id uuid NOT NULL,
    generated_at timestamp(6) without time zone DEFAULT CURRENT_TIMESTAMP NOT NULL,
    insight_type character varying NOT NULL,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    notification_version integer DEFAULT 1 NOT NULL,
    period_end date,
    period_start date,
    priority character varying DEFAULT 'medium'::character varying NOT NULL,
    read_at timestamp(6) without time zone,
    status character varying DEFAULT 'active'::character varying NOT NULL,
    title character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_insights_priority CHECK (((priority)::text = ANY (ARRAY[('high'::character varying)::text, ('medium'::character varying)::text, ('low'::character varying)::text]))),
    CONSTRAINT chk_insights_status CHECK (((status)::text = ANY (ARRAY[('active'::character varying)::text, ('read'::character varying)::text, ('dismissed'::character varying)::text, ('expired'::character varying)::text])))
);


--
-- Name: investments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.investments (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: invitations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.invitations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    accepted_at timestamp(6) without time zone,
    created_at timestamp(6) without time zone NOT NULL,
    email character varying,
    expires_at timestamp(6) without time zone,
    family_id uuid NOT NULL,
    inviter_id uuid NOT NULL,
    role character varying,
    token character varying,
    token_digest character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: invite_codes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.invite_codes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    token character varying NOT NULL,
    token_digest character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: kraken_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.kraken_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying NOT NULL,
    account_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    extra jsonb DEFAULT '{}'::jsonb NOT NULL,
    institution_metadata jsonb,
    kraken_item_id uuid NOT NULL,
    name character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: kraken_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.kraken_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key text,
    api_secret text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_name character varying,
    institution_url character varying,
    last_nonce bigint DEFAULT 0 NOT NULL,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: llm_usages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.llm_usages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    cache_creation_tokens integer,
    cache_read_tokens integer,
    call_id uuid,
    completion_tokens integer DEFAULT 0 NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    estimated_cost numeric(10,6),
    family_id uuid NOT NULL,
    finish_reason character varying,
    metadata jsonb DEFAULT '{}'::jsonb,
    model character varying NOT NULL,
    operation character varying NOT NULL,
    prompt_tokens integer DEFAULT 0 NOT NULL,
    provider character varying NOT NULL,
    status character varying DEFAULT 'succeeded'::character varying NOT NULL,
    total_tokens integer DEFAULT 0 NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_llm_usages_cache_creation_tokens_non_negative CHECK (((cache_creation_tokens IS NULL) OR (cache_creation_tokens >= 0))),
    CONSTRAINT chk_llm_usages_cache_read_tokens_non_negative CHECK (((cache_read_tokens IS NULL) OR (cache_read_tokens >= 0))),
    CONSTRAINT chk_llm_usages_status CHECK (((status)::text = ANY (ARRAY[('succeeded'::character varying)::text, ('failed'::character varying)::text, ('cancelled'::character varying)::text])))
);


--
-- Name: loans; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.loans (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    day_count_convention character varying DEFAULT 'thirty_360'::character varying NOT NULL,
    down_payment numeric(19,4),
    initial_balance numeric(19,4),
    insurance_rate numeric(8,4),
    insurance_rate_type character varying,
    interest_rate numeric(10,3),
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    principal_only_transfers boolean DEFAULT false NOT NULL,
    rate_type character varying,
    start_date date,
    subtype character varying,
    term_months integer,
    updated_at timestamp(6) without time zone NOT NULL,
    variable_rate_schedule jsonb DEFAULT '{}'::jsonb NOT NULL,
    CONSTRAINT chk_loans_day_count_convention CHECK (((day_count_convention)::text = ANY (ARRAY[('thirty_360'::character varying)::text, ('actual_365'::character varying)::text, ('actual_actual'::character varying)::text]))),
    CONSTRAINT chk_loans_down_payment_non_negative CHECK (((down_payment IS NULL) OR (down_payment >= (0)::numeric))),
    CONSTRAINT chk_loans_insurance_rate_non_negative CHECK (((insurance_rate IS NULL) OR (insurance_rate >= (0)::numeric))),
    CONSTRAINT chk_loans_insurance_rate_type CHECK (((insurance_rate_type IS NULL) OR ((insurance_rate_type)::text = ANY (ARRAY[('level_term'::character varying)::text, ('decreasing_life'::character varying)::text]))))
);


--
-- Name: lunchflow_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.lunchflow_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_status character varying,
    account_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    history_synced_from timestamp(6) without time zone,
    holdings_supported boolean DEFAULT true NOT NULL,
    institution_metadata jsonb,
    lunchflow_item_id uuid NOT NULL,
    name character varying,
    provider character varying,
    raw_holdings_payload jsonb,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    transactions_synced_through timestamp(6) without time zone,
    treat_balance_as_available_credit boolean DEFAULT false NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: lunchflow_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.lunchflow_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key text,
    base_url character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: merchants; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.merchants (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    color character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid,
    logo_url character varying,
    name character varying NOT NULL,
    provider_merchant_id character varying,
    source character varying,
    type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    website_url character varying
);


--
-- Name: mercury_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mercury_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying NOT NULL,
    account_status character varying,
    account_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    institution_metadata jsonb,
    mercury_item_id uuid NOT NULL,
    name character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    transactions_sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: mercury_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mercury_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    base_url character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    token text,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: messages; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.messages (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    ai_model character varying,
    chat_id uuid NOT NULL,
    content text,
    created_at timestamp(6) without time zone NOT NULL,
    debug boolean DEFAULT false,
    provider_id character varying,
    reasoning boolean DEFAULT false,
    status character varying DEFAULT 'complete'::character varying NOT NULL,
    type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: mobile_devices; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.mobile_devices (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    app_version character varying,
    created_at timestamp(6) without time zone NOT NULL,
    device_id character varying,
    device_name character varying,
    device_type character varying,
    last_seen_at timestamp(6) without time zone,
    os_version character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL
);


--
-- Name: monobank_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.monobank_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_kind character varying,
    account_status character varying,
    account_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    credit_limit numeric(19,4),
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    history_synced_from timestamp(6) without time zone,
    ignored boolean DEFAULT false NOT NULL,
    institution_metadata jsonb,
    monobank_item_id uuid NOT NULL,
    name character varying NOT NULL,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    statement_synced_through timestamp(6) without time zone,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: monobank_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.monobank_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_token text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: notification_deliveries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.notification_deliveries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    rule_id uuid NOT NULL,
    transaction_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: oauth_access_grants; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_access_grants (
    id bigint NOT NULL,
    application_id bigint NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    expires_in integer NOT NULL,
    redirect_uri text NOT NULL,
    resource_owner_id character varying NOT NULL,
    revoked_at timestamp(6) without time zone,
    scopes character varying DEFAULT ''::character varying NOT NULL,
    token character varying NOT NULL,
    code_challenge character varying,
    code_challenge_method character varying
);


--
-- Name: oauth_access_grants_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.oauth_access_grants_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: oauth_access_grants_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.oauth_access_grants_id_seq OWNED BY public.oauth_access_grants.id;


--
-- Name: oauth_access_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_access_tokens (
    id bigint NOT NULL,
    application_id bigint NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    expires_in integer,
    mobile_device_id uuid,
    previous_refresh_token character varying DEFAULT ''::character varying NOT NULL,
    refresh_token character varying,
    resource_owner_id character varying,
    revoked_at timestamp(6) without time zone,
    scopes character varying,
    token character varying NOT NULL
);


--
-- Name: oauth_access_tokens_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.oauth_access_tokens_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: oauth_access_tokens_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.oauth_access_tokens_id_seq OWNED BY public.oauth_access_tokens.id;


--
-- Name: oauth_applications; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_applications (
    id bigint NOT NULL,
    confidential boolean DEFAULT true NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    name character varying NOT NULL,
    owner_id uuid,
    owner_type character varying,
    redirect_uri text NOT NULL,
    scopes character varying DEFAULT ''::character varying NOT NULL,
    secret character varying NOT NULL,
    uid character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: oauth_applications_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.oauth_applications_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: oauth_applications_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.oauth_applications_id_seq OWNED BY public.oauth_applications.id;


--
-- Name: oidc_identities; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oidc_identities (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    info jsonb DEFAULT '{}'::jsonb,
    issuer character varying,
    last_authenticated_at timestamp(6) without time zone,
    provider character varying NOT NULL,
    uid character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL
);


--
-- Name: onchain_wallet_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.onchain_wallet_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    asset_kind character varying NOT NULL,
    chain character varying NOT NULL,
    content_hash character varying,
    contract_address character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    decimals integer DEFAULT 0 NOT NULL,
    extra jsonb DEFAULT '{}'::jsonb NOT NULL,
    name character varying,
    onchain_wallet_item_id uuid NOT NULL,
    quantity numeric(32,18) DEFAULT 0.0 NOT NULL,
    raw_movements_payload jsonb,
    raw_payload jsonb,
    symbol character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    wallet_address character varying NOT NULL,
    CONSTRAINT chk_onchain_wallet_accounts_known_asset_kind CHECK (((asset_kind)::text = ANY (ARRAY[('native'::character varying)::text, ('erc20'::character varying)::text, ('spl'::character varying)::text]))),
    CONSTRAINT chk_onchain_wallet_accounts_token_has_contract CHECK ((((asset_kind)::text = 'native'::text) OR (contract_address IS NOT NULL)))
);


--
-- Name: onchain_wallet_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.onchain_wallet_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    etherscan_api_key text,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: other_assets; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.other_assets (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: other_liabilities; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.other_liabilities (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: page_cache_entries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.page_cache_entries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    bytes integer NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    last_used_at timestamp(6) without time zone NOT NULL,
    page_key character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: plaid_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plaid_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    available_balance numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    mask character varying,
    name character varying NOT NULL,
    plaid_id character varying NOT NULL,
    plaid_item_id uuid NOT NULL,
    plaid_subtype character varying,
    plaid_type character varying NOT NULL,
    raw_holdings_payload jsonb DEFAULT '{}'::jsonb,
    raw_liabilities_payload jsonb DEFAULT '{}'::jsonb,
    raw_payload jsonb DEFAULT '{}'::jsonb,
    raw_transactions_payload jsonb DEFAULT '{}'::jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: plaid_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.plaid_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_token character varying,
    available_products character varying[] DEFAULT '{}'::character varying[],
    billed_products character varying[] DEFAULT '{}'::character varying[],
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_id character varying,
    institution_url character varying,
    name character varying,
    next_cursor character varying,
    owner_id uuid,
    plaid_id character varying NOT NULL,
    plaid_region character varying DEFAULT 'us'::character varying NOT NULL,
    raw_institution_payload jsonb DEFAULT '{}'::jsonb,
    raw_payload jsonb DEFAULT '{}'::jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: properties; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.properties (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    area_unit character varying,
    area_value integer,
    avm_external_id character varying,
    avm_last_synced_on date,
    avm_provider character varying,
    cost_tag_id uuid,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    year_built integer,
    CONSTRAINT properties_avm_provider_check CHECK (((avm_provider IS NULL) OR ((avm_provider)::text = ANY (ARRAY[('rentcast'::character varying)::text, ('realie'::character varying)::text, ('chimnie'::character varying)::text, ('terrascoutx'::character varying)::text]))))
);


--
-- Name: provider_request_counts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.provider_request_counts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    count integer DEFAULT 0 NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    period character varying NOT NULL,
    provider_key character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: push_deliveries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.push_deliveries (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    attempted_at timestamp(6) without time zone,
    created_at timestamp(6) without time zone NOT NULL,
    enqueued_at timestamp(6) without time zone,
    insight_id uuid,
    insight_version integer,
    provider_attempts integer DEFAULT 0 NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    subscription_id uuid NOT NULL,
    subscription_type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_push_deliveries_insight_version CHECK ((((insight_id IS NULL) AND (insight_version IS NULL)) OR ((insight_id IS NOT NULL) AND (insight_version IS NOT NULL) AND (insight_version > 0)))),
    CONSTRAINT chk_push_deliveries_provider_attempts CHECK ((provider_attempts >= 0)),
    CONSTRAINT chk_push_deliveries_status CHECK (((status)::text = ANY (ARRAY[('pending'::character varying)::text, ('accepted'::character varying)::text, ('skipped'::character varying)::text, ('rejected'::character varying)::text, ('failed'::character varying)::text, ('enqueue_failed'::character varying)::text])))
);


--
-- Name: push_subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.push_subscriptions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    device_key_digest character varying,
    environment character varying NOT NULL,
    last_registered_at timestamp(6) without time zone NOT NULL,
    platform character varying DEFAULT 'ios'::character varying NOT NULL,
    token character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL,
    CONSTRAINT chk_push_subscriptions_environment CHECK (((environment)::text = ANY (ARRAY[('sandbox'::character varying)::text, ('production'::character varying)::text]))),
    CONSTRAINT chk_push_subscriptions_platform CHECK (((platform)::text = 'ios'::text))
);


--
-- Name: questrade_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.questrade_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_status character varying,
    account_type character varying,
    activities_fetch_pending boolean DEFAULT false,
    cash_balance numeric(19,4) DEFAULT 0.0,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    institution_metadata jsonb,
    last_activities_sync timestamp(6) without time zone,
    last_holdings_sync timestamp(6) without time zone,
    name character varying,
    provider character varying,
    questrade_account_id character varying,
    questrade_authorization_id character varying,
    questrade_item_id uuid NOT NULL,
    raw_activities_payload jsonb DEFAULT '[]'::jsonb,
    raw_balances_payload jsonb,
    raw_holdings_payload jsonb DEFAULT '[]'::jsonb,
    raw_payload jsonb,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: questrade_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.questrade_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_server character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    refresh_token text,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: recurrence_rules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurrence_rules (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    day_of_month integer,
    frequency character varying NOT NULL,
    "interval" integer DEFAULT 1 NOT NULL,
    month_of_year integer,
    "position" integer DEFAULT 0 NOT NULL,
    recurring_transaction_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    weekday integer,
    weekday_ordinal integer,
    CONSTRAINT chk_recurrence_rules_day_of_month_range CHECK (((day_of_month IS NULL) OR ((day_of_month >= '-1'::integer) AND (day_of_month <= 31) AND (day_of_month <> 0)))),
    CONSTRAINT chk_recurrence_rules_frequency CHECK (((frequency)::text = ANY (ARRAY[('weekly'::character varying)::text, ('monthly'::character varying)::text, ('yearly'::character varying)::text]))),
    CONSTRAINT chk_recurrence_rules_interval_positive CHECK (("interval" > 0)),
    CONSTRAINT chk_recurrence_rules_month_of_year_range CHECK (((month_of_year IS NULL) OR ((month_of_year >= 1) AND (month_of_year <= 12)))),
    CONSTRAINT chk_recurrence_rules_ordinal_requires_weekday CHECK (((weekday_ordinal IS NULL) OR (weekday IS NOT NULL))),
    CONSTRAINT chk_recurrence_rules_single_day_spec CHECK ((NOT ((day_of_month IS NOT NULL) AND (weekday IS NOT NULL)))),
    CONSTRAINT chk_recurrence_rules_weekday_ordinal_range CHECK (((weekday_ordinal IS NULL) OR ((weekday_ordinal >= '-1'::integer) AND (weekday_ordinal <= 5) AND (weekday_ordinal <> 0)))),
    CONSTRAINT chk_recurrence_rules_weekday_range CHECK (((weekday IS NULL) OR ((weekday >= 0) AND (weekday <= 6))))
);


--
-- Name: recurring_allocations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurring_allocations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    allocated_amount numeric(19,4) NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    entry_id uuid,
    match_confidence numeric(5,4),
    match_signals jsonb DEFAULT '{}'::jsonb NOT NULL,
    paid_on date,
    recurring_occurrence_id uuid NOT NULL,
    source character varying NOT NULL,
    source_amount numeric(19,4),
    source_currency character varying,
    state character varying DEFAULT 'confirmed'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_recurring_allocations_amount_positive CHECK ((allocated_amount > (0)::numeric)),
    CONSTRAINT chk_recurring_allocations_source CHECK (((source)::text = ANY (ARRAY[('auto_matched'::character varying)::text, ('user_confirmed'::character varying)::text, ('user_created'::character varying)::text]))),
    CONSTRAINT chk_recurring_allocations_state CHECK (((state)::text = ANY (ARRAY[('suggested'::character varying)::text, ('confirmed'::character varying)::text])))
);


--
-- Name: recurring_match_rejections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurring_match_rejections (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    entry_id uuid NOT NULL,
    recurring_transaction_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: recurring_occurrences; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurring_occurrences (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    closed_at timestamp(6) without time zone,
    closed_source character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    due_on date NOT NULL,
    expected_amount numeric(19,4),
    family_id uuid NOT NULL,
    notes text,
    original_due_on date NOT NULL,
    recurring_transaction_id uuid NOT NULL,
    snoozed_until date,
    status character varying DEFAULT 'scheduled'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_recurring_occurrences_closed_source CHECK (((closed_source IS NULL) OR ((closed_source)::text = ANY (ARRAY[('auto'::character varying)::text, ('user'::character varying)::text])))),
    CONSTRAINT chk_recurring_occurrences_closed_state CHECK ((((status)::text = 'scheduled'::text) = (closed_at IS NULL))),
    CONSTRAINT chk_recurring_occurrences_status CHECK (((status)::text = ANY (ARRAY[('scheduled'::character varying)::text, ('paid'::character varying)::text, ('skipped'::character varying)::text, ('missed'::character varying)::text])))
);


--
-- Name: recurring_price_changes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurring_price_changes (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    effective_on date NOT NULL,
    entry_id uuid,
    new_amount numeric(19,4) NOT NULL,
    previous_amount numeric(19,4) NOT NULL,
    recurring_transaction_id uuid NOT NULL,
    source character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: recurring_transaction_suggestions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurring_transaction_suggestions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    family_id uuid NOT NULL,
    user_id uuid NOT NULL,
    recurring_transaction_id uuid,
    entry_id uuid,
    income boolean DEFAULT false NOT NULL,
    mode character varying NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    result jsonb,
    error character varying,
    created_at timestamp(6) without time zone NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT recurring_transaction_suggestions_one_subject CHECK (((recurring_transaction_id IS NOT NULL) <> (entry_id IS NOT NULL)))
);


--
-- Name: recurring_transactions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.recurring_transactions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid,
    amount numeric(19,4) NOT NULL,
    amount_strategy character varying DEFAULT 'fixed'::character varying NOT NULL,
    amount_tolerance_pct numeric(5,2) DEFAULT 7.5 NOT NULL,
    anchor_date date,
    autopay boolean DEFAULT false NOT NULL,
    bill_type character varying DEFAULT 'bill'::character varying NOT NULL,
    cancelled_on date,
    category_id uuid,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    declared_on date,
    dedup_scope character varying DEFAULT ''::character varying NOT NULL,
    destination_account_id uuid,
    end_after_count integer,
    end_mode character varying DEFAULT 'never'::character varying NOT NULL,
    end_on date,
    expected_amount_avg numeric(19,4),
    expected_amount_max numeric(19,4),
    expected_amount_min numeric(19,4),
    expected_day_of_month integer NOT NULL,
    family_id uuid NOT NULL,
    holiday_calendar character varying,
    last_occurrence_date date NOT NULL,
    manual boolean DEFAULT false NOT NULL,
    match_days_early integer DEFAULT 2 NOT NULL,
    match_days_late integer DEFAULT 7 NOT NULL,
    matcher_hints jsonb DEFAULT '{}'::jsonb NOT NULL,
    merchant_id uuid,
    name character varying,
    next_expected_date date NOT NULL,
    notes text,
    notify_days_before integer,
    occurrence_count integer DEFAULT 0 NOT NULL,
    overdue_grace_days integer,
    payment_url character varying,
    renews_on date,
    replaced_by_id uuid,
    status character varying DEFAULT 'active'::character varying NOT NULL,
    trial_ends_on date,
    upcoming_window_days integer,
    updated_at timestamp(6) without time zone NOT NULL,
    weekend_adjust character varying DEFAULT 'none'::character varying NOT NULL,
    CONSTRAINT chk_recurring_txns_transfer_distinct_accounts CHECK (((destination_account_id IS NULL) OR (destination_account_id <> account_id))),
    CONSTRAINT chk_recurring_txns_transfer_requires_source CHECK (((destination_account_id IS NULL) OR (account_id IS NOT NULL)))
);


--
-- Name: redbark_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.redbark_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_details_fetched_at timestamp(6) without time zone,
    account_status character varying,
    account_type character varying,
    available_balance numeric(19,4),
    connection_id character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    ignored boolean DEFAULT false NOT NULL,
    institution_metadata jsonb,
    name character varying NOT NULL,
    provider character varying,
    raw_account_details_payload jsonb,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    redbark_account_id character varying NOT NULL,
    redbark_item_id uuid NOT NULL,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: redbark_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.redbark_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key text NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying NOT NULL,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: rejected_transfers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rejected_transfers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    inflow_transaction_id uuid NOT NULL,
    outflow_transaction_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: retirement_plan_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.retirement_plan_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    retirement_plan_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: retirement_plan_streams; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.retirement_plan_streams (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id uuid,
    annual_amount numeric(19,4) NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    end_year integer,
    indexed boolean DEFAULT true NOT NULL,
    kind character varying NOT NULL,
    name character varying NOT NULL,
    retirement_plan_id uuid NOT NULL,
    source character varying DEFAULT 'manual'::character varying NOT NULL,
    start_year integer,
    updated_at timestamp(6) without time zone NOT NULL,
    valued_on date NOT NULL,
    CONSTRAINT chk_retirement_plan_streams_amount CHECK ((annual_amount > (0)::numeric)),
    CONSTRAINT chk_retirement_plan_streams_kind CHECK (((kind)::text = ANY (ARRAY[('expense'::character varying)::text, ('income'::character varying)::text, ('one_off'::character varying)::text]))),
    CONSTRAINT chk_retirement_plan_streams_source CHECK (((source)::text = ANY (ARRAY[('seeded_living_costs'::character varying)::text, ('seeded_loan'::character varying)::text, ('manual'::character varying)::text]))),
    CONSTRAINT chk_retirement_plan_streams_years CHECK (((end_year IS NULL) OR (start_year IS NULL) OR (end_year >= start_year)))
);


--
-- Name: retirement_plans; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.retirement_plans (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    birth_year integer,
    created_at timestamp(6) without time zone NOT NULL,
    end_age integer DEFAULT 90 NOT NULL,
    expected_annual_return numeric(6,4) DEFAULT 0.05 NOT NULL,
    inflation_rate numeric(6,4) DEFAULT 0.03 NOT NULL,
    mode character varying DEFAULT 'traditional'::character varying NOT NULL,
    retirement_date date,
    return_volatility numeric(5,4) DEFAULT 0.12 NOT NULL,
    safe_withdrawal_rate numeric(5,4) DEFAULT 0.04 NOT NULL,
    savings_rate numeric(5,4),
    streams_seeded_on date,
    success_target numeric(5,4) DEFAULT 0.9 NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL,
    CONSTRAINT chk_retirement_plans_birth_year CHECK (((birth_year IS NULL) OR ((birth_year >= 1900) AND (birth_year <= 2100)))),
    CONSTRAINT chk_retirement_plans_end_age CHECK (((end_age >= 50) AND (end_age <= 120))),
    CONSTRAINT chk_retirement_plans_expected_annual_return CHECK (((expected_annual_return > ('-1'::integer)::numeric) AND (expected_annual_return <= (1)::numeric))),
    CONSTRAINT chk_retirement_plans_inflation_rate CHECK (((inflation_rate > ('-1'::integer)::numeric) AND (inflation_rate <= (1)::numeric))),
    CONSTRAINT chk_retirement_plans_mode CHECK (((mode)::text = ANY (ARRAY[('traditional'::character varying)::text, ('fire'::character varying)::text]))),
    CONSTRAINT chk_retirement_plans_return_volatility CHECK (((return_volatility >= (0)::numeric) AND (return_volatility <= (1)::numeric))),
    CONSTRAINT chk_retirement_plans_safe_withdrawal_rate CHECK (((safe_withdrawal_rate > (0)::numeric) AND (safe_withdrawal_rate <= (1)::numeric))),
    CONSTRAINT chk_retirement_plans_savings_rate CHECK (((savings_rate IS NULL) OR ((savings_rate >= (0)::numeric) AND (savings_rate <= (1)::numeric)))),
    CONSTRAINT chk_retirement_plans_success_target CHECK (((success_target > (0)::numeric) AND (success_target <= (1)::numeric)))
);


--
-- Name: rule_actions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_actions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    action_type character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    rule_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    value character varying
);


--
-- Name: rule_conditions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_conditions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    condition_type character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    operator character varying NOT NULL,
    parent_id uuid,
    rule_id uuid,
    updated_at timestamp(6) without time zone NOT NULL,
    value character varying
);


--
-- Name: rule_groups; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_groups (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    name character varying NOT NULL,
    "position" integer DEFAULT 0 NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: rule_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_runs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    error_message text,
    executed_at timestamp(6) without time zone NOT NULL,
    execution_type character varying NOT NULL,
    job_transactions_modified integer DEFAULT 0 NOT NULL,
    pending_jobs_count integer DEFAULT 0 NOT NULL,
    rule_id uuid NOT NULL,
    rule_name character varying,
    status character varying NOT NULL,
    transactions_awaiting_ai integer DEFAULT 0 NOT NULL,
    transactions_modified integer DEFAULT 0 NOT NULL,
    transactions_processed integer DEFAULT 0 NOT NULL,
    transactions_queued integer DEFAULT 0 NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: rules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rules (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    active boolean DEFAULT false NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    effective_date date,
    family_id uuid NOT NULL,
    name character varying,
    "position" integer DEFAULT 0 NOT NULL,
    resource_type character varying NOT NULL,
    rule_group_id uuid,
    stop_processing boolean DEFAULT false NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    apply_immediately boolean DEFAULT false NOT NULL
);


--
-- Name: schema_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.schema_migrations (
    version character varying NOT NULL
);


--
-- Name: securities; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.securities (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    asset_class character varying,
    asset_sub_class character varying,
    classification_fetched_at timestamp(6) without time zone,
    classification_fetched_from character varying,
    classification_locked boolean DEFAULT false NOT NULL,
    classification_source character varying,
    constituents_fetched_at timestamp(6) without time zone,
    constituents_fetched_from character varying,
    constituents_replaced_at timestamp(6) without time zone,
    country_code character varying,
    country_source character varying,
    created_at timestamp(6) without time zone NOT NULL,
    exchange_acronym character varying,
    exchange_mic character varying,
    exchange_operating_mic character varying,
    failed_fetch_at timestamp(6) without time zone,
    failed_fetch_count integer DEFAULT 0 NOT NULL,
    first_provider_price_on date,
    first_provider_price_source character varying,
    industry character varying,
    kind character varying DEFAULT 'standard'::character varying NOT NULL,
    last_health_check_at timestamp(6) without time zone,
    logo_url character varying,
    name character varying,
    offline boolean DEFAULT false NOT NULL,
    offline_reason character varying,
    price_provider character varying,
    region character varying,
    sector character varying,
    ticker character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    website_url character varying,
    CONSTRAINT chk_securities_asset_class CHECK (((asset_class)::text = ANY (ARRAY[('alternative_investment'::character varying)::text, ('commodity'::character varying)::text, ('equity'::character varying)::text, ('fixed_income'::character varying)::text, ('liquidity'::character varying)::text, ('real_estate'::character varying)::text]))),
    CONSTRAINT chk_securities_asset_sub_class CHECK (((asset_sub_class)::text = ANY (ARRAY[('bond'::character varying)::text, ('cash'::character varying)::text, ('collectible'::character varying)::text, ('commodity'::character varying)::text, ('cryptocurrency'::character varying)::text, ('etf'::character varying)::text, ('loan'::character varying)::text, ('mutual_fund'::character varying)::text, ('precious_metal'::character varying)::text, ('private_equity'::character varying)::text, ('real_estate'::character varying)::text, ('stock'::character varying)::text]))),
    CONSTRAINT chk_securities_classification_source CHECK (((classification_source)::text = ANY (ARRAY[('provider'::character varying)::text, ('manual'::character varying)::text, ('ai'::character varying)::text, ('default'::character varying)::text]))),
    CONSTRAINT chk_securities_country_source CHECK (((country_source)::text = ANY (ARRAY[('user_hint'::character varying)::text, ('provider'::character varying)::text]))),
    CONSTRAINT chk_securities_kind CHECK (((kind)::text = ANY (ARRAY[('standard'::character varying)::text, ('cash'::character varying)::text])))
);


--
-- Name: security_audit_logs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.security_audit_logs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    event_type character varying NOT NULL,
    ip_address text,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_agent text,
    user_email text,
    user_id uuid
);


--
-- Name: security_classification_proposals; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.security_classification_proposals (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    asset_class character varying,
    asset_sub_class character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    rationale text,
    region character varying,
    sector character varying,
    security_id uuid NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_classification_proposals_status CHECK (((status)::text = ANY (ARRAY[('pending'::character varying)::text, ('approved'::character varying)::text, ('rejected'::character varying)::text])))
);


--
-- Name: security_constituents; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.security_constituents (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    exchange character varying,
    name character varying,
    security_id uuid NOT NULL,
    ticker character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    weight numeric(9,6),
    CONSTRAINT chk_security_constituents_weight_nonnegative CHECK (((weight IS NULL) OR ((weight >= (0)::numeric) AND (weight <> 'NaN'::numeric))))
);


--
-- Name: security_prices; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.security_prices (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    carried_forward boolean DEFAULT false NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying DEFAULT 'USD'::character varying NOT NULL,
    date date NOT NULL,
    price numeric(19,4) NOT NULL,
    provisional boolean DEFAULT false NOT NULL,
    security_id uuid,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: security_splits; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.security_splits (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    denominator integer NOT NULL,
    ex_date date NOT NULL,
    numerator integer NOT NULL,
    security_id uuid NOT NULL,
    source character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT security_splits_not_one_to_one CHECK ((numerator <> denominator)),
    CONSTRAINT security_splits_positive_terms CHECK (((numerator > 0) AND (denominator > 0)))
);


--
-- Name: sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sessions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    active_impersonator_session_id uuid,
    created_at timestamp(6) without time zone NOT NULL,
    data jsonb DEFAULT '{}'::jsonb,
    ip_address character varying,
    ip_address_digest character varying,
    prev_transaction_page_params jsonb DEFAULT '{}'::jsonb,
    subscribed_at timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL,
    user_agent character varying,
    user_id uuid NOT NULL
);


--
-- Name: settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.settings (
    id bigint NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    value text,
    var character varying NOT NULL
);


--
-- Name: settings_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.settings_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: settings_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.settings_id_seq OWNED BY public.settings.id;


--
-- Name: sharesight_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sharesight_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    cash_anchor_amount numeric(19,4),
    cash_anchor_on date,
    cash_balance numeric(19,4),
    cash_mode character varying DEFAULT 'broker'::character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    dividend_account_id uuid,
    dividend_mode character varying DEFAULT 'with_cash'::character varying NOT NULL,
    funding_account_id uuid,
    funding_match_terms jsonb DEFAULT '[]'::jsonb NOT NULL,
    name character varying,
    raw_cash_transactions_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_holdings_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_payload jsonb,
    raw_payouts_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_trades_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    settlement_account_id uuid,
    settlement_starts_on date,
    settlement_window_days integer DEFAULT 7 NOT NULL,
    sharesight_account_id character varying,
    sharesight_item_id uuid NOT NULL,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: sharesight_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sharesight_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    client_id character varying,
    client_secret character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: simplefin_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.simplefin_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_subtype character varying,
    account_type character varying,
    available_balance numeric(19,4),
    balance_date timestamp(6) without time zone,
    balance_sign_override character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    extra jsonb,
    name character varying,
    org_data jsonb,
    raw_holdings_payload jsonb,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    simplefin_item_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    holdings_requested_at timestamp(6) without time zone,
    account_requested_at timestamp(6) without time zone,
    CONSTRAINT chk_simplefin_accounts_balance_sign_override CHECK (((balance_sign_override)::text = ANY (ARRAY[('credit'::character varying)::text, ('debt'::character varying)::text])))
);


--
-- Name: simplefin_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.simplefin_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_url text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: snaptrade_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.snaptrade_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_number character varying,
    account_status character varying,
    account_type character varying,
    activities_fetch_failed boolean DEFAULT false NOT NULL,
    activities_fetch_pending boolean DEFAULT false,
    brokerage_name character varying,
    cash_balance numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    institution_metadata jsonb,
    last_activities_sync timestamp(6) without time zone,
    last_holdings_sync timestamp(6) without time zone,
    liability_signs_fixed_at timestamp(6) without time zone,
    name character varying,
    provider character varying,
    raw_activities_payload jsonb DEFAULT '[]'::jsonb,
    raw_balances_payload jsonb DEFAULT '[]'::jsonb,
    raw_holdings_payload jsonb DEFAULT '[]'::jsonb,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    snaptrade_account_id character varying,
    snaptrade_authorization_id character varying,
    snaptrade_item_id uuid NOT NULL,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: snaptrade_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.snaptrade_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    client_id character varying,
    consumer_key character varying,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    last_synced_at timestamp(6) without time zone,
    name character varying,
    oauth_access_token text,
    oauth_refresh_token text,
    oauth_scope character varying,
    oauth_token_expires_at timestamp(6) without time zone,
    oauth_token_type character varying,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    snaptrade_user_id character varying,
    snaptrade_user_secret character varying,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: sophtron_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sophtron_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying NOT NULL,
    account_number_mask character varying,
    account_status character varying,
    account_sub_type character varying,
    account_type character varying,
    available_balance numeric(19,4),
    balance numeric(19,4),
    balance_sign_override character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    customer_id character varying,
    institution_metadata jsonb,
    last_updated timestamp(6) without time zone,
    lender_signed boolean,
    manual_sync boolean DEFAULT false NOT NULL,
    member_id character varying,
    name character varying NOT NULL,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    sophtron_item_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT chk_sophtron_accounts_balance_sign_override CHECK (((balance_sign_override)::text = ANY (ARRAY[('credit'::character varying)::text, ('debt'::character varying)::text])))
);


--
-- Name: sophtron_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sophtron_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_key character varying NOT NULL,
    base_url character varying,
    created_at timestamp(6) without time zone NOT NULL,
    current_job_id character varying,
    current_job_sophtron_account_id uuid,
    customer_id character varying,
    customer_name character varying,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    job_status character varying,
    last_connection_error text,
    manual_sync boolean DEFAULT false NOT NULL,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    raw_customer_payload jsonb,
    raw_institution_payload jsonb,
    raw_job_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id character varying NOT NULL,
    user_institution_id character varying
);


--
-- Name: sso_audit_logs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_audit_logs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    event_type character varying NOT NULL,
    ip_address character varying,
    metadata jsonb DEFAULT '{}'::jsonb NOT NULL,
    provider character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    user_agent character varying,
    user_id uuid
);


--
-- Name: sso_identity_blocks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_identity_blocks (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    identity_label text NOT NULL,
    legacy_digest_key text,
    provider character varying NOT NULL,
    uid character varying,
    uid_digest character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: sso_providers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sso_providers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    client_id character varying,
    client_secret character varying,
    created_at timestamp(6) without time zone NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    icon character varying,
    issuer character varying,
    label character varying NOT NULL,
    name character varying NOT NULL,
    redirect_uri character varying,
    settings jsonb DEFAULT '{}'::jsonb NOT NULL,
    strategy character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.subscriptions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    amount numeric(19,4),
    cancel_at_period_end boolean DEFAULT false NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_period_ends_at timestamp(6) without time zone,
    family_id uuid NOT NULL,
    "interval" character varying,
    status character varying NOT NULL,
    stripe_id character varying,
    trial_ends_at timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: sync_schedules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sync_schedules (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    interval_minutes integer NOT NULL,
    next_run_at timestamp(6) without time zone NOT NULL,
    syncable_id uuid NOT NULL,
    syncable_type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: syncs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.syncs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    cancel_requested_at timestamp(6) without time zone,
    completed_at timestamp(6) without time zone,
    created_at timestamp(6) without time zone NOT NULL,
    data jsonb,
    error character varying,
    failed_at timestamp(6) without time zone,
    last_attempted_at timestamp(6) without time zone,
    full_resync_requested boolean DEFAULT false NOT NULL,
    parent_id uuid,
    pending_at timestamp(6) without time zone,
    status character varying DEFAULT 'pending'::character varying,
    sync_stats text,
    syncable_id uuid NOT NULL,
    syncable_type character varying NOT NULL,
    syncing_at timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL,
    window_end_date date,
    window_start_date date
);


--
-- Name: taggings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.taggings (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    tag_id uuid NOT NULL,
    taggable_id uuid,
    taggable_type character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: tags; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.tags (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    color character varying DEFAULT '#e99537'::character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    name character varying,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: tool_calls; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.tool_calls (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    extra_content jsonb,
    function_arguments jsonb,
    function_name character varying,
    function_result jsonb,
    message_id uuid NOT NULL,
    provider_call_id character varying,
    provider_id character varying NOT NULL,
    type character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: trade_republic_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trade_republic_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_type character varying,
    cash_balance numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    holdings_snapshot_complete boolean DEFAULT false NOT NULL,
    kind character varying DEFAULT 'portfolio'::character varying NOT NULL,
    last_positions_sync timestamp(6) without time zone,
    name character varying,
    provider_cash_account_id character varying,
    raw_positions_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_timeline_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    timeline_backfill_started_at timestamp(6) without time zone,
    timeline_backfilled_at timestamp(6) without time zone,
    trade_republic_account_id character varying,
    trade_republic_item_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: trade_republic_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trade_republic_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    brokerage_account_id character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    device_id uuid DEFAULT gen_random_uuid() NOT NULL,
    family_id uuid NOT NULL,
    name character varying,
    newest_event_id character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    pending_login_state text,
    phone_number character varying,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    session_blob text,
    session_expires_at timestamp(6) without time zone,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    timeline_cursors jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: trades; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trades (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    extra jsonb DEFAULT '{}'::jsonb NOT NULL,
    fee numeric(19,4) DEFAULT 0.0 NOT NULL,
    investment_activity_label character varying,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    lot_source_entry_id uuid,
    price numeric(19,10),
    qty numeric(34,18),
    security_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: trading212_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trading212_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_type character varying,
    cash_balance numeric(19,4),
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    last_orders_sync timestamp(6) without time zone,
    last_positions_sync timestamp(6) without time zone,
    name character varying,
    raw_dividends_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_orders_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_positions_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    raw_transactions_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    trading212_account_id character varying,
    trading212_item_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: trading212_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.trading212_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    api_key character varying,
    api_secret character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    environment character varying DEFAULT 'live'::character varying NOT NULL,
    family_id uuid NOT NULL,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_instruments_payload jsonb DEFAULT '[]'::jsonb NOT NULL,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: transactions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.transactions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    category_id uuid,
    created_at timestamp(6) without time zone NOT NULL,
    external_id character varying,
    extra jsonb DEFAULT '{}'::jsonb NOT NULL,
    investment_activity_label character varying,
    kind character varying DEFAULT 'standard'::character varying NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    merchant_id uuid,
    provider_entry_reference character varying,
    transfer_id uuid,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: transfers; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.transfers (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    amount numeric(19,4) DEFAULT 0.0 NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    inflow_transaction_id uuid NOT NULL,
    notes text,
    outflow_transaction_id uuid NOT NULL,
    status character varying DEFAULT 'pending'::character varying NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    CONSTRAINT check_transfer_amount_non_negative CHECK ((amount >= (0)::numeric))
);


--
-- Name: truelayer_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.truelayer_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_kind character varying DEFAULT 'account'::character varying NOT NULL,
    account_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying,
    current_balance numeric(19,4),
    institution_metadata jsonb,
    name character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    truelayer_item_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: truelayer_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.truelayer_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_token text,
    access_token_expires_at timestamp(6) without time zone,
    client_id character varying,
    client_secret text,
    consent_expires_at timestamp(6) without time zone,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    history_backfilled_at timestamp(6) without time zone,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    last_authorized_at timestamp(6) without time zone,
    name character varying,
    pending_account_setup boolean DEFAULT false,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    reauth_reason character varying,
    refresh_token text,
    scheduled_for_deletion boolean DEFAULT false,
    status character varying DEFAULT 'good'::character varying,
    sync_start_date timestamp(6) without time zone,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: up_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.up_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    account_id character varying,
    account_status character varying,
    account_type character varying,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    ignored boolean DEFAULT false NOT NULL,
    institution_metadata jsonb,
    name character varying NOT NULL,
    ownership_type character varying,
    provider character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    sync_start_date date,
    up_item_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: up_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.up_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    access_token text,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    institution_color character varying,
    institution_domain character varying,
    institution_id character varying,
    institution_name character varying,
    institution_url character varying,
    name character varying,
    pending_account_setup boolean DEFAULT false NOT NULL,
    raw_institution_payload jsonb,
    raw_payload jsonb,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date date,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    active boolean DEFAULT true NOT NULL,
    ai_enabled boolean DEFAULT false NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    default_account_id uuid,
    default_account_order character varying DEFAULT 'name_asc'::character varying,
    default_period character varying DEFAULT 'last_30_days'::character varying NOT NULL,
    email character varying,
    family_id uuid NOT NULL,
    first_name character varying,
    goals text[] DEFAULT '{}'::text[],
    last_login_at timestamp(6) without time zone,
    last_name character varying,
    last_viewed_chat_id uuid,
    locale character varying,
    onboarded_at timestamp(6) without time zone,
    otp_backup_codes character varying[] DEFAULT '{}'::character varying[],
    otp_last_used_at timestamp(6) without time zone,
    otp_required boolean DEFAULT false NOT NULL,
    otp_secret character varying,
    password_digest character varying,
    preferences jsonb DEFAULT '{}'::jsonb NOT NULL,
    role character varying DEFAULT 'member'::character varying NOT NULL,
    rule_prompt_dismissed_at timestamp(6) without time zone,
    rule_prompts_disabled boolean DEFAULT false,
    sessions_count integer DEFAULT 0 NOT NULL,
    set_onboarding_goals_at timestamp(6) without time zone,
    set_onboarding_preferences_at timestamp(6) without time zone,
    show_ai_sidebar boolean DEFAULT true,
    show_sidebar boolean DEFAULT true,
    theme character varying DEFAULT 'system'::character varying,
    ui_layout character varying,
    unconfirmed_email character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    webauthn_id character varying
);


--
-- Name: valuations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.valuations (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    kind character varying DEFAULT 'reconciliation'::character varying NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: vehicles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vehicles (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    locked_attributes jsonb DEFAULT '{}'::jsonb,
    make character varying,
    mileage_unit character varying,
    mileage_value integer,
    model character varying,
    subtype character varying,
    updated_at timestamp(6) without time zone NOT NULL,
    year integer
);


--
-- Name: web_push_subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.web_push_subscriptions (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    auth text NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    endpoint text NOT NULL,
    endpoint_digest character varying NOT NULL,
    last_test_requested_at timestamp(6) without time zone,
    p256dh text NOT NULL,
    session_id uuid NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL
);


--
-- Name: webauthn_credentials; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.webauthn_credentials (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    credential_id character varying NOT NULL,
    last_used_at timestamp(6) without time zone,
    nickname character varying NOT NULL,
    public_key text NOT NULL,
    sign_count bigint DEFAULT 0 NOT NULL,
    transports character varying[] DEFAULT '{}'::character varying[] NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL,
    CONSTRAINT chk_webauthn_credentials_sign_count_non_negative CHECK ((sign_count >= 0))
);


--
-- Name: weekly_cleanup_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.weekly_cleanup_runs (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    period_start date NOT NULL,
    summary jsonb DEFAULT '{}'::jsonb NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL,
    user_id uuid NOT NULL
);


--
-- Name: wise_accounts; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.wise_accounts (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    balance_id character varying NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    currency character varying NOT NULL,
    current_balance numeric(19,4),
    name character varying,
    raw_payload jsonb,
    raw_transactions_payload jsonb,
    reserved_balance numeric(19,4),
    updated_at timestamp(6) without time zone NOT NULL,
    wise_item_id uuid NOT NULL
);


--
-- Name: wise_items; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.wise_items (
    id uuid DEFAULT gen_random_uuid() NOT NULL,
    created_at timestamp(6) without time zone NOT NULL,
    family_id uuid NOT NULL,
    import_all_history boolean DEFAULT false NOT NULL,
    name character varying NOT NULL,
    pending_account_setup boolean DEFAULT false NOT NULL,
    profile_id character varying NOT NULL,
    profile_type character varying NOT NULL,
    raw_payload jsonb,
    sca_private_key text,
    scheduled_for_deletion boolean DEFAULT false NOT NULL,
    status character varying DEFAULT 'good'::character varying NOT NULL,
    sync_start_date timestamp(6) without time zone,
    token text NOT NULL,
    updated_at timestamp(6) without time zone NOT NULL
);


--
-- Name: oauth_access_grants id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_access_grants ALTER COLUMN id SET DEFAULT nextval('public.oauth_access_grants_id_seq'::regclass);


--
-- Name: oauth_access_tokens id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_access_tokens ALTER COLUMN id SET DEFAULT nextval('public.oauth_access_tokens_id_seq'::regclass);


--
-- Name: oauth_applications id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_applications ALTER COLUMN id SET DEFAULT nextval('public.oauth_applications_id_seq'::regclass);


--
-- Name: settings id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.settings ALTER COLUMN id SET DEFAULT nextval('public.settings_id_seq'::regclass);


--
-- Name: account_providers account_providers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_providers
    ADD CONSTRAINT account_providers_pkey PRIMARY KEY (id);


--
-- Name: account_shares account_shares_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_shares
    ADD CONSTRAINT account_shares_pkey PRIMARY KEY (id);


--
-- Name: account_statements account_statements_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_statements
    ADD CONSTRAINT account_statements_pkey PRIMARY KEY (id);


--
-- Name: accounts accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT accounts_pkey PRIMARY KEY (id);


--
-- Name: active_storage_attachments active_storage_attachments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.active_storage_attachments
    ADD CONSTRAINT active_storage_attachments_pkey PRIMARY KEY (id);


--
-- Name: active_storage_blobs active_storage_blobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.active_storage_blobs
    ADD CONSTRAINT active_storage_blobs_pkey PRIMARY KEY (id);


--
-- Name: active_storage_variant_records active_storage_variant_records_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.active_storage_variant_records
    ADD CONSTRAINT active_storage_variant_records_pkey PRIMARY KEY (id);


--
-- Name: addresses addresses_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.addresses
    ADD CONSTRAINT addresses_pkey PRIMARY KEY (id);


--
-- Name: ai_comparisons ai_comparisons_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_comparisons
    ADD CONSTRAINT ai_comparisons_pkey PRIMARY KEY (id);


--
-- Name: ai_generation_run_items ai_generation_run_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_generation_run_items
    ADD CONSTRAINT ai_generation_run_items_pkey PRIMARY KEY (run_id, "position");


--
-- Name: ai_generation_runs ai_generation_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_generation_runs
    ADD CONSTRAINT ai_generation_runs_pkey PRIMARY KEY (id);


--
-- Name: akahu_accounts akahu_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.akahu_accounts
    ADD CONSTRAINT akahu_accounts_pkey PRIMARY KEY (id);


--
-- Name: akahu_items akahu_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.akahu_items
    ADD CONSTRAINT akahu_items_pkey PRIMARY KEY (id);


--
-- Name: api_keys api_keys_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_pkey PRIMARY KEY (id);


--
-- Name: ar_internal_metadata ar_internal_metadata_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ar_internal_metadata
    ADD CONSTRAINT ar_internal_metadata_pkey PRIMARY KEY (key);


--
-- Name: archived_exports archived_exports_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.archived_exports
    ADD CONSTRAINT archived_exports_pkey PRIMARY KEY (id);


--
-- Name: balances balances_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.balances
    ADD CONSTRAINT balances_pkey PRIMARY KEY (id);


--
-- Name: binance_accounts binance_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.binance_accounts
    ADD CONSTRAINT binance_accounts_pkey PRIMARY KEY (id);


--
-- Name: binance_items binance_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.binance_items
    ADD CONSTRAINT binance_items_pkey PRIMARY KEY (id);


--
-- Name: brex_accounts brex_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.brex_accounts
    ADD CONSTRAINT brex_accounts_pkey PRIMARY KEY (id);


--
-- Name: brex_items brex_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.brex_items
    ADD CONSTRAINT brex_items_pkey PRIMARY KEY (id);


--
-- Name: budget_categories budget_categories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budget_categories
    ADD CONSTRAINT budget_categories_pkey PRIMARY KEY (id);


--
-- Name: budget_shares budget_shares_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budget_shares
    ADD CONSTRAINT budget_shares_pkey PRIMARY KEY (id);


--
-- Name: budgets budgets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budgets
    ADD CONSTRAINT budgets_pkey PRIMARY KEY (id);


--
-- Name: categories categories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.categories
    ADD CONSTRAINT categories_pkey PRIMARY KEY (id);


--
-- Name: chats chats_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.chats
    ADD CONSTRAINT chats_pkey PRIMARY KEY (id);


--
-- Name: coinbase_accounts coinbase_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinbase_accounts
    ADD CONSTRAINT coinbase_accounts_pkey PRIMARY KEY (id);


--
-- Name: coinbase_items coinbase_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinbase_items
    ADD CONSTRAINT coinbase_items_pkey PRIMARY KEY (id);


--
-- Name: coinspot_accounts coinspot_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinspot_accounts
    ADD CONSTRAINT coinspot_accounts_pkey PRIMARY KEY (id);


--
-- Name: coinspot_items coinspot_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinspot_items
    ADD CONSTRAINT coinspot_items_pkey PRIMARY KEY (id);


--
-- Name: coinstats_accounts coinstats_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinstats_accounts
    ADD CONSTRAINT coinstats_accounts_pkey PRIMARY KEY (id);


--
-- Name: coinstats_items coinstats_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinstats_items
    ADD CONSTRAINT coinstats_items_pkey PRIMARY KEY (id);


--
-- Name: credit_cards credit_cards_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.credit_cards
    ADD CONSTRAINT credit_cards_pkey PRIMARY KEY (id);


--
-- Name: cryptos cryptos_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cryptos
    ADD CONSTRAINT cryptos_pkey PRIMARY KEY (id);


--
-- Name: data_enrichments data_enrichments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.data_enrichments
    ADD CONSTRAINT data_enrichments_pkey PRIMARY KEY (id);


--
-- Name: debug_log_entries debug_log_entries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.debug_log_entries
    ADD CONSTRAINT debug_log_entries_pkey PRIMARY KEY (id);


--
-- Name: depositories depositories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.depositories
    ADD CONSTRAINT depositories_pkey PRIMARY KEY (id);


--
-- Name: enable_banking_accounts enable_banking_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.enable_banking_accounts
    ADD CONSTRAINT enable_banking_accounts_pkey PRIMARY KEY (id);


--
-- Name: enable_banking_items enable_banking_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.enable_banking_items
    ADD CONSTRAINT enable_banking_items_pkey PRIMARY KEY (id);


--
-- Name: entries entries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.entries
    ADD CONSTRAINT entries_pkey PRIMARY KEY (id);


--
-- Name: eval_datasets eval_datasets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_datasets
    ADD CONSTRAINT eval_datasets_pkey PRIMARY KEY (id);


--
-- Name: eval_results eval_results_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_results
    ADD CONSTRAINT eval_results_pkey PRIMARY KEY (id);


--
-- Name: eval_runs eval_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_runs
    ADD CONSTRAINT eval_runs_pkey PRIMARY KEY (id);


--
-- Name: eval_samples eval_samples_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_samples
    ADD CONSTRAINT eval_samples_pkey PRIMARY KEY (id);


--
-- Name: exchange_rate_pairs exchange_rate_pairs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.exchange_rate_pairs
    ADD CONSTRAINT exchange_rate_pairs_pkey PRIMARY KEY (id);


--
-- Name: exchange_rates exchange_rates_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.exchange_rates
    ADD CONSTRAINT exchange_rates_pkey PRIMARY KEY (id);


--
-- Name: families families_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.families
    ADD CONSTRAINT families_pkey PRIMARY KEY (id);


--
-- Name: family_documents family_documents_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_documents
    ADD CONSTRAINT family_documents_pkey PRIMARY KEY (id);


--
-- Name: family_exports family_exports_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_exports
    ADD CONSTRAINT family_exports_pkey PRIMARY KEY (id);


--
-- Name: family_merchant_associations family_merchant_associations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_merchant_associations
    ADD CONSTRAINT family_merchant_associations_pkey PRIMARY KEY (id);


--
-- Name: financekit_account_lineages financekit_account_lineages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_account_lineages
    ADD CONSTRAINT financekit_account_lineages_pkey PRIMARY KEY (id);


--
-- Name: financekit_accounts financekit_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_accounts
    ADD CONSTRAINT financekit_accounts_pkey PRIMARY KEY (id);


--
-- Name: financekit_balance_observations financekit_balance_observations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_balance_observations
    ADD CONSTRAINT financekit_balance_observations_pkey PRIMARY KEY (id);


--
-- Name: financekit_batches financekit_batches_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_batches
    ADD CONSTRAINT financekit_batches_pkey PRIMARY KEY (id);


--
-- Name: financekit_conflicts financekit_conflicts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_conflicts
    ADD CONSTRAINT financekit_conflicts_pkey PRIMARY KEY (id);


--
-- Name: financekit_items financekit_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_items
    ADD CONSTRAINT financekit_items_pkey PRIMARY KEY (id);


--
-- Name: financekit_transactions financekit_transactions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_transactions
    ADD CONSTRAINT financekit_transactions_pkey PRIMARY KEY (id);


--
-- Name: fio_accounts fio_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.fio_accounts
    ADD CONSTRAINT fio_accounts_pkey PRIMARY KEY (id);


--
-- Name: fio_items fio_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.fio_items
    ADD CONSTRAINT fio_items_pkey PRIMARY KEY (id);


--
-- Name: goal_accounts goal_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_accounts
    ADD CONSTRAINT goal_accounts_pkey PRIMARY KEY (id);


--
-- Name: goal_pledges goal_pledges_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_pledges
    ADD CONSTRAINT goal_pledges_pkey PRIMARY KEY (id);


--
-- Name: goals goals_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goals
    ADD CONSTRAINT goals_pkey PRIMARY KEY (id);


--
-- Name: holding_lot_disposals holding_lot_disposals_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lot_disposals
    ADD CONSTRAINT holding_lot_disposals_pkey PRIMARY KEY (id);


--
-- Name: holding_lots holding_lots_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lots
    ADD CONSTRAINT holding_lots_pkey PRIMARY KEY (id);


--
-- Name: holdings holdings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holdings
    ADD CONSTRAINT holdings_pkey PRIMARY KEY (id);


--
-- Name: ibkr_accounts ibkr_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ibkr_accounts
    ADD CONSTRAINT ibkr_accounts_pkey PRIMARY KEY (id);


--
-- Name: ibkr_items ibkr_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ibkr_items
    ADD CONSTRAINT ibkr_items_pkey PRIMARY KEY (id);


--
-- Name: impersonation_session_logs impersonation_session_logs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.impersonation_session_logs
    ADD CONSTRAINT impersonation_session_logs_pkey PRIMARY KEY (id);


--
-- Name: impersonation_sessions impersonation_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.impersonation_sessions
    ADD CONSTRAINT impersonation_sessions_pkey PRIMARY KEY (id);


--
-- Name: import_mappings import_mappings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_mappings
    ADD CONSTRAINT import_mappings_pkey PRIMARY KEY (id);


--
-- Name: import_rows import_rows_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_rows
    ADD CONSTRAINT import_rows_pkey PRIMARY KEY (id);


--
-- Name: import_sessions import_sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_sessions
    ADD CONSTRAINT import_sessions_pkey PRIMARY KEY (id);


--
-- Name: import_source_mappings import_source_mappings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_source_mappings
    ADD CONSTRAINT import_source_mappings_pkey PRIMARY KEY (id);


--
-- Name: imports imports_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.imports
    ADD CONSTRAINT imports_pkey PRIMARY KEY (id);


--
-- Name: indexa_capital_accounts indexa_capital_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.indexa_capital_accounts
    ADD CONSTRAINT indexa_capital_accounts_pkey PRIMARY KEY (id);


--
-- Name: indexa_capital_items indexa_capital_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.indexa_capital_items
    ADD CONSTRAINT indexa_capital_items_pkey PRIMARY KEY (id);


--
-- Name: insights insights_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.insights
    ADD CONSTRAINT insights_pkey PRIMARY KEY (id);


--
-- Name: investments investments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.investments
    ADD CONSTRAINT investments_pkey PRIMARY KEY (id);


--
-- Name: invitations invitations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitations
    ADD CONSTRAINT invitations_pkey PRIMARY KEY (id);


--
-- Name: invite_codes invite_codes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invite_codes
    ADD CONSTRAINT invite_codes_pkey PRIMARY KEY (id);


--
-- Name: kraken_accounts kraken_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.kraken_accounts
    ADD CONSTRAINT kraken_accounts_pkey PRIMARY KEY (id);


--
-- Name: kraken_items kraken_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.kraken_items
    ADD CONSTRAINT kraken_items_pkey PRIMARY KEY (id);


--
-- Name: llm_usages llm_usages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.llm_usages
    ADD CONSTRAINT llm_usages_pkey PRIMARY KEY (id);


--
-- Name: loans loans_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.loans
    ADD CONSTRAINT loans_pkey PRIMARY KEY (id);


--
-- Name: lunchflow_accounts lunchflow_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lunchflow_accounts
    ADD CONSTRAINT lunchflow_accounts_pkey PRIMARY KEY (id);


--
-- Name: lunchflow_items lunchflow_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lunchflow_items
    ADD CONSTRAINT lunchflow_items_pkey PRIMARY KEY (id);


--
-- Name: merchants merchants_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.merchants
    ADD CONSTRAINT merchants_pkey PRIMARY KEY (id);


--
-- Name: mercury_accounts mercury_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mercury_accounts
    ADD CONSTRAINT mercury_accounts_pkey PRIMARY KEY (id);


--
-- Name: mercury_items mercury_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mercury_items
    ADD CONSTRAINT mercury_items_pkey PRIMARY KEY (id);


--
-- Name: messages messages_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messages
    ADD CONSTRAINT messages_pkey PRIMARY KEY (id);


--
-- Name: mobile_devices mobile_devices_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mobile_devices
    ADD CONSTRAINT mobile_devices_pkey PRIMARY KEY (id);


--
-- Name: monobank_accounts monobank_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.monobank_accounts
    ADD CONSTRAINT monobank_accounts_pkey PRIMARY KEY (id);


--
-- Name: monobank_items monobank_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.monobank_items
    ADD CONSTRAINT monobank_items_pkey PRIMARY KEY (id);


--
-- Name: notification_deliveries notification_deliveries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.notification_deliveries
    ADD CONSTRAINT notification_deliveries_pkey PRIMARY KEY (id);


--
-- Name: oauth_access_grants oauth_access_grants_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_access_grants
    ADD CONSTRAINT oauth_access_grants_pkey PRIMARY KEY (id);


--
-- Name: oauth_access_tokens oauth_access_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_access_tokens
    ADD CONSTRAINT oauth_access_tokens_pkey PRIMARY KEY (id);


--
-- Name: oauth_applications oauth_applications_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_applications
    ADD CONSTRAINT oauth_applications_pkey PRIMARY KEY (id);


--
-- Name: oidc_identities oidc_identities_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oidc_identities
    ADD CONSTRAINT oidc_identities_pkey PRIMARY KEY (id);


--
-- Name: onchain_wallet_accounts onchain_wallet_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.onchain_wallet_accounts
    ADD CONSTRAINT onchain_wallet_accounts_pkey PRIMARY KEY (id);


--
-- Name: onchain_wallet_items onchain_wallet_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.onchain_wallet_items
    ADD CONSTRAINT onchain_wallet_items_pkey PRIMARY KEY (id);


--
-- Name: other_assets other_assets_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.other_assets
    ADD CONSTRAINT other_assets_pkey PRIMARY KEY (id);


--
-- Name: other_liabilities other_liabilities_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.other_liabilities
    ADD CONSTRAINT other_liabilities_pkey PRIMARY KEY (id);


--
-- Name: page_cache_entries page_cache_entries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.page_cache_entries
    ADD CONSTRAINT page_cache_entries_pkey PRIMARY KEY (id);


--
-- Name: plaid_accounts plaid_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plaid_accounts
    ADD CONSTRAINT plaid_accounts_pkey PRIMARY KEY (id);


--
-- Name: plaid_items plaid_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plaid_items
    ADD CONSTRAINT plaid_items_pkey PRIMARY KEY (id);


--
-- Name: properties properties_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.properties
    ADD CONSTRAINT properties_pkey PRIMARY KEY (id);


--
-- Name: provider_request_counts provider_request_counts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.provider_request_counts
    ADD CONSTRAINT provider_request_counts_pkey PRIMARY KEY (id);


--
-- Name: push_deliveries push_deliveries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.push_deliveries
    ADD CONSTRAINT push_deliveries_pkey PRIMARY KEY (id);


--
-- Name: push_subscriptions push_subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.push_subscriptions
    ADD CONSTRAINT push_subscriptions_pkey PRIMARY KEY (id);


--
-- Name: questrade_accounts questrade_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.questrade_accounts
    ADD CONSTRAINT questrade_accounts_pkey PRIMARY KEY (id);


--
-- Name: questrade_items questrade_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.questrade_items
    ADD CONSTRAINT questrade_items_pkey PRIMARY KEY (id);


--
-- Name: recurrence_rules recurrence_rules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurrence_rules
    ADD CONSTRAINT recurrence_rules_pkey PRIMARY KEY (id);


--
-- Name: recurring_allocations recurring_allocations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_allocations
    ADD CONSTRAINT recurring_allocations_pkey PRIMARY KEY (id);


--
-- Name: recurring_match_rejections recurring_match_rejections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_match_rejections
    ADD CONSTRAINT recurring_match_rejections_pkey PRIMARY KEY (id);


--
-- Name: recurring_occurrences recurring_occurrences_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_occurrences
    ADD CONSTRAINT recurring_occurrences_pkey PRIMARY KEY (id);


--
-- Name: recurring_price_changes recurring_price_changes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_price_changes
    ADD CONSTRAINT recurring_price_changes_pkey PRIMARY KEY (id);


--
-- Name: recurring_transaction_suggestions recurring_transaction_suggestions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transaction_suggestions
    ADD CONSTRAINT recurring_transaction_suggestions_pkey PRIMARY KEY (id);


--
-- Name: recurring_transactions recurring_transactions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT recurring_transactions_pkey PRIMARY KEY (id);


--
-- Name: redbark_accounts redbark_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.redbark_accounts
    ADD CONSTRAINT redbark_accounts_pkey PRIMARY KEY (id);


--
-- Name: redbark_items redbark_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.redbark_items
    ADD CONSTRAINT redbark_items_pkey PRIMARY KEY (id);


--
-- Name: rejected_transfers rejected_transfers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rejected_transfers
    ADD CONSTRAINT rejected_transfers_pkey PRIMARY KEY (id);


--
-- Name: retirement_plan_accounts retirement_plan_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plan_accounts
    ADD CONSTRAINT retirement_plan_accounts_pkey PRIMARY KEY (id);


--
-- Name: retirement_plan_streams retirement_plan_streams_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plan_streams
    ADD CONSTRAINT retirement_plan_streams_pkey PRIMARY KEY (id);


--
-- Name: retirement_plans retirement_plans_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plans
    ADD CONSTRAINT retirement_plans_pkey PRIMARY KEY (id);


--
-- Name: rule_actions rule_actions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_actions
    ADD CONSTRAINT rule_actions_pkey PRIMARY KEY (id);


--
-- Name: rule_conditions rule_conditions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_conditions
    ADD CONSTRAINT rule_conditions_pkey PRIMARY KEY (id);


--
-- Name: rule_groups rule_groups_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_groups
    ADD CONSTRAINT rule_groups_pkey PRIMARY KEY (id);


--
-- Name: rule_runs rule_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_runs
    ADD CONSTRAINT rule_runs_pkey PRIMARY KEY (id);


--
-- Name: rules rules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rules
    ADD CONSTRAINT rules_pkey PRIMARY KEY (id);


--
-- Name: schema_migrations schema_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.schema_migrations
    ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);


--
-- Name: securities securities_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.securities
    ADD CONSTRAINT securities_pkey PRIMARY KEY (id);


--
-- Name: security_audit_logs security_audit_logs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_audit_logs
    ADD CONSTRAINT security_audit_logs_pkey PRIMARY KEY (id);


--
-- Name: security_classification_proposals security_classification_proposals_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_classification_proposals
    ADD CONSTRAINT security_classification_proposals_pkey PRIMARY KEY (id);


--
-- Name: security_constituents security_constituents_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_constituents
    ADD CONSTRAINT security_constituents_pkey PRIMARY KEY (id);


--
-- Name: security_prices security_prices_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_prices
    ADD CONSTRAINT security_prices_pkey PRIMARY KEY (id);


--
-- Name: security_splits security_splits_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_splits
    ADD CONSTRAINT security_splits_pkey PRIMARY KEY (id);


--
-- Name: sessions sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (id);


--
-- Name: settings settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.settings
    ADD CONSTRAINT settings_pkey PRIMARY KEY (id);


--
-- Name: sharesight_accounts sharesight_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_accounts
    ADD CONSTRAINT sharesight_accounts_pkey PRIMARY KEY (id);


--
-- Name: sharesight_items sharesight_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_items
    ADD CONSTRAINT sharesight_items_pkey PRIMARY KEY (id);


--
-- Name: simplefin_accounts simplefin_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.simplefin_accounts
    ADD CONSTRAINT simplefin_accounts_pkey PRIMARY KEY (id);


--
-- Name: simplefin_items simplefin_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.simplefin_items
    ADD CONSTRAINT simplefin_items_pkey PRIMARY KEY (id);


--
-- Name: snaptrade_accounts snaptrade_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snaptrade_accounts
    ADD CONSTRAINT snaptrade_accounts_pkey PRIMARY KEY (id);


--
-- Name: snaptrade_items snaptrade_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snaptrade_items
    ADD CONSTRAINT snaptrade_items_pkey PRIMARY KEY (id);


--
-- Name: sophtron_accounts sophtron_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sophtron_accounts
    ADD CONSTRAINT sophtron_accounts_pkey PRIMARY KEY (id);


--
-- Name: sophtron_items sophtron_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sophtron_items
    ADD CONSTRAINT sophtron_items_pkey PRIMARY KEY (id);


--
-- Name: sso_audit_logs sso_audit_logs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_audit_logs
    ADD CONSTRAINT sso_audit_logs_pkey PRIMARY KEY (id);


--
-- Name: sso_identity_blocks sso_identity_blocks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_identity_blocks
    ADD CONSTRAINT sso_identity_blocks_pkey PRIMARY KEY (id);


--
-- Name: sso_providers sso_providers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_providers
    ADD CONSTRAINT sso_providers_pkey PRIMARY KEY (id);


--
-- Name: subscriptions subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subscriptions
    ADD CONSTRAINT subscriptions_pkey PRIMARY KEY (id);


--
-- Name: sync_schedules sync_schedules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sync_schedules
    ADD CONSTRAINT sync_schedules_pkey PRIMARY KEY (id);


--
-- Name: syncs syncs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.syncs
    ADD CONSTRAINT syncs_pkey PRIMARY KEY (id);


--
-- Name: taggings taggings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.taggings
    ADD CONSTRAINT taggings_pkey PRIMARY KEY (id);


--
-- Name: tags tags_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tags
    ADD CONSTRAINT tags_pkey PRIMARY KEY (id);


--
-- Name: tool_calls tool_calls_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tool_calls
    ADD CONSTRAINT tool_calls_pkey PRIMARY KEY (id);


--
-- Name: trade_republic_accounts trade_republic_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trade_republic_accounts
    ADD CONSTRAINT trade_republic_accounts_pkey PRIMARY KEY (id);


--
-- Name: trade_republic_items trade_republic_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trade_republic_items
    ADD CONSTRAINT trade_republic_items_pkey PRIMARY KEY (id);


--
-- Name: trades trades_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trades
    ADD CONSTRAINT trades_pkey PRIMARY KEY (id);


--
-- Name: trading212_accounts trading212_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trading212_accounts
    ADD CONSTRAINT trading212_accounts_pkey PRIMARY KEY (id);


--
-- Name: trading212_items trading212_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trading212_items
    ADD CONSTRAINT trading212_items_pkey PRIMARY KEY (id);


--
-- Name: transactions transactions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transactions
    ADD CONSTRAINT transactions_pkey PRIMARY KEY (id);


--
-- Name: transfers transfers_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transfers
    ADD CONSTRAINT transfers_pkey PRIMARY KEY (id);


--
-- Name: truelayer_accounts truelayer_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.truelayer_accounts
    ADD CONSTRAINT truelayer_accounts_pkey PRIMARY KEY (id);


--
-- Name: truelayer_items truelayer_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.truelayer_items
    ADD CONSTRAINT truelayer_items_pkey PRIMARY KEY (id);


--
-- Name: up_accounts up_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.up_accounts
    ADD CONSTRAINT up_accounts_pkey PRIMARY KEY (id);


--
-- Name: up_items up_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.up_items
    ADD CONSTRAINT up_items_pkey PRIMARY KEY (id);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


--
-- Name: valuations valuations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.valuations
    ADD CONSTRAINT valuations_pkey PRIMARY KEY (id);


--
-- Name: vehicles vehicles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vehicles
    ADD CONSTRAINT vehicles_pkey PRIMARY KEY (id);


--
-- Name: web_push_subscriptions web_push_subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.web_push_subscriptions
    ADD CONSTRAINT web_push_subscriptions_pkey PRIMARY KEY (id);


--
-- Name: webauthn_credentials webauthn_credentials_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webauthn_credentials
    ADD CONSTRAINT webauthn_credentials_pkey PRIMARY KEY (id);


--
-- Name: weekly_cleanup_runs weekly_cleanup_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.weekly_cleanup_runs
    ADD CONSTRAINT weekly_cleanup_runs_pkey PRIMARY KEY (id);


--
-- Name: wise_accounts wise_accounts_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.wise_accounts
    ADD CONSTRAINT wise_accounts_pkey PRIMARY KEY (id);


--
-- Name: wise_items wise_items_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.wise_items
    ADD CONSTRAINT wise_items_pkey PRIMARY KEY (id);


--
-- Name: financekit_balance_observation_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_balance_observation_identity ON public.financekit_balance_observations USING btree (financekit_account_lineage_id, source_id, kind, observed_at);


--
-- Name: financekit_batch_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_batch_identity ON public.financekit_batches USING btree (financekit_item_id, generation, batch_id);


--
-- Name: financekit_conflicts_open_observation; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_conflicts_open_observation ON public.financekit_conflicts USING btree (financekit_account_lineage_id, details) WHERE (((status)::text = 'open'::text) AND ((kind)::text = 'balance_observation_conflict'::text));


--
-- Name: financekit_conflicts_status_created; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX financekit_conflicts_status_created ON public.financekit_conflicts USING btree (financekit_item_id, status, created_at);


--
-- Name: financekit_item_lineage_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_item_lineage_identity ON public.financekit_accounts USING btree (financekit_item_id, financekit_account_lineage_id);


--
-- Name: financekit_items_pending_purge; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX financekit_items_pending_purge ON public.financekit_items USING btree (purge_requested_at) WHERE (purge_completed_at IS NULL);


--
-- Name: financekit_lineage_canonical_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_lineage_canonical_account ON public.financekit_account_lineages USING btree (family_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: financekit_stream_sequence; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_stream_sequence ON public.financekit_batches USING btree (financekit_item_id, generation, stream_id, sequence);


--
-- Name: financekit_transaction_lineage_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX financekit_transaction_lineage_identity ON public.financekit_transactions USING btree (financekit_account_lineage_id, source_id);


--
-- Name: idx_classification_proposals_on_family_and_security; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_classification_proposals_on_family_and_security ON public.security_classification_proposals USING btree (family_id, security_id);


--
-- Name: idx_holdings_on_account_id_external_id_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_holdings_on_account_id_external_id_unique ON public.holdings USING btree (account_id, external_id) WHERE (external_id IS NOT NULL);


--
-- Name: idx_import_sessions_on_family_client_session; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_import_sessions_on_family_client_session ON public.import_sessions USING btree (family_id, client_session_id) WHERE (client_session_id IS NOT NULL);


--
-- Name: idx_import_sessions_on_id_family; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_import_sessions_on_id_family ON public.import_sessions USING btree (id, family_id);


--
-- Name: idx_import_source_mappings_on_family_source; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_import_source_mappings_on_family_source ON public.import_source_mappings USING btree (family_id, source_type, source_id);


--
-- Name: idx_import_source_mappings_on_target; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_import_source_mappings_on_target ON public.import_source_mappings USING btree (target_type, target_id);


--
-- Name: idx_imports_on_session_client_chunk; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_imports_on_session_client_chunk ON public.imports USING btree (import_session_id, client_chunk_id) WHERE ((import_session_id IS NOT NULL) AND (client_chunk_id IS NOT NULL));


--
-- Name: idx_imports_on_session_sequence; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_imports_on_session_sequence ON public.imports USING btree (import_session_id, sequence) WHERE ((import_session_id IS NOT NULL) AND (sequence IS NOT NULL));


--
-- Name: idx_imports_source_import_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_imports_source_import_unique ON public.imports USING btree (source_import_id) WHERE (source_import_id IS NOT NULL);


--
-- Name: idx_on_account_id_security_id_date_currency_5323e39f8b; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_account_id_security_id_date_currency_5323e39f8b ON public.holdings USING btree (account_id, security_id, date, currency);


--
-- Name: idx_on_enrichable_id_enrichable_type_source_attribu_5be5f63e08; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_enrichable_id_enrichable_type_source_attribu_5be5f63e08 ON public.data_enrichments USING btree (enrichable_id, enrichable_type, source, attribute_name);


--
-- Name: idx_on_family_id_created_at_6dd3058987; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_on_family_id_created_at_6dd3058987 ON public.recurring_transaction_suggestions USING btree (family_id, created_at);


--
-- Name: idx_on_family_id_merchant_id_23e883e08f; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_family_id_merchant_id_23e883e08f ON public.family_merchant_associations USING btree (family_id, merchant_id);


--
-- Name: idx_on_indexa_capital_authorization_id_58db208d52; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_on_indexa_capital_authorization_id_58db208d52 ON public.indexa_capital_accounts USING btree (indexa_capital_authorization_id);


--
-- Name: idx_on_inflow_transaction_id_outflow_transaction_id_412f8e7e26; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_inflow_transaction_id_outflow_transaction_id_412f8e7e26 ON public.rejected_transfers USING btree (inflow_transaction_id, outflow_transaction_id);


--
-- Name: idx_on_inflow_transaction_id_outflow_transaction_id_8cd07a28bd; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_inflow_transaction_id_outflow_transaction_id_8cd07a28bd ON public.transfers USING btree (inflow_transaction_id, outflow_transaction_id);


--
-- Name: idx_on_questrade_item_id_questrade_account_id_c3e6274342; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_questrade_item_id_questrade_account_id_c3e6274342 ON public.questrade_accounts USING btree (questrade_item_id, questrade_account_id);


--
-- Name: idx_on_recurring_transaction_id_508da50dc8; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_on_recurring_transaction_id_508da50dc8 ON public.recurring_transaction_suggestions USING btree (recurring_transaction_id);


--
-- Name: idx_on_recurring_transaction_id_position_62f0900d95; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_recurring_transaction_id_position_62f0900d95 ON public.recurrence_rules USING btree (recurring_transaction_id, "position");


--
-- Name: idx_on_trade_republic_item_id_kind_3b60cc72fb; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_on_trade_republic_item_id_kind_3b60cc72fb ON public.trade_republic_accounts USING btree (trade_republic_item_id, kind);


--
-- Name: idx_recurring_allocations_entry_once; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_allocations_entry_once ON public.recurring_allocations USING btree (recurring_occurrence_id, entry_id) WHERE (entry_id IS NOT NULL);


--
-- Name: idx_recurring_match_rejections_pair; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_match_rejections_pair ON public.recurring_match_rejections USING btree (recurring_transaction_id, entry_id);


--
-- Name: idx_recurring_occurrences_id_currency; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_occurrences_id_currency ON public.recurring_occurrences USING btree (id, currency);


--
-- Name: idx_recurring_occurrences_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_occurrences_identity ON public.recurring_occurrences USING btree (recurring_transaction_id, original_due_on);


--
-- Name: idx_recurring_price_changes_identity; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_price_changes_identity ON public.recurring_price_changes USING btree (recurring_transaction_id, effective_on);


--
-- Name: idx_recurring_suggestions_pending_configure; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_suggestions_pending_configure ON public.recurring_transaction_suggestions USING btree (family_id, user_id, recurring_transaction_id) WHERE (((status)::text = 'pending'::text) AND ((mode)::text = 'configure'::text));


--
-- Name: idx_recurring_suggestions_pending_fill; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_suggestions_pending_fill ON public.recurring_transaction_suggestions USING btree (family_id, user_id, entry_id, income) WHERE (((status)::text = 'pending'::text) AND ((mode)::text = 'fill'::text));


--
-- Name: idx_recurring_txns_acct_merchant; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_txns_acct_merchant ON public.recurring_transactions USING btree (family_id, account_id, merchant_id, amount, currency, dedup_scope) WHERE ((merchant_id IS NOT NULL) AND (destination_account_id IS NULL));


--
-- Name: idx_recurring_txns_acct_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_txns_acct_name ON public.recurring_transactions USING btree (family_id, account_id, name, amount, currency, dedup_scope) WHERE ((name IS NOT NULL) AND (merchant_id IS NULL) AND (destination_account_id IS NULL));


--
-- Name: idx_recurring_txns_pair_merchant; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_txns_pair_merchant ON public.recurring_transactions USING btree (family_id, account_id, destination_account_id, merchant_id, amount, currency, dedup_scope) WHERE ((destination_account_id IS NOT NULL) AND (merchant_id IS NOT NULL));


--
-- Name: idx_recurring_txns_pair_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_recurring_txns_pair_name ON public.recurring_transactions USING btree (family_id, account_id, destination_account_id, name, amount, currency, dedup_scope) WHERE ((destination_account_id IS NOT NULL) AND (name IS NOT NULL) AND (merchant_id IS NULL));


--
-- Name: idx_retirement_plan_accounts_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_retirement_plan_accounts_unique ON public.retirement_plan_accounts USING btree (retirement_plan_id, account_id);


--
-- Name: idx_unique_sfa_per_item_and_upstream; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_unique_sfa_per_item_and_upstream ON public.simplefin_accounts USING btree (simplefin_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: idx_unique_sophtron_accounts_per_item; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_unique_sophtron_accounts_per_item ON public.sophtron_accounts USING btree (sophtron_item_id, account_id);


--
-- Name: idx_weekly_cleanup_runs_dedup; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_weekly_cleanup_runs_dedup ON public.weekly_cleanup_runs USING btree (family_id, user_id, period_start);


--
-- Name: index_account_balances_on_account_id_date_currency_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_account_balances_on_account_id_date_currency_unique ON public.balances USING btree (account_id, date, currency);


--
-- Name: index_account_providers_on_account_and_provider_type; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_account_providers_on_account_and_provider_type ON public.account_providers USING btree (account_id, provider_type);


--
-- Name: index_account_providers_on_provider_type_and_provider_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_account_providers_on_provider_type_and_provider_id ON public.account_providers USING btree (provider_type, provider_id);


--
-- Name: index_account_shares_on_account_id_and_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_account_shares_on_account_id_and_user_id ON public.account_shares USING btree (account_id, user_id);


--
-- Name: index_account_shares_on_user_id_and_include_in_finances; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_account_shares_on_user_id_and_include_in_finances ON public.account_shares USING btree (user_id, include_in_finances);


--
-- Name: index_account_statements_on_account_period; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_account_statements_on_account_period ON public.account_statements USING btree (account_id, period_start_on, period_end_on);


--
-- Name: index_account_statements_on_family_checksum; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_account_statements_on_family_checksum ON public.account_statements USING btree (family_id, checksum);


--
-- Name: index_account_statements_on_family_content_sha256; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_account_statements_on_family_content_sha256 ON public.account_statements USING btree (family_id, content_sha256) WHERE (content_sha256 IS NOT NULL);


--
-- Name: index_account_statements_on_family_review_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_account_statements_on_family_review_status ON public.account_statements USING btree (family_id, review_status);


--
-- Name: index_account_statements_on_suggested_account_review; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_account_statements_on_suggested_account_review ON public.account_statements USING btree (suggested_account_id, review_status);


--
-- Name: index_account_statements_on_uploader_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_account_statements_on_uploader_id ON public.account_statements USING btree (uploader_id);


--
-- Name: index_accounts_on_accountable_id_and_accountable_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_accountable_id_and_accountable_type ON public.accounts USING btree (accountable_id, accountable_type);


--
-- Name: index_accounts_on_accountable_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_accountable_type ON public.accounts USING btree (accountable_type);


--
-- Name: index_accounts_on_currency; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_currency ON public.accounts USING btree (currency);


--
-- Name: index_accounts_on_family_id_and_accountable_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_family_id_and_accountable_type ON public.accounts USING btree (family_id, accountable_type);


--
-- Name: index_accounts_on_family_id_and_exclude_from_reports; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_family_id_and_exclude_from_reports ON public.accounts USING btree (family_id, exclude_from_reports);


--
-- Name: index_accounts_on_family_id_and_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_family_id_and_id ON public.accounts USING btree (family_id, id);


--
-- Name: index_accounts_on_family_id_status_accountable_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_family_id_status_accountable_type ON public.accounts USING btree (family_id, status, accountable_type);


--
-- Name: index_accounts_on_import_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_import_id ON public.accounts USING btree (import_id);


--
-- Name: index_accounts_on_owner_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_owner_id ON public.accounts USING btree (owner_id);


--
-- Name: index_accounts_on_plaid_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_plaid_account_id ON public.accounts USING btree (plaid_account_id);


--
-- Name: index_accounts_on_simplefin_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_simplefin_account_id ON public.accounts USING btree (simplefin_account_id);


--
-- Name: index_accounts_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_accounts_on_status ON public.accounts USING btree (status);


--
-- Name: index_active_storage_attachments_on_blob_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_active_storage_attachments_on_blob_id ON public.active_storage_attachments USING btree (blob_id);


--
-- Name: index_active_storage_attachments_uniqueness; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_active_storage_attachments_uniqueness ON public.active_storage_attachments USING btree (record_type, record_id, name, blob_id);


--
-- Name: index_active_storage_blobs_on_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_active_storage_blobs_on_key ON public.active_storage_blobs USING btree (key);


--
-- Name: index_active_storage_variant_records_uniqueness; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_active_storage_variant_records_uniqueness ON public.active_storage_variant_records USING btree (blob_id, variation_digest);


--
-- Name: index_addresses_on_addressable; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_addresses_on_addressable ON public.addresses USING btree (addressable_type, addressable_id);


--
-- Name: index_ai_comparisons_on_family_feature_agreement; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ai_comparisons_on_family_feature_agreement ON public.ai_comparisons USING btree (family_id, feature, agreed, created_at);


--
-- Name: index_ai_comparisons_on_subject_type_and_subject_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ai_comparisons_on_subject_type_and_subject_id ON public.ai_comparisons USING btree (subject_type, subject_id);


--
-- Name: index_ai_generation_runs_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ai_generation_runs_on_family_id ON public.ai_generation_runs USING btree (family_id);


--
-- Name: index_ai_generation_runs_on_updated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ai_generation_runs_on_updated_at ON public.ai_generation_runs USING btree (updated_at);


--
-- Name: index_akahu_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_akahu_accounts_on_account_id ON public.akahu_accounts USING btree (account_id);


--
-- Name: index_akahu_accounts_on_akahu_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_akahu_accounts_on_akahu_item_id ON public.akahu_accounts USING btree (akahu_item_id);


--
-- Name: index_akahu_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_akahu_accounts_on_item_and_account_id ON public.akahu_accounts USING btree (akahu_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: index_akahu_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_akahu_items_on_family_id ON public.akahu_items USING btree (family_id);


--
-- Name: index_akahu_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_akahu_items_on_status ON public.akahu_items USING btree (status);


--
-- Name: index_api_keys_on_display_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_api_keys_on_display_key ON public.api_keys USING btree (display_key);


--
-- Name: index_api_keys_on_revoked_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_api_keys_on_revoked_at ON public.api_keys USING btree (revoked_at);


--
-- Name: index_api_keys_on_user_id_and_source; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_api_keys_on_user_id_and_source ON public.api_keys USING btree (user_id, source);


--
-- Name: index_archived_exports_on_download_token_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_archived_exports_on_download_token_digest ON public.archived_exports USING btree (download_token_digest);


--
-- Name: index_archived_exports_on_expires_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_archived_exports_on_expires_at ON public.archived_exports USING btree (expires_at);


--
-- Name: index_balances_on_account_id_and_date; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_balances_on_account_id_and_date ON public.balances USING btree (account_id, date DESC);


--
-- Name: index_binance_accounts_on_account_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_binance_accounts_on_account_type ON public.binance_accounts USING btree (account_type);


--
-- Name: index_binance_accounts_on_item_and_type; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_binance_accounts_on_item_and_type ON public.binance_accounts USING btree (binance_item_id, account_type);


--
-- Name: index_binance_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_binance_items_on_family_id ON public.binance_items USING btree (family_id);


--
-- Name: index_binance_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_binance_items_on_status ON public.binance_items USING btree (status);


--
-- Name: index_brex_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_brex_accounts_on_item_and_account_id ON public.brex_accounts USING btree (brex_item_id, account_id);


--
-- Name: index_brex_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_brex_items_on_family_id ON public.brex_items USING btree (family_id);


--
-- Name: index_brex_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_brex_items_on_status ON public.brex_items USING btree (status);


--
-- Name: index_budget_categories_on_budget_id_and_category_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_budget_categories_on_budget_id_and_category_id ON public.budget_categories USING btree (budget_id, category_id);


--
-- Name: index_budget_categories_on_category_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_budget_categories_on_category_id ON public.budget_categories USING btree (category_id);


--
-- Name: index_budget_shares_on_owner_id_and_viewer_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_budget_shares_on_owner_id_and_viewer_id ON public.budget_shares USING btree (owner_id, viewer_id);


--
-- Name: index_budget_shares_on_viewer_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_budget_shares_on_viewer_id ON public.budget_shares USING btree (viewer_id);


--
-- Name: index_budgets_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_budgets_on_family_id ON public.budgets USING btree (family_id);


--
-- Name: index_budgets_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_budgets_on_user_id ON public.budgets USING btree (user_id);


--
-- Name: index_budgets_personal_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_budgets_personal_unique ON public.budgets USING btree (family_id, start_date, end_date, user_id) WHERE (user_id IS NOT NULL);


--
-- Name: index_budgets_shared_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_budgets_shared_unique ON public.budgets USING btree (family_id, start_date, end_date) WHERE (user_id IS NULL);


--
-- Name: index_categories_on_family_id_and_last_used_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_categories_on_family_id_and_last_used_at ON public.categories USING btree (family_id, last_used_at);


--
-- Name: index_categories_on_family_id_and_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_categories_on_family_id_and_name ON public.categories USING btree (family_id, name);


--
-- Name: index_chats_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_chats_on_user_id ON public.chats USING btree (user_id);


--
-- Name: index_coinbase_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinbase_accounts_on_account_id ON public.coinbase_accounts USING btree (account_id);


--
-- Name: index_coinbase_accounts_on_coinbase_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinbase_accounts_on_coinbase_item_id ON public.coinbase_accounts USING btree (coinbase_item_id);


--
-- Name: index_coinbase_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_coinbase_accounts_on_item_and_account_id ON public.coinbase_accounts USING btree (coinbase_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: index_coinbase_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinbase_items_on_family_id ON public.coinbase_items USING btree (family_id);


--
-- Name: index_coinbase_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinbase_items_on_status ON public.coinbase_items USING btree (status);


--
-- Name: index_coinspot_accounts_on_account_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinspot_accounts_on_account_type ON public.coinspot_accounts USING btree (account_type);


--
-- Name: index_coinspot_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_coinspot_accounts_on_item_and_account_id ON public.coinspot_accounts USING btree (coinspot_item_id, account_id);


--
-- Name: index_coinspot_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinspot_items_on_family_id ON public.coinspot_items USING btree (family_id);


--
-- Name: index_coinspot_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinspot_items_on_status ON public.coinspot_items USING btree (status);


--
-- Name: index_coinstats_accounts_on_item_account_and_wallet; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_coinstats_accounts_on_item_account_and_wallet ON public.coinstats_accounts USING btree (coinstats_item_id, account_id, wallet_address);


--
-- Name: index_coinstats_items_on_exchange_connection_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinstats_items_on_exchange_connection_id ON public.coinstats_items USING btree (exchange_connection_id);


--
-- Name: index_coinstats_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinstats_items_on_family_id ON public.coinstats_items USING btree (family_id);


--
-- Name: index_coinstats_items_on_family_id_and_exchange_portfolio_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_coinstats_items_on_family_id_and_exchange_portfolio_id ON public.coinstats_items USING btree (family_id, exchange_portfolio_id) WHERE (exchange_portfolio_id IS NOT NULL);


--
-- Name: index_coinstats_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_coinstats_items_on_status ON public.coinstats_items USING btree (status);


--
-- Name: index_data_enrichments_on_enrichable; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_data_enrichments_on_enrichable ON public.data_enrichments USING btree (enrichable_type, enrichable_id);


--
-- Name: index_debug_log_entries_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_account_id ON public.debug_log_entries USING btree (account_id);


--
-- Name: index_debug_log_entries_on_account_provider_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_account_provider_id ON public.debug_log_entries USING btree (account_provider_id);


--
-- Name: index_debug_log_entries_on_category_and_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_category_and_created_at ON public.debug_log_entries USING btree (category, created_at);


--
-- Name: index_debug_log_entries_on_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_created_at ON public.debug_log_entries USING btree (created_at);


--
-- Name: index_debug_log_entries_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_family_id ON public.debug_log_entries USING btree (family_id);


--
-- Name: index_debug_log_entries_on_level; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_level ON public.debug_log_entries USING btree (level);


--
-- Name: index_debug_log_entries_on_provider_key_and_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_provider_key_and_created_at ON public.debug_log_entries USING btree (provider_key, created_at);


--
-- Name: index_debug_log_entries_on_source; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_source ON public.debug_log_entries USING btree (source);


--
-- Name: index_debug_log_entries_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_debug_log_entries_on_user_id ON public.debug_log_entries USING btree (user_id);


--
-- Name: index_enable_banking_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_accounts_on_account_id ON public.enable_banking_accounts USING btree (account_id);


--
-- Name: index_enable_banking_accounts_on_enable_banking_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_accounts_on_enable_banking_item_id ON public.enable_banking_accounts USING btree (enable_banking_item_id);


--
-- Name: index_enable_banking_accounts_on_identification_hashes; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_accounts_on_identification_hashes ON public.enable_banking_accounts USING gin (identification_hashes);


--
-- Name: index_enable_banking_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_items_on_family_id ON public.enable_banking_items USING btree (family_id);


--
-- Name: index_enable_banking_items_on_requested_consent_for_stale_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_items_on_requested_consent_for_stale_ip ON public.enable_banking_items USING btree (requested_consent_valid_until) WHERE ((last_psu_ip IS NOT NULL) AND (session_expires_at IS NULL));


--
-- Name: index_enable_banking_items_on_session_expires_at_for_stale_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_items_on_session_expires_at_for_stale_ip ON public.enable_banking_items USING btree (session_expires_at) WHERE (last_psu_ip IS NOT NULL);


--
-- Name: index_enable_banking_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_items_on_status ON public.enable_banking_items USING btree (status);


--
-- Name: index_enable_banking_items_on_updated_at_for_stale_ip; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_enable_banking_items_on_updated_at_for_stale_ip ON public.enable_banking_items USING btree (updated_at) WHERE ((last_psu_ip IS NOT NULL) AND (session_expires_at IS NULL));


--
-- Name: index_entries_on_account_and_idempotency_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_entries_on_account_and_idempotency_key ON public.entries USING btree (account_id, idempotency_key) WHERE (idempotency_key IS NOT NULL);


--
-- Name: index_entries_on_account_and_reconciled_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_account_and_reconciled_at ON public.entries USING btree (account_id, reconciled_at) WHERE (reconciled_at IS NOT NULL);


--
-- Name: index_entries_on_account_id_and_date; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_account_id_and_date ON public.entries USING btree (account_id, date);


--
-- Name: index_entries_on_account_id_and_reconciled_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_account_id_and_reconciled_status ON public.entries USING btree (account_id, reconciled_status);


--
-- Name: index_entries_on_account_source_and_external_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_entries_on_account_source_and_external_id ON public.entries USING btree (account_id, source, external_id) WHERE ((external_id IS NOT NULL) AND (source IS NOT NULL));


--
-- Name: index_entries_on_date; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_date ON public.entries USING btree (date);


--
-- Name: index_entries_on_entryable_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_entryable_type ON public.entries USING btree (entryable_type);


--
-- Name: index_entries_on_entryable_type_and_entryable_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_entryable_type_and_entryable_id ON public.entries USING btree (entryable_type, entryable_id);


--
-- Name: index_entries_on_import_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_import_id ON public.entries USING btree (import_id);


--
-- Name: index_entries_on_import_locked_true; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_import_locked_true ON public.entries USING btree (import_locked) WHERE (import_locked = true);


--
-- Name: index_entries_on_investment_totals_lookup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_investment_totals_lookup ON public.entries USING btree (account_id, date, entryable_id) WHERE (((entryable_type)::text = 'Trade'::text) AND (excluded = false));


--
-- Name: index_entries_on_lower_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_lower_name ON public.entries USING btree (lower((name)::text));


--
-- Name: index_entries_on_parent_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_parent_entry_id ON public.entries USING btree (parent_entry_id);


--
-- Name: index_entries_on_reconciled_by_statement; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_reconciled_by_statement ON public.entries USING btree (reconciled_by_statement_id) WHERE (reconciled_by_statement_id IS NOT NULL);


--
-- Name: index_entries_on_transfer_match_lookup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_transfer_match_lookup ON public.entries USING btree (currency, amount, date, account_id) WHERE (((entryable_type)::text = 'Transaction'::text) AND (excluded = false));


--
-- Name: index_entries_on_user_modified_true; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_entries_on_user_modified_true ON public.entries USING btree (user_modified) WHERE (user_modified = true);


--
-- Name: index_eval_datasets_on_eval_type_and_active; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_datasets_on_eval_type_and_active ON public.eval_datasets USING btree (eval_type, active);


--
-- Name: index_eval_datasets_on_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_eval_datasets_on_name ON public.eval_datasets USING btree (name);


--
-- Name: index_eval_results_on_eval_run_id_and_correct; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_results_on_eval_run_id_and_correct ON public.eval_results USING btree (eval_run_id, correct);


--
-- Name: index_eval_results_on_eval_sample_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_results_on_eval_sample_id ON public.eval_results USING btree (eval_sample_id);


--
-- Name: index_eval_runs_on_eval_dataset_id_and_model; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_runs_on_eval_dataset_id_and_model ON public.eval_runs USING btree (eval_dataset_id, model);


--
-- Name: index_eval_runs_on_provider_and_model; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_runs_on_provider_and_model ON public.eval_runs USING btree (provider, model);


--
-- Name: index_eval_runs_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_runs_on_status ON public.eval_runs USING btree (status);


--
-- Name: index_eval_samples_on_eval_dataset_id_and_difficulty; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_samples_on_eval_dataset_id_and_difficulty ON public.eval_samples USING btree (eval_dataset_id, difficulty);


--
-- Name: index_eval_samples_on_tags; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_eval_samples_on_tags ON public.eval_samples USING gin (tags);


--
-- Name: index_exchange_rate_pairs_on_pair_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_exchange_rate_pairs_on_pair_unique ON public.exchange_rate_pairs USING btree (from_currency, to_currency);


--
-- Name: index_exchange_rates_on_base_converted_date_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_exchange_rates_on_base_converted_date_unique ON public.exchange_rates USING btree (from_currency, to_currency, date);


--
-- Name: index_exchange_rates_on_to_currency_and_updated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_exchange_rates_on_to_currency_and_updated_at ON public.exchange_rates USING btree (to_currency, updated_at);


--
-- Name: index_exchange_rates_on_updated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_exchange_rates_on_updated_at ON public.exchange_rates USING btree (updated_at);


--
-- Name: index_families_on_bills_feed_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_families_on_bills_feed_token ON public.families USING btree (bills_feed_token);


--
-- Name: index_family_documents_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_documents_on_account_id ON public.family_documents USING btree (account_id);


--
-- Name: index_family_documents_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_documents_on_family_id ON public.family_documents USING btree (family_id);


--
-- Name: index_family_documents_on_provider_file_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_documents_on_provider_file_id ON public.family_documents USING btree (provider_file_id);


--
-- Name: index_family_documents_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_documents_on_status ON public.family_documents USING btree (status);


--
-- Name: index_family_documents_on_uploader_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_documents_on_uploader_id ON public.family_documents USING btree (uploader_id);


--
-- Name: index_family_exports_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_exports_on_family_id ON public.family_exports USING btree (family_id);


--
-- Name: index_family_merchant_associations_on_merchant_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_family_merchant_associations_on_merchant_id ON public.family_merchant_associations USING btree (merchant_id);


--
-- Name: index_financekit_account_lineages_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_account_lineages_on_account_id ON public.financekit_account_lineages USING btree (account_id);


--
-- Name: index_financekit_account_lineages_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_account_lineages_on_family_id ON public.financekit_account_lineages USING btree (family_id);


--
-- Name: index_financekit_accounts_on_financekit_item_id_and_source_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_financekit_accounts_on_financekit_item_id_and_source_id ON public.financekit_accounts USING btree (financekit_item_id, source_id);


--
-- Name: index_financekit_accounts_on_lineage_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_accounts_on_lineage_id ON public.financekit_accounts USING btree (financekit_account_lineage_id);


--
-- Name: index_financekit_balance_observations_on_financekit_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_balance_observations_on_financekit_account_id ON public.financekit_balance_observations USING btree (financekit_account_id);


--
-- Name: index_financekit_batches_on_status_and_retry_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_batches_on_status_and_retry_at ON public.financekit_batches USING btree (status, retry_at);


--
-- Name: index_financekit_batches_on_sync_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_batches_on_sync_id ON public.financekit_batches USING btree (sync_id);


--
-- Name: index_financekit_conflicts_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_conflicts_on_family_id ON public.financekit_conflicts USING btree (family_id);


--
-- Name: index_financekit_conflicts_on_financekit_transaction_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_conflicts_on_financekit_transaction_id ON public.financekit_conflicts USING btree (financekit_transaction_id);


--
-- Name: index_financekit_conflicts_on_lineage_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_conflicts_on_lineage_id ON public.financekit_conflicts USING btree (financekit_account_lineage_id);


--
-- Name: index_financekit_conflicts_on_resolved_by_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_conflicts_on_resolved_by_id ON public.financekit_conflicts USING btree (resolved_by_id);


--
-- Name: index_financekit_items_on_family_id_and_enrollment_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_financekit_items_on_family_id_and_enrollment_id ON public.financekit_items USING btree (family_id, enrollment_id);


--
-- Name: index_financekit_items_on_publisher_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_financekit_items_on_publisher_id ON public.financekit_items USING btree (publisher_id);


--
-- Name: index_financekit_items_on_replaces_financekit_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_items_on_replaces_financekit_item_id ON public.financekit_items USING btree (replaces_financekit_item_id);


--
-- Name: index_financekit_items_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_items_on_user_id ON public.financekit_items USING btree (user_id);


--
-- Name: index_financekit_transactions_on_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_transactions_on_entry_id ON public.financekit_transactions USING btree (entry_id);


--
-- Name: index_financekit_transactions_on_financekit_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_financekit_transactions_on_financekit_account_id ON public.financekit_transactions USING btree (financekit_account_id);


--
-- Name: index_fio_accounts_on_fio_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_fio_accounts_on_fio_item_id ON public.fio_accounts USING btree (fio_item_id);


--
-- Name: index_fio_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_fio_accounts_on_item_and_account_id ON public.fio_accounts USING btree (fio_item_id, fio_account_id) WHERE (fio_account_id IS NOT NULL);


--
-- Name: index_fio_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_fio_items_on_family_id ON public.fio_items USING btree (family_id);


--
-- Name: index_fio_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_fio_items_on_status ON public.fio_items USING btree (status);


--
-- Name: index_goal_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_goal_accounts_on_account_id ON public.goal_accounts USING btree (account_id);


--
-- Name: index_goal_pledges_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_goal_pledges_on_account_id ON public.goal_pledges USING btree (account_id);


--
-- Name: index_goal_pledges_on_goal_id_and_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_goal_pledges_on_goal_id_and_status ON public.goal_pledges USING btree (goal_id, status);


--
-- Name: index_goal_pledges_on_matched_transaction_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_goal_pledges_on_matched_transaction_id ON public.goal_pledges USING btree (matched_transaction_id) WHERE (matched_transaction_id IS NOT NULL);


--
-- Name: index_goal_pledges_open_by_expiry; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_goal_pledges_open_by_expiry ON public.goal_pledges USING btree (status, expires_at) WHERE (status = 'open'::public.goal_pledge_status);


--
-- Name: index_goals_on_family_id_and_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_goals_on_family_id_and_state ON public.goals USING btree (family_id, state);


--
-- Name: index_holding_lot_disposals_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holding_lot_disposals_on_account_id ON public.holding_lot_disposals USING btree (account_id);


--
-- Name: index_holding_lot_disposals_on_lot_source_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holding_lot_disposals_on_lot_source_entry_id ON public.holding_lot_disposals USING btree (lot_source_entry_id);


--
-- Name: index_holding_lot_disposals_on_sale_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holding_lot_disposals_on_sale_entry_id ON public.holding_lot_disposals USING btree (sale_entry_id);


--
-- Name: index_holding_lots_on_account_id_and_source_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_holding_lots_on_account_id_and_source_entry_id ON public.holding_lots USING btree (account_id, source_entry_id);


--
-- Name: index_holding_lots_on_origin_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holding_lots_on_origin_security_id ON public.holding_lots USING btree (origin_security_id);


--
-- Name: index_holding_lots_on_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holding_lots_on_security_id ON public.holding_lots USING btree (security_id);


--
-- Name: index_holding_lots_on_source_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holding_lots_on_source_entry_id ON public.holding_lots USING btree (source_entry_id);


--
-- Name: index_holding_lots_one_opening_lot_per_position; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_holding_lots_one_opening_lot_per_position ON public.holding_lots USING btree (account_id, security_id) WHERE (source_entry_id IS NULL);


--
-- Name: index_holdings_on_account_provider_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holdings_on_account_provider_id ON public.holdings USING btree (account_provider_id);


--
-- Name: index_holdings_on_provider_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holdings_on_provider_security_id ON public.holdings USING btree (provider_security_id);


--
-- Name: index_holdings_on_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_holdings_on_security_id ON public.holdings USING btree (security_id);


--
-- Name: index_ibkr_accounts_on_ibkr_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ibkr_accounts_on_ibkr_item_id ON public.ibkr_accounts USING btree (ibkr_item_id);


--
-- Name: index_ibkr_accounts_on_item_and_ibkr_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_ibkr_accounts_on_item_and_ibkr_account_id ON public.ibkr_accounts USING btree (ibkr_item_id, ibkr_account_id) WHERE (ibkr_account_id IS NOT NULL);


--
-- Name: index_ibkr_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ibkr_items_on_family_id ON public.ibkr_items USING btree (family_id);


--
-- Name: index_ibkr_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_ibkr_items_on_status ON public.ibkr_items USING btree (status);


--
-- Name: index_impersonation_session_logs_on_impersonation_session_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_impersonation_session_logs_on_impersonation_session_id ON public.impersonation_session_logs USING btree (impersonation_session_id);


--
-- Name: index_impersonation_sessions_on_impersonated_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_impersonation_sessions_on_impersonated_id ON public.impersonation_sessions USING btree (impersonated_id);


--
-- Name: index_impersonation_sessions_on_impersonator_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_impersonation_sessions_on_impersonator_id ON public.impersonation_sessions USING btree (impersonator_id);


--
-- Name: index_import_mappings_on_import_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_import_mappings_on_import_id ON public.import_mappings USING btree (import_id);


--
-- Name: index_import_mappings_on_mappable; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_import_mappings_on_mappable ON public.import_mappings USING btree (mappable_type, mappable_id);


--
-- Name: index_import_rows_on_import_id_and_source_row_number; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_import_rows_on_import_id_and_source_row_number ON public.import_rows USING btree (import_id, source_row_number);


--
-- Name: index_import_sessions_on_family_id_and_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_import_sessions_on_family_id_and_status ON public.import_sessions USING btree (family_id, status);


--
-- Name: index_import_source_mappings_on_session_type_and_source; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_import_source_mappings_on_session_type_and_source ON public.import_source_mappings USING btree (import_session_id, source_type, source_id);


--
-- Name: index_imports_on_account_statement_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_imports_on_account_statement_id ON public.imports USING btree (account_statement_id);


--
-- Name: index_imports_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_imports_on_family_id ON public.imports USING btree (family_id);


--
-- Name: index_imports_on_import_session_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_imports_on_import_session_id ON public.imports USING btree (import_session_id);


--
-- Name: index_indexa_capital_accounts_on_indexa_capital_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_indexa_capital_accounts_on_indexa_capital_item_id ON public.indexa_capital_accounts USING btree (indexa_capital_item_id);


--
-- Name: index_indexa_capital_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_indexa_capital_accounts_on_item_and_account_id ON public.indexa_capital_accounts USING btree (indexa_capital_item_id, indexa_capital_account_id) WHERE (indexa_capital_account_id IS NOT NULL);


--
-- Name: index_indexa_capital_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_indexa_capital_items_on_family_id ON public.indexa_capital_items USING btree (family_id);


--
-- Name: index_indexa_capital_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_indexa_capital_items_on_status ON public.indexa_capital_items USING btree (status);


--
-- Name: index_insights_on_family_id_and_dedup_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_insights_on_family_id_and_dedup_key ON public.insights USING btree (family_id, dedup_key);


--
-- Name: index_insights_on_family_id_and_generated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_insights_on_family_id_and_generated_at ON public.insights USING btree (family_id, generated_at);


--
-- Name: index_insights_on_family_id_and_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_insights_on_family_id_and_status ON public.insights USING btree (family_id, status);


--
-- Name: index_invitations_on_email; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_invitations_on_email ON public.invitations USING btree (email);


--
-- Name: index_invitations_on_email_and_family_id_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_invitations_on_email_and_family_id_pending ON public.invitations USING btree (email, family_id) WHERE (accepted_at IS NULL);


--
-- Name: index_invitations_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_invitations_on_family_id ON public.invitations USING btree (family_id);


--
-- Name: index_invitations_on_inviter_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_invitations_on_inviter_id ON public.invitations USING btree (inviter_id);


--
-- Name: index_invitations_on_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_invitations_on_token ON public.invitations USING btree (token);


--
-- Name: index_invitations_on_token_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_invitations_on_token_digest ON public.invitations USING btree (token_digest) WHERE (token_digest IS NOT NULL);


--
-- Name: index_invite_codes_on_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_invite_codes_on_token ON public.invite_codes USING btree (token);


--
-- Name: index_invite_codes_on_token_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_invite_codes_on_token_digest ON public.invite_codes USING btree (token_digest) WHERE (token_digest IS NOT NULL);


--
-- Name: index_kraken_accounts_on_account_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_kraken_accounts_on_account_type ON public.kraken_accounts USING btree (account_type);


--
-- Name: index_kraken_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_kraken_accounts_on_item_and_account_id ON public.kraken_accounts USING btree (kraken_item_id, account_id);


--
-- Name: index_kraken_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_kraken_items_on_family_id ON public.kraken_items USING btree (family_id);


--
-- Name: index_kraken_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_kraken_items_on_status ON public.kraken_items USING btree (status);


--
-- Name: index_llm_usages_on_call_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_llm_usages_on_call_id ON public.llm_usages USING btree (call_id);


--
-- Name: index_llm_usages_on_family_id_and_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_llm_usages_on_family_id_and_created_at ON public.llm_usages USING btree (family_id, created_at);


--
-- Name: index_llm_usages_on_family_id_and_operation; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_llm_usages_on_family_id_and_operation ON public.llm_usages USING btree (family_id, operation);


--
-- Name: index_lunchflow_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_lunchflow_accounts_on_account_id ON public.lunchflow_accounts USING btree (account_id);


--
-- Name: index_lunchflow_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_lunchflow_accounts_on_item_and_account_id ON public.lunchflow_accounts USING btree (lunchflow_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: index_lunchflow_accounts_on_lunchflow_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_lunchflow_accounts_on_lunchflow_item_id ON public.lunchflow_accounts USING btree (lunchflow_item_id);


--
-- Name: index_lunchflow_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_lunchflow_items_on_family_id ON public.lunchflow_items USING btree (family_id);


--
-- Name: index_lunchflow_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_lunchflow_items_on_status ON public.lunchflow_items USING btree (status);


--
-- Name: index_merchants_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_merchants_on_family_id ON public.merchants USING btree (family_id);


--
-- Name: index_merchants_on_family_id_and_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_merchants_on_family_id_and_name ON public.merchants USING btree (family_id, name) WHERE ((type)::text = 'FamilyMerchant'::text);


--
-- Name: index_merchants_on_provider_merchant_id_and_source; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_merchants_on_provider_merchant_id_and_source ON public.merchants USING btree (provider_merchant_id, source) WHERE ((provider_merchant_id IS NOT NULL) AND ((type)::text = 'ProviderMerchant'::text));


--
-- Name: index_merchants_on_source_and_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_merchants_on_source_and_name ON public.merchants USING btree (source, name) WHERE ((type)::text = 'ProviderMerchant'::text);


--
-- Name: index_merchants_on_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_merchants_on_type ON public.merchants USING btree (type);


--
-- Name: index_mercury_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_mercury_accounts_on_item_and_account_id ON public.mercury_accounts USING btree (mercury_item_id, account_id);


--
-- Name: index_mercury_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_mercury_items_on_family_id ON public.mercury_items USING btree (family_id);


--
-- Name: index_mercury_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_mercury_items_on_status ON public.mercury_items USING btree (status);


--
-- Name: index_messages_on_chat_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_messages_on_chat_id ON public.messages USING btree (chat_id);


--
-- Name: index_mobile_devices_on_user_id_and_device_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_mobile_devices_on_user_id_and_device_id ON public.mobile_devices USING btree (user_id, device_id);


--
-- Name: index_monobank_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_monobank_accounts_on_account_id ON public.monobank_accounts USING btree (account_id);


--
-- Name: index_monobank_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_monobank_accounts_on_item_and_account_id ON public.monobank_accounts USING btree (monobank_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: index_monobank_accounts_on_monobank_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_monobank_accounts_on_monobank_item_id ON public.monobank_accounts USING btree (monobank_item_id);


--
-- Name: index_monobank_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_monobank_items_on_family_id ON public.monobank_items USING btree (family_id);


--
-- Name: index_monobank_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_monobank_items_on_status ON public.monobank_items USING btree (status);


--
-- Name: index_notification_deliveries_on_rule_and_transaction; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_notification_deliveries_on_rule_and_transaction ON public.notification_deliveries USING btree (rule_id, transaction_id);


--
-- Name: index_notification_deliveries_on_transaction_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_notification_deliveries_on_transaction_id ON public.notification_deliveries USING btree (transaction_id);


--
-- Name: index_oauth_access_grants_on_application_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oauth_access_grants_on_application_id ON public.oauth_access_grants USING btree (application_id);


--
-- Name: index_oauth_access_grants_on_resource_owner_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oauth_access_grants_on_resource_owner_id ON public.oauth_access_grants USING btree (resource_owner_id);


--
-- Name: index_oauth_access_grants_on_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_oauth_access_grants_on_token ON public.oauth_access_grants USING btree (token);


--
-- Name: index_oauth_access_tokens_on_application_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oauth_access_tokens_on_application_id ON public.oauth_access_tokens USING btree (application_id);


--
-- Name: index_oauth_access_tokens_on_mobile_device_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oauth_access_tokens_on_mobile_device_id ON public.oauth_access_tokens USING btree (mobile_device_id);


--
-- Name: index_oauth_access_tokens_on_refresh_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_oauth_access_tokens_on_refresh_token ON public.oauth_access_tokens USING btree (refresh_token);


--
-- Name: index_oauth_access_tokens_on_resource_owner_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oauth_access_tokens_on_resource_owner_id ON public.oauth_access_tokens USING btree (resource_owner_id);


--
-- Name: index_oauth_access_tokens_on_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_oauth_access_tokens_on_token ON public.oauth_access_tokens USING btree (token);


--
-- Name: index_oauth_applications_on_owner_id_and_owner_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oauth_applications_on_owner_id_and_owner_type ON public.oauth_applications USING btree (owner_id, owner_type);


--
-- Name: index_oauth_applications_on_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_oauth_applications_on_uid ON public.oauth_applications USING btree (uid);


--
-- Name: index_oidc_identities_on_issuer; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oidc_identities_on_issuer ON public.oidc_identities USING btree (issuer);


--
-- Name: index_oidc_identities_on_provider_and_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_oidc_identities_on_provider_and_uid ON public.oidc_identities USING btree (provider, uid);


--
-- Name: index_oidc_identities_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_oidc_identities_on_user_id ON public.oidc_identities USING btree (user_id);


--
-- Name: index_onchain_wallet_accounts_on_item_and_address; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_onchain_wallet_accounts_on_item_and_address ON public.onchain_wallet_accounts USING btree (onchain_wallet_item_id, chain, wallet_address);


--
-- Name: index_onchain_wallet_accounts_unique_erc20; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_onchain_wallet_accounts_unique_erc20 ON public.onchain_wallet_accounts USING btree (onchain_wallet_item_id, chain, wallet_address, contract_address) WHERE ((asset_kind)::text = 'erc20'::text);


--
-- Name: index_onchain_wallet_accounts_unique_native; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_onchain_wallet_accounts_unique_native ON public.onchain_wallet_accounts USING btree (onchain_wallet_item_id, chain, wallet_address) WHERE ((asset_kind)::text = 'native'::text);


--
-- Name: index_onchain_wallet_accounts_unique_spl; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_onchain_wallet_accounts_unique_spl ON public.onchain_wallet_accounts USING btree (onchain_wallet_item_id, chain, wallet_address, contract_address) WHERE ((asset_kind)::text = 'spl'::text);


--
-- Name: index_onchain_wallet_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_onchain_wallet_items_on_family_id ON public.onchain_wallet_items USING btree (family_id);


--
-- Name: index_onchain_wallet_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_onchain_wallet_items_on_status ON public.onchain_wallet_items USING btree (status);


--
-- Name: index_page_cache_entries_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_page_cache_entries_on_family_id ON public.page_cache_entries USING btree (family_id);


--
-- Name: index_page_cache_entries_on_last_used_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_page_cache_entries_on_last_used_at ON public.page_cache_entries USING btree (last_used_at);


--
-- Name: index_page_cache_entries_on_page_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_page_cache_entries_on_page_key ON public.page_cache_entries USING btree (page_key);


--
-- Name: index_pdf_imports_on_account_and_read_model; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_pdf_imports_on_account_and_read_model ON public.imports USING btree (account_id, read_model, updated_at) WHERE (((type)::text = 'PdfImport'::text) AND (read_with IS NOT NULL));


--
-- Name: index_plaid_accounts_on_item_and_plaid_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_plaid_accounts_on_item_and_plaid_id ON public.plaid_accounts USING btree (plaid_item_id, plaid_id);


--
-- Name: index_plaid_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_plaid_items_on_family_id ON public.plaid_items USING btree (family_id);


--
-- Name: index_plaid_items_on_owner_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_plaid_items_on_owner_id ON public.plaid_items USING btree (owner_id);


--
-- Name: index_plaid_items_on_plaid_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_plaid_items_on_plaid_id ON public.plaid_items USING btree (plaid_id);


--
-- Name: index_properties_on_avm_provider_sync; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_properties_on_avm_provider_sync ON public.properties USING btree (avm_last_synced_on NULLS FIRST) WHERE (avm_provider IS NOT NULL);


--
-- Name: index_properties_on_cost_tag_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_properties_on_cost_tag_id ON public.properties USING btree (cost_tag_id);


--
-- Name: index_provider_request_counts_on_provider_key_and_period; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_provider_request_counts_on_provider_key_and_period ON public.provider_request_counts USING btree (provider_key, period);


--
-- Name: index_push_deliveries_on_channel_insight_version; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_push_deliveries_on_channel_insight_version ON public.push_deliveries USING btree (subscription_type, subscription_id, insight_id, insight_version);


--
-- Name: index_push_deliveries_on_insight_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_push_deliveries_on_insight_id ON public.push_deliveries USING btree (insight_id);


--
-- Name: index_push_deliveries_on_status_and_updated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_push_deliveries_on_status_and_updated_at ON public.push_deliveries USING btree (status, updated_at);


--
-- Name: index_push_deliveries_on_subscription; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_push_deliveries_on_subscription ON public.push_deliveries USING btree (subscription_type, subscription_id);


--
-- Name: index_push_subscriptions_on_last_registered_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_push_subscriptions_on_last_registered_at ON public.push_subscriptions USING btree (last_registered_at);


--
-- Name: index_push_subscriptions_on_lower_token; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_push_subscriptions_on_lower_token ON public.push_subscriptions USING btree (lower((token)::text));


--
-- Name: index_push_subscriptions_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_push_subscriptions_on_user_id ON public.push_subscriptions USING btree (user_id);


--
-- Name: index_questrade_accounts_on_questrade_authorization_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_questrade_accounts_on_questrade_authorization_id ON public.questrade_accounts USING btree (questrade_authorization_id);


--
-- Name: index_questrade_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_questrade_items_on_family_id ON public.questrade_items USING btree (family_id);


--
-- Name: index_questrade_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_questrade_items_on_status ON public.questrade_items USING btree (status);


--
-- Name: index_recurring_allocations_on_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_allocations_on_entry_id ON public.recurring_allocations USING btree (entry_id);


--
-- Name: index_recurring_allocations_on_recurring_occurrence_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_allocations_on_recurring_occurrence_id ON public.recurring_allocations USING btree (recurring_occurrence_id);


--
-- Name: index_recurring_match_rejections_on_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_match_rejections_on_entry_id ON public.recurring_match_rejections USING btree (entry_id);


--
-- Name: index_recurring_occurrences_on_family_id_and_due_on; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_occurrences_on_family_id_and_due_on ON public.recurring_occurrences USING btree (family_id, due_on);


--
-- Name: index_recurring_occurrences_on_family_id_and_status_and_due_on; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_occurrences_on_family_id_and_status_and_due_on ON public.recurring_occurrences USING btree (family_id, status, due_on);


--
-- Name: index_recurring_price_changes_on_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_price_changes_on_entry_id ON public.recurring_price_changes USING btree (entry_id);


--
-- Name: index_recurring_transaction_suggestions_on_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transaction_suggestions_on_entry_id ON public.recurring_transaction_suggestions USING btree (entry_id);


--
-- Name: index_recurring_transaction_suggestions_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transaction_suggestions_on_family_id ON public.recurring_transaction_suggestions USING btree (family_id);


--
-- Name: index_recurring_transaction_suggestions_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transaction_suggestions_on_user_id ON public.recurring_transaction_suggestions USING btree (user_id);


--
-- Name: index_recurring_transactions_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transactions_on_account_id ON public.recurring_transactions USING btree (account_id);


--
-- Name: index_recurring_transactions_on_category_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transactions_on_category_id ON public.recurring_transactions USING btree (category_id);


--
-- Name: index_recurring_transactions_on_destination_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transactions_on_destination_account_id ON public.recurring_transactions USING btree (destination_account_id);


--
-- Name: index_recurring_transactions_on_family_id_and_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transactions_on_family_id_and_status ON public.recurring_transactions USING btree (family_id, status);


--
-- Name: index_recurring_transactions_on_merchant_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transactions_on_merchant_id ON public.recurring_transactions USING btree (merchant_id);


--
-- Name: index_recurring_transactions_on_next_expected_date; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_recurring_transactions_on_next_expected_date ON public.recurring_transactions USING btree (next_expected_date);


--
-- Name: index_redbark_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_redbark_accounts_on_item_and_account_id ON public.redbark_accounts USING btree (redbark_item_id, redbark_account_id);


--
-- Name: index_redbark_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_redbark_items_on_family_id ON public.redbark_items USING btree (family_id);


--
-- Name: index_redbark_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_redbark_items_on_status ON public.redbark_items USING btree (status);


--
-- Name: index_rejected_transfers_on_outflow_transaction_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rejected_transfers_on_outflow_transaction_id ON public.rejected_transfers USING btree (outflow_transaction_id);


--
-- Name: index_retirement_plan_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_retirement_plan_accounts_on_account_id ON public.retirement_plan_accounts USING btree (account_id);


--
-- Name: index_retirement_plan_accounts_on_retirement_plan_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_retirement_plan_accounts_on_retirement_plan_id ON public.retirement_plan_accounts USING btree (retirement_plan_id);


--
-- Name: index_retirement_plan_streams_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_retirement_plan_streams_on_account_id ON public.retirement_plan_streams USING btree (account_id);


--
-- Name: index_retirement_plan_streams_on_retirement_plan_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_retirement_plan_streams_on_retirement_plan_id ON public.retirement_plan_streams USING btree (retirement_plan_id);


--
-- Name: index_retirement_plans_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_retirement_plans_on_user_id ON public.retirement_plans USING btree (user_id);


--
-- Name: index_rule_actions_on_rule_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rule_actions_on_rule_id ON public.rule_actions USING btree (rule_id);


--
-- Name: index_rule_conditions_on_parent_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rule_conditions_on_parent_id ON public.rule_conditions USING btree (parent_id);


--
-- Name: index_rule_conditions_on_rule_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rule_conditions_on_rule_id ON public.rule_conditions USING btree (rule_id);


--
-- Name: index_rule_groups_on_family_id_and_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_rule_groups_on_family_id_and_name ON public.rule_groups USING btree (family_id, name);


--
-- Name: index_rule_runs_on_executed_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rule_runs_on_executed_at ON public.rule_runs USING btree (executed_at);


--
-- Name: index_rule_runs_on_rule_id_and_executed_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rule_runs_on_rule_id_and_executed_at ON public.rule_runs USING btree (rule_id, executed_at);


--
-- Name: index_rules_on_family_id_and_position; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rules_on_family_id_and_position ON public.rules USING btree (family_id, "position");


--
-- Name: index_rules_on_rule_group_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_rules_on_rule_group_id ON public.rules USING btree (rule_group_id);


--
-- Name: index_savings_goal_accounts_on_goal_and_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_savings_goal_accounts_on_goal_and_account ON public.goal_accounts USING btree (goal_id, account_id);


--
-- Name: index_securities_on_country_code; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_securities_on_country_code ON public.securities USING btree (country_code);


--
-- Name: index_securities_on_exchange_operating_mic; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_securities_on_exchange_operating_mic ON public.securities USING btree (exchange_operating_mic);


--
-- Name: index_securities_on_kind; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_securities_on_kind ON public.securities USING btree (kind);


--
-- Name: index_securities_on_price_provider_and_offline_reason; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_securities_on_price_provider_and_offline_reason ON public.securities USING btree (price_provider, offline_reason);


--
-- Name: index_securities_on_ticker_and_exchange_operating_mic_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_securities_on_ticker_and_exchange_operating_mic_unique ON public.securities USING btree (upper((ticker)::text), COALESCE(upper((exchange_operating_mic)::text), ''::text));


--
-- Name: index_security_audit_logs_on_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_security_audit_logs_on_created_at ON public.security_audit_logs USING btree (created_at);


--
-- Name: index_security_audit_logs_on_event_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_security_audit_logs_on_event_type ON public.security_audit_logs USING btree (event_type);


--
-- Name: index_security_audit_logs_on_user_id_and_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_security_audit_logs_on_user_id_and_created_at ON public.security_audit_logs USING btree (user_id, created_at);


--
-- Name: index_security_classification_proposals_on_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_security_classification_proposals_on_security_id ON public.security_classification_proposals USING btree (security_id);


--
-- Name: index_security_constituents_on_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_security_constituents_on_security_id ON public.security_constituents USING btree (security_id);


--
-- Name: index_security_constituents_on_security_ticker_exchange; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_security_constituents_on_security_ticker_exchange ON public.security_constituents USING btree (security_id, ticker, COALESCE(exchange, ''::character varying));


--
-- Name: index_security_prices_on_security_id_and_date_and_currency; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_security_prices_on_security_id_and_date_and_currency ON public.security_prices USING btree (security_id, date, currency);


--
-- Name: index_security_splits_on_security_id_and_ex_date; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_security_splits_on_security_id_and_ex_date ON public.security_splits USING btree (security_id, ex_date);


--
-- Name: index_sessions_on_active_impersonator_session_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sessions_on_active_impersonator_session_id ON public.sessions USING btree (active_impersonator_session_id);


--
-- Name: index_sessions_on_ip_address_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sessions_on_ip_address_digest ON public.sessions USING btree (ip_address_digest);


--
-- Name: index_sessions_on_updated_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sessions_on_updated_at ON public.sessions USING btree (updated_at);


--
-- Name: index_sessions_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sessions_on_user_id ON public.sessions USING btree (user_id);


--
-- Name: index_settings_on_var; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_settings_on_var ON public.settings USING btree (var);


--
-- Name: index_sharesight_accounts_on_dividend_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sharesight_accounts_on_dividend_account_id ON public.sharesight_accounts USING btree (dividend_account_id);


--
-- Name: index_sharesight_accounts_on_funding_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sharesight_accounts_on_funding_account_id ON public.sharesight_accounts USING btree (funding_account_id);


--
-- Name: index_sharesight_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_sharesight_accounts_on_item_and_account_id ON public.sharesight_accounts USING btree (sharesight_item_id, sharesight_account_id) WHERE (sharesight_account_id IS NOT NULL);


--
-- Name: index_sharesight_accounts_on_settlement_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sharesight_accounts_on_settlement_account_id ON public.sharesight_accounts USING btree (settlement_account_id);


--
-- Name: index_sharesight_accounts_on_sharesight_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sharesight_accounts_on_sharesight_item_id ON public.sharesight_accounts USING btree (sharesight_item_id);


--
-- Name: index_sharesight_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sharesight_items_on_family_id ON public.sharesight_items USING btree (family_id);


--
-- Name: index_sharesight_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sharesight_items_on_status ON public.sharesight_items USING btree (status);


--
-- Name: index_simplefin_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_accounts_on_account_id ON public.simplefin_accounts USING btree (account_id);


--
-- Name: index_simplefin_accounts_on_simplefin_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_accounts_on_simplefin_item_id ON public.simplefin_accounts USING btree (simplefin_item_id);


--
-- Name: index_simplefin_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_items_on_family_id ON public.simplefin_items USING btree (family_id);


--
-- Name: index_simplefin_items_on_institution_domain; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_items_on_institution_domain ON public.simplefin_items USING btree (institution_domain);


--
-- Name: index_simplefin_items_on_institution_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_items_on_institution_id ON public.simplefin_items USING btree (institution_id);


--
-- Name: index_simplefin_items_on_institution_name; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_items_on_institution_name ON public.simplefin_items USING btree (institution_name);


--
-- Name: index_simplefin_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_simplefin_items_on_status ON public.simplefin_items USING btree (status);


--
-- Name: index_snaptrade_accounts_on_item_and_snaptrade_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_snaptrade_accounts_on_item_and_snaptrade_account_id ON public.snaptrade_accounts USING btree (snaptrade_item_id, snaptrade_account_id) WHERE (snaptrade_account_id IS NOT NULL);


--
-- Name: index_snaptrade_accounts_on_snaptrade_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_snaptrade_accounts_on_snaptrade_item_id ON public.snaptrade_accounts USING btree (snaptrade_item_id);


--
-- Name: index_snaptrade_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_snaptrade_items_on_family_id ON public.snaptrade_items USING btree (family_id);


--
-- Name: index_snaptrade_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_snaptrade_items_on_status ON public.snaptrade_items USING btree (status);


--
-- Name: index_sophtron_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sophtron_accounts_on_account_id ON public.sophtron_accounts USING btree (account_id);


--
-- Name: index_sophtron_items_on_current_job_sophtron_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sophtron_items_on_current_job_sophtron_account_id ON public.sophtron_items USING btree (current_job_sophtron_account_id);


--
-- Name: index_sophtron_items_on_customer_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sophtron_items_on_customer_id ON public.sophtron_items USING btree (customer_id);


--
-- Name: index_sophtron_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sophtron_items_on_family_id ON public.sophtron_items USING btree (family_id);


--
-- Name: index_sophtron_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sophtron_items_on_status ON public.sophtron_items USING btree (status);


--
-- Name: index_sophtron_items_on_user_institution_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sophtron_items_on_user_institution_id ON public.sophtron_items USING btree (user_institution_id);


--
-- Name: index_sso_audit_logs_on_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sso_audit_logs_on_created_at ON public.sso_audit_logs USING btree (created_at);


--
-- Name: index_sso_audit_logs_on_event_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sso_audit_logs_on_event_type ON public.sso_audit_logs USING btree (event_type);


--
-- Name: index_sso_audit_logs_on_user_id_and_created_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sso_audit_logs_on_user_id_and_created_at ON public.sso_audit_logs USING btree (user_id, created_at);


--
-- Name: index_sso_identity_blocks_on_provider_and_uid; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_sso_identity_blocks_on_provider_and_uid ON public.sso_identity_blocks USING btree (provider, uid) WHERE (uid IS NOT NULL);


--
-- Name: index_sso_identity_blocks_on_provider_and_uid_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_sso_identity_blocks_on_provider_and_uid_digest ON public.sso_identity_blocks USING btree (provider, uid_digest);


--
-- Name: index_sso_providers_on_enabled; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sso_providers_on_enabled ON public.sso_providers USING btree (enabled);


--
-- Name: index_sso_providers_on_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_sso_providers_on_name ON public.sso_providers USING btree (name);


--
-- Name: index_subscriptions_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_subscriptions_on_family_id ON public.subscriptions USING btree (family_id);


--
-- Name: index_sync_schedules_on_next_run_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_sync_schedules_on_next_run_at ON public.sync_schedules USING btree (next_run_at);


--
-- Name: index_sync_schedules_on_syncable; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_sync_schedules_on_syncable ON public.sync_schedules USING btree (syncable_type, syncable_id);


--
-- Name: index_syncs_on_parent_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_syncs_on_parent_id ON public.syncs USING btree (parent_id);


--
-- Name: index_syncs_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_syncs_on_status ON public.syncs USING btree (status);


--
-- Name: index_syncs_on_syncable_and_created_at_and_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_syncs_on_syncable_and_created_at_and_id ON public.syncs USING btree (syncable_type, syncable_id, created_at DESC, id DESC);


--
-- Name: index_taggings_on_tag_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_taggings_on_tag_id ON public.taggings USING btree (tag_id);


--
-- Name: index_taggings_on_taggable; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_taggings_on_taggable ON public.taggings USING btree (taggable_type, taggable_id);


--
-- Name: index_taggings_unique; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_taggings_unique ON public.taggings USING btree (tag_id, COALESCE(taggable_type, ''::character varying), taggable_id) WHERE (taggable_id IS NOT NULL);


--
-- Name: index_tags_on_family_id_and_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_tags_on_family_id_and_name ON public.tags USING btree (family_id, name);


--
-- Name: index_tool_calls_on_message_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_tool_calls_on_message_id ON public.tool_calls USING btree (message_id);


--
-- Name: index_trade_republic_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_trade_republic_accounts_on_item_and_account_id ON public.trade_republic_accounts USING btree (trade_republic_item_id, trade_republic_account_id) WHERE (trade_republic_account_id IS NOT NULL);


--
-- Name: index_trade_republic_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trade_republic_items_on_family_id ON public.trade_republic_items USING btree (family_id);


--
-- Name: index_trade_republic_items_on_family_id_and_brokerage_account; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_trade_republic_items_on_family_id_and_brokerage_account ON public.trade_republic_items USING btree (family_id, brokerage_account_id) WHERE ((brokerage_account_id IS NOT NULL) AND (scheduled_for_deletion = false));


--
-- Name: index_trade_republic_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trade_republic_items_on_status ON public.trade_republic_items USING btree (status);


--
-- Name: index_trades_on_extra; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trades_on_extra ON public.trades USING gin (extra);


--
-- Name: index_trades_on_investment_activity_label; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trades_on_investment_activity_label ON public.trades USING btree (investment_activity_label);


--
-- Name: index_trades_on_lot_source_entry_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trades_on_lot_source_entry_id ON public.trades USING btree (lot_source_entry_id);


--
-- Name: index_trades_on_security_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trades_on_security_id ON public.trades USING btree (security_id);


--
-- Name: index_trading212_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_trading212_accounts_on_item_and_account_id ON public.trading212_accounts USING btree (trading212_item_id, trading212_account_id) WHERE (trading212_account_id IS NOT NULL);


--
-- Name: index_trading212_accounts_on_trading212_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trading212_accounts_on_trading212_item_id ON public.trading212_accounts USING btree (trading212_item_id);


--
-- Name: index_trading212_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trading212_items_on_family_id ON public.trading212_items USING btree (family_id);


--
-- Name: index_trading212_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_trading212_items_on_status ON public.trading212_items USING btree (status);


--
-- Name: index_transactions_on_category_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_category_id ON public.transactions USING btree (category_id);


--
-- Name: index_transactions_on_external_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_external_id ON public.transactions USING btree (external_id);


--
-- Name: index_transactions_on_extra; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_extra ON public.transactions USING gin (extra);


--
-- Name: index_transactions_on_investment_activity_label; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_investment_activity_label ON public.transactions USING btree (investment_activity_label);


--
-- Name: index_transactions_on_kind; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_kind ON public.transactions USING btree (kind);


--
-- Name: index_transactions_on_merchant_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_merchant_id ON public.transactions USING btree (merchant_id);


--
-- Name: index_transactions_on_transfer_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transactions_on_transfer_id ON public.transactions USING btree (transfer_id);


--
-- Name: index_transfers_on_outflow_transaction_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transfers_on_outflow_transaction_id ON public.transfers USING btree (outflow_transaction_id);


--
-- Name: index_transfers_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_transfers_on_status ON public.transfers USING btree (status);


--
-- Name: index_truelayer_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_truelayer_accounts_on_account_id ON public.truelayer_accounts USING btree (account_id);


--
-- Name: index_truelayer_accounts_on_truelayer_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_truelayer_accounts_on_truelayer_item_id ON public.truelayer_accounts USING btree (truelayer_item_id);


--
-- Name: index_truelayer_accounts_on_truelayer_item_id_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_truelayer_accounts_on_truelayer_item_id_and_account_id ON public.truelayer_accounts USING btree (truelayer_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: index_truelayer_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_truelayer_items_on_family_id ON public.truelayer_items USING btree (family_id);


--
-- Name: index_truelayer_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_truelayer_items_on_status ON public.truelayer_items USING btree (status);


--
-- Name: index_up_accounts_on_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_up_accounts_on_account_id ON public.up_accounts USING btree (account_id);


--
-- Name: index_up_accounts_on_item_and_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_up_accounts_on_item_and_account_id ON public.up_accounts USING btree (up_item_id, account_id) WHERE (account_id IS NOT NULL);


--
-- Name: index_up_accounts_on_up_item_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_up_accounts_on_up_item_id ON public.up_accounts USING btree (up_item_id);


--
-- Name: index_up_items_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_up_items_on_family_id ON public.up_items USING btree (family_id);


--
-- Name: index_up_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_up_items_on_status ON public.up_items USING btree (status);


--
-- Name: index_users_on_default_account_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_users_on_default_account_id ON public.users USING btree (default_account_id);


--
-- Name: index_users_on_email; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_users_on_email ON public.users USING btree (email);


--
-- Name: index_users_on_family_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_users_on_family_id ON public.users USING btree (family_id);


--
-- Name: index_users_on_last_viewed_chat_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_users_on_last_viewed_chat_id ON public.users USING btree (last_viewed_chat_id);


--
-- Name: index_users_on_locale; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_users_on_locale ON public.users USING btree (locale);


--
-- Name: index_users_on_otp_secret; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_users_on_otp_secret ON public.users USING btree (otp_secret) WHERE (otp_secret IS NOT NULL);


--
-- Name: index_users_on_preferences; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_users_on_preferences ON public.users USING gin (preferences);


--
-- Name: index_users_on_webauthn_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_users_on_webauthn_id ON public.users USING btree (webauthn_id) WHERE (webauthn_id IS NOT NULL);


--
-- Name: index_web_push_subscriptions_on_endpoint_digest; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_web_push_subscriptions_on_endpoint_digest ON public.web_push_subscriptions USING btree (endpoint_digest);


--
-- Name: index_web_push_subscriptions_on_session_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_web_push_subscriptions_on_session_id ON public.web_push_subscriptions USING btree (session_id);


--
-- Name: index_web_push_subscriptions_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_web_push_subscriptions_on_user_id ON public.web_push_subscriptions USING btree (user_id);


--
-- Name: index_webauthn_credentials_on_credential_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_webauthn_credentials_on_credential_id ON public.webauthn_credentials USING btree (credential_id);


--
-- Name: index_webauthn_credentials_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_webauthn_credentials_on_user_id ON public.webauthn_credentials USING btree (user_id);


--
-- Name: index_weekly_cleanup_runs_on_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_weekly_cleanup_runs_on_user_id ON public.weekly_cleanup_runs USING btree (user_id);


--
-- Name: index_wise_accounts_on_wise_item_id_and_balance_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_wise_accounts_on_wise_item_id_and_balance_id ON public.wise_accounts USING btree (wise_item_id, balance_id);


--
-- Name: index_wise_items_on_family_id_and_profile_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX index_wise_items_on_family_id_and_profile_id ON public.wise_items USING btree (family_id, profile_id);


--
-- Name: index_wise_items_on_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX index_wise_items_on_status ON public.wise_items USING btree (status);


--
-- Name: ix_transactions_extra_goal_pledge_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX ix_transactions_extra_goal_pledge_id ON public.transactions USING btree ((((extra -> 'goal'::text) ->> 'pledge_id'::text))) WHERE (((extra -> 'goal'::text) ->> 'pledge_id'::text) IS NOT NULL);


--
-- Name: import_source_mappings fk_import_source_mappings_session_family; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_source_mappings
    ADD CONSTRAINT fk_import_source_mappings_session_family FOREIGN KEY (import_session_id, family_id) REFERENCES public.import_sessions(id, family_id) ON DELETE CASCADE;


--
-- Name: imports fk_imports_session_family; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.imports
    ADD CONSTRAINT fk_imports_session_family FOREIGN KEY (import_session_id, family_id) REFERENCES public.import_sessions(id, family_id) ON DELETE CASCADE;


--
-- Name: rule_runs fk_rails_002f22f9bc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_runs
    ADD CONSTRAINT fk_rails_002f22f9bc FOREIGN KEY (rule_id) REFERENCES public.rules(id);


--
-- Name: retirement_plan_accounts fk_rails_01af063ffb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plan_accounts
    ADD CONSTRAINT fk_rails_01af063ffb FOREIGN KEY (retirement_plan_id) REFERENCES public.retirement_plans(id) ON DELETE CASCADE;


--
-- Name: entries fk_rails_0250d88c1e; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.entries
    ADD CONSTRAINT fk_rails_0250d88c1e FOREIGN KEY (parent_entry_id) REFERENCES public.entries(id) ON DELETE CASCADE;


--
-- Name: coinbase_items fk_rails_0316170f91; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinbase_items
    ADD CONSTRAINT fk_rails_0316170f91 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: simplefin_accounts fk_rails_037b8cd84e; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.simplefin_accounts
    ADD CONSTRAINT fk_rails_037b8cd84e FOREIGN KEY (simplefin_item_id) REFERENCES public.simplefin_items(id);


--
-- Name: onchain_wallet_items fk_rails_047496a142; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.onchain_wallet_items
    ADD CONSTRAINT fk_rails_047496a142 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: mercury_items fk_rails_0722d62e77; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mercury_items
    ADD CONSTRAINT fk_rails_0722d62e77 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: family_merchant_associations fk_rails_08e6e20f16; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_merchant_associations
    ADD CONSTRAINT fk_rails_08e6e20f16 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: rule_conditions fk_rails_092decce7f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_conditions
    ADD CONSTRAINT fk_rails_092decce7f FOREIGN KEY (parent_id) REFERENCES public.rule_conditions(id);


--
-- Name: financekit_items fk_rails_0af108474d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_items
    ADD CONSTRAINT fk_rails_0af108474d FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: account_statements fk_rails_0c93a26112; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_statements
    ADD CONSTRAINT fk_rails_0c93a26112 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: transactions fk_rails_0ea2ad3927; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transactions
    ADD CONSTRAINT fk_rails_0ea2ad3927 FOREIGN KEY (category_id) REFERENCES public.categories(id) ON DELETE SET NULL;


--
-- Name: sophtron_items fk_rails_0f1d377c6d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sophtron_items
    ADD CONSTRAINT fk_rails_0f1d377c6d FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: messages fk_rails_0f670de7ba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.messages
    ADD CONSTRAINT fk_rails_0f670de7ba FOREIGN KEY (chat_id) REFERENCES public.chats(id);


--
-- Name: financekit_batches fk_rails_10b0741fb5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_batches
    ADD CONSTRAINT fk_rails_10b0741fb5 FOREIGN KEY (financekit_item_id) REFERENCES public.financekit_items(id);


--
-- Name: debug_log_entries fk_rails_12fb61856d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.debug_log_entries
    ADD CONSTRAINT fk_rails_12fb61856d FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE SET NULL;


--
-- Name: import_rows fk_rails_13e503c4a1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_rows
    ADD CONSTRAINT fk_rails_13e503c4a1 FOREIGN KEY (import_id) REFERENCES public.imports(id);


--
-- Name: debug_log_entries fk_rails_17033e39d3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.debug_log_entries
    ADD CONSTRAINT fk_rails_17033e39d3 FOREIGN KEY (account_provider_id) REFERENCES public.account_providers(id) ON DELETE SET NULL;


--
-- Name: binance_accounts fk_rails_1cdb361f7b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.binance_accounts
    ADD CONSTRAINT fk_rails_1cdb361f7b FOREIGN KEY (binance_item_id) REFERENCES public.binance_items(id);


--
-- Name: simplefin_items fk_rails_22288b4a2f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.simplefin_items
    ADD CONSTRAINT fk_rails_22288b4a2f FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: categories fk_rails_22ababf336; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.categories
    ADD CONSTRAINT fk_rails_22ababf336 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: sharesight_accounts fk_rails_246f7d796e; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_accounts
    ADD CONSTRAINT fk_rails_246f7d796e FOREIGN KEY (sharesight_item_id) REFERENCES public.sharesight_items(id);


--
-- Name: goal_pledges fk_rails_256a3eff2d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_pledges
    ADD CONSTRAINT fk_rails_256a3eff2d FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE RESTRICT;


--
-- Name: family_exports fk_rails_25cf4f133b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_exports
    ADD CONSTRAINT fk_rails_25cf4f133b FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_transactions fk_rails_27688da21f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT fk_rails_27688da21f FOREIGN KEY (category_id) REFERENCES public.categories(id) ON DELETE SET NULL;


--
-- Name: impersonation_sessions fk_rails_2b92af2e4a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.impersonation_sessions
    ADD CONSTRAINT fk_rails_2b92af2e4a FOREIGN KEY (impersonator_id) REFERENCES public.users(id);


--
-- Name: import_source_mappings fk_rails_2c9efa6426; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_source_mappings
    ADD CONSTRAINT fk_rails_2c9efa6426 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: goal_accounts fk_rails_2d65f785f4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_accounts
    ADD CONSTRAINT fk_rails_2d65f785f4 FOREIGN KEY (goal_id) REFERENCES public.goals(id) ON DELETE CASCADE;


--
-- Name: rejected_transfers fk_rails_2da6f89959; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rejected_transfers
    ADD CONSTRAINT fk_rails_2da6f89959 FOREIGN KEY (outflow_transaction_id) REFERENCES public.transactions(id) ON DELETE CASCADE;


--
-- Name: impersonation_session_logs fk_rails_2ea2f2adc5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.impersonation_session_logs
    ADD CONSTRAINT fk_rails_2ea2f2adc5 FOREIGN KEY (impersonation_session_id) REFERENCES public.impersonation_sessions(id);


--
-- Name: api_keys fk_rails_32c28d0dc2; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT fk_rails_32c28d0dc2 FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: financekit_accounts fk_rails_339e198090; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_accounts
    ADD CONSTRAINT fk_rails_339e198090 FOREIGN KEY (financekit_item_id) REFERENCES public.financekit_items(id);


--
-- Name: users fk_rails_33a7580ab9; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT fk_rails_33a7580ab9 FOREIGN KEY (last_viewed_chat_id) REFERENCES public.chats(id);


--
-- Name: coinstats_accounts fk_rails_34f42b2083; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinstats_accounts
    ADD CONSTRAINT fk_rails_34f42b2083 FOREIGN KEY (coinstats_item_id) REFERENCES public.coinstats_items(id);


--
-- Name: accounts fk_rails_363bf5a48d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT fk_rails_363bf5a48d FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: financekit_conflicts fk_rails_37419f4668; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_conflicts
    ADD CONSTRAINT fk_rails_37419f4668 FOREIGN KEY (resolved_by_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: sharesight_items fk_rails_379c4dccdf; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_items
    ADD CONSTRAINT fk_rails_379c4dccdf FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: entries fk_rails_37a3feaeb6; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.entries
    ADD CONSTRAINT fk_rails_37a3feaeb6 FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: accounts fk_rails_37ced7af95; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT fk_rails_37ced7af95 FOREIGN KEY (owner_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: push_deliveries fk_rails_38aa23a588; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.push_deliveries
    ADD CONSTRAINT fk_rails_38aa23a588 FOREIGN KEY (insight_id) REFERENCES public.insights(id);


--
-- Name: financekit_conflicts fk_rails_3b5bd55245; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_conflicts
    ADD CONSTRAINT fk_rails_3b5bd55245 FOREIGN KEY (financekit_item_id) REFERENCES public.financekit_items(id);


--
-- Name: security_classification_proposals fk_rails_3c690bb231; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_classification_proposals
    ADD CONSTRAINT fk_rails_3c690bb231 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: account_shares fk_rails_3dfc6c1e60; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_shares
    ADD CONSTRAINT fk_rails_3dfc6c1e60 FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: monobank_accounts fk_rails_3e003389a4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.monobank_accounts
    ADD CONSTRAINT fk_rails_3e003389a4 FOREIGN KEY (monobank_item_id) REFERENCES public.monobank_items(id);


--
-- Name: transactions fk_rails_3e4f7da228; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transactions
    ADD CONSTRAINT fk_rails_3e4f7da228 FOREIGN KEY (merchant_id) REFERENCES public.merchants(id);


--
-- Name: holding_lot_disposals fk_rails_3f6a1bcd78; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lot_disposals
    ADD CONSTRAINT fk_rails_3f6a1bcd78 FOREIGN KEY (lot_source_entry_id) REFERENCES public.entries(id) ON DELETE SET NULL;


--
-- Name: recurring_occurrences fk_rails_3ff1b6b435; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_occurrences
    ADD CONSTRAINT fk_rails_3ff1b6b435 FOREIGN KEY (recurring_transaction_id) REFERENCES public.recurring_transactions(id) ON DELETE CASCADE;


--
-- Name: coinbase_accounts fk_rails_409097c9ea; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinbase_accounts
    ADD CONSTRAINT fk_rails_409097c9ea FOREIGN KEY (coinbase_item_id) REFERENCES public.coinbase_items(id);


--
-- Name: trading212_accounts fk_rails_41810a6894; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trading212_accounts
    ADD CONSTRAINT fk_rails_41810a6894 FOREIGN KEY (trading212_item_id) REFERENCES public.trading212_items(id);


--
-- Name: holding_lot_disposals fk_rails_43718c25cc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lot_disposals
    ADD CONSTRAINT fk_rails_43718c25cc FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: push_subscriptions fk_rails_43d43720fc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.push_subscriptions
    ADD CONSTRAINT fk_rails_43d43720fc FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: enable_banking_accounts fk_rails_4501cd26dd; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.enable_banking_accounts
    ADD CONSTRAINT fk_rails_4501cd26dd FOREIGN KEY (enable_banking_item_id) REFERENCES public.enable_banking_items(id);


--
-- Name: invitations fk_rails_466d8d37e1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitations
    ADD CONSTRAINT fk_rails_466d8d37e1 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_transactions fk_rails_47392acc21; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT fk_rails_47392acc21 FOREIGN KEY (replaced_by_id) REFERENCES public.recurring_transactions(id) ON DELETE SET NULL;


--
-- Name: financekit_transactions fk_rails_4a495e12ba; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_transactions
    ADD CONSTRAINT fk_rails_4a495e12ba FOREIGN KEY (financekit_account_lineage_id) REFERENCES public.financekit_account_lineages(id);


--
-- Name: binance_items fk_rails_4b6850576f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.binance_items
    ADD CONSTRAINT fk_rails_4b6850576f FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: financekit_items fk_rails_4dcc81183f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_items
    ADD CONSTRAINT fk_rails_4dcc81183f FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: retirement_plan_accounts fk_rails_4eb46e35cb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plan_accounts
    ADD CONSTRAINT fk_rails_4eb46e35cb FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: sharesight_accounts fk_rails_54b234a0d5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_accounts
    ADD CONSTRAINT fk_rails_54b234a0d5 FOREIGN KEY (dividend_account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: goals fk_rails_54e7bcb021; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goals
    ADD CONSTRAINT fk_rails_54e7bcb021 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: ai_generation_run_items fk_rails_55a07ab8a3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_generation_run_items
    ADD CONSTRAINT fk_rails_55a07ab8a3 FOREIGN KEY (run_id) REFERENCES public.ai_generation_runs(id) ON DELETE CASCADE;


--
-- Name: budget_shares fk_rails_58203c2479; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budget_shares
    ADD CONSTRAINT fk_rails_58203c2479 FOREIGN KEY (owner_id) REFERENCES public.users(id);


--
-- Name: financekit_balance_observations fk_rails_5846a5e706; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_balance_observations
    ADD CONSTRAINT fk_rails_5846a5e706 FOREIGN KEY (financekit_account_id) REFERENCES public.financekit_accounts(id) ON DELETE SET NULL;


--
-- Name: financekit_transactions fk_rails_58e1e7189c; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_transactions
    ADD CONSTRAINT fk_rails_58e1e7189c FOREIGN KEY (financekit_account_id) REFERENCES public.financekit_accounts(id) ON DELETE SET NULL;


--
-- Name: ai_comparisons fk_rails_5c8c996976; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_comparisons
    ADD CONSTRAINT fk_rails_5c8c996976 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: security_audit_logs fk_rails_5cd2603ea1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_audit_logs
    ADD CONSTRAINT fk_rails_5cd2603ea1 FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: lunchflow_items fk_rails_5d7e129030; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lunchflow_items
    ADD CONSTRAINT fk_rails_5d7e129030 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: account_providers fk_rails_5dd7c0e0b5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_providers
    ADD CONSTRAINT fk_rails_5dd7c0e0b5 FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: weekly_cleanup_runs fk_rails_5e12e3bfe5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.weekly_cleanup_runs
    ADD CONSTRAINT fk_rails_5e12e3bfe5 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: onchain_wallet_accounts fk_rails_5e50a6480a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.onchain_wallet_accounts
    ADD CONSTRAINT fk_rails_5e50a6480a FOREIGN KEY (onchain_wallet_item_id) REFERENCES public.onchain_wallet_items(id);


--
-- Name: rule_conditions fk_rails_5f51cc0bd1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_conditions
    ADD CONSTRAINT fk_rails_5f51cc0bd1 FOREIGN KEY (rule_id) REFERENCES public.rules(id);


--
-- Name: fio_accounts fk_rails_60a687e2e3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.fio_accounts
    ADD CONSTRAINT fk_rails_60a687e2e3 FOREIGN KEY (fio_item_id) REFERENCES public.fio_items(id);


--
-- Name: questrade_items fk_rails_62ebc8c0da; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.questrade_items
    ADD CONSTRAINT fk_rails_62ebc8c0da FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: holdings fk_rails_6410f8b23a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holdings
    ADD CONSTRAINT fk_rails_6410f8b23a FOREIGN KEY (account_provider_id) REFERENCES public.account_providers(id);


--
-- Name: fio_items fk_rails_653f856071; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.fio_items
    ADD CONSTRAINT fk_rails_653f856071 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: monobank_items fk_rails_67f83dd328; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.monobank_items
    ADD CONSTRAINT fk_rails_67f83dd328 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: financekit_conflicts fk_rails_68c74485d4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_conflicts
    ADD CONSTRAINT fk_rails_68c74485d4 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: users fk_rails_68e8c5de71; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT fk_rails_68e8c5de71 FOREIGN KEY (default_account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: truelayer_accounts fk_rails_6a5ff34755; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.truelayer_accounts
    ADD CONSTRAINT fk_rails_6a5ff34755 FOREIGN KEY (truelayer_item_id) REFERENCES public.truelayer_items(id);


--
-- Name: recurring_match_rejections fk_rails_6af28eb717; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_match_rejections
    ADD CONSTRAINT fk_rails_6af28eb717 FOREIGN KEY (entry_id) REFERENCES public.entries(id) ON DELETE CASCADE;


--
-- Name: recurring_transactions fk_rails_6c55f76c0c; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT fk_rails_6c55f76c0c FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: recurring_price_changes fk_rails_6ca56d44ed; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_price_changes
    ADD CONSTRAINT fk_rails_6ca56d44ed FOREIGN KEY (recurring_transaction_id) REFERENCES public.recurring_transactions(id) ON DELETE CASCADE;


--
-- Name: eval_runs fk_rails_6d0bb7db13; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_runs
    ADD CONSTRAINT fk_rails_6d0bb7db13 FOREIGN KEY (eval_dataset_id) REFERENCES public.eval_datasets(id);


--
-- Name: budget_shares fk_rails_6d6f1415b9; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budget_shares
    ADD CONSTRAINT fk_rails_6d6f1415b9 FOREIGN KEY (viewer_id) REFERENCES public.users(id);


--
-- Name: security_classification_proposals fk_rails_6eebde48bb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_classification_proposals
    ADD CONSTRAINT fk_rails_6eebde48bb FOREIGN KEY (security_id) REFERENCES public.securities(id);


--
-- Name: holding_lots fk_rails_6f3c3c5218; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lots
    ADD CONSTRAINT fk_rails_6f3c3c5218 FOREIGN KEY (security_id) REFERENCES public.securities(id) ON DELETE CASCADE;


--
-- Name: trading212_items fk_rails_7010d251c5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trading212_items
    ADD CONSTRAINT fk_rails_7010d251c5 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_occurrences fk_rails_707b2f1f86; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_occurrences
    ADD CONSTRAINT fk_rails_707b2f1f86 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: llm_usages fk_rails_70d4e2ae94; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.llm_usages
    ADD CONSTRAINT fk_rails_70d4e2ae94 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: oauth_access_tokens fk_rails_732cb83ab7; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_access_tokens
    ADD CONSTRAINT fk_rails_732cb83ab7 FOREIGN KEY (application_id) REFERENCES public.oauth_applications(id);


--
-- Name: sessions fk_rails_738834d772; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT fk_rails_738834d772 FOREIGN KEY (active_impersonator_session_id) REFERENCES public.impersonation_sessions(id) ON DELETE SET NULL;


--
-- Name: account_statements fk_rails_73f2928a43; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_statements
    ADD CONSTRAINT fk_rails_73f2928a43 FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: invitations fk_rails_7480156672; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitations
    ADD CONSTRAINT fk_rails_7480156672 FOREIGN KEY (inviter_id) REFERENCES public.users(id);


--
-- Name: trade_republic_items fk_rails_74b90202b1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trade_republic_items
    ADD CONSTRAINT fk_rails_74b90202b1 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: sessions fk_rails_758836b4f0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT fk_rails_758836b4f0 FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: trades fk_rails_75f2358e57; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trades
    ADD CONSTRAINT fk_rails_75f2358e57 FOREIGN KEY (lot_source_entry_id) REFERENCES public.entries(id) ON DELETE SET NULL;


--
-- Name: trade_republic_accounts fk_rails_774219c4e8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trade_republic_accounts
    ADD CONSTRAINT fk_rails_774219c4e8 FOREIGN KEY (trade_republic_item_id) REFERENCES public.trade_republic_items(id);


--
-- Name: weekly_cleanup_runs fk_rails_79bb84c751; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.weekly_cleanup_runs
    ADD CONSTRAINT fk_rails_79bb84c751 FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: retirement_plan_streams fk_rails_8008abe9fb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plan_streams
    ADD CONSTRAINT fk_rails_8008abe9fb FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: account_statements fk_rails_801a7bb04f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_statements
    ADD CONSTRAINT fk_rails_801a7bb04f FOREIGN KEY (uploader_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: goal_pledges fk_rails_833b9f7852; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_pledges
    ADD CONSTRAINT fk_rails_833b9f7852 FOREIGN KEY (matched_transaction_id) REFERENCES public.transactions(id) ON DELETE SET NULL;


--
-- Name: budget_categories fk_rails_83cbbb6bcc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budget_categories
    ADD CONSTRAINT fk_rails_83cbbb6bcc FOREIGN KEY (category_id) REFERENCES public.categories(id);


--
-- Name: accounts fk_rails_86697e7a91; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT fk_rails_86697e7a91 FOREIGN KEY (import_id) REFERENCES public.imports(id);


--
-- Name: transactions fk_rails_86d9416874; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transactions
    ADD CONSTRAINT fk_rails_86d9416874 FOREIGN KEY (transfer_id) REFERENCES public.transfers(id);


--
-- Name: page_cache_entries fk_rails_871bead7d4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.page_cache_entries
    ADD CONSTRAINT fk_rails_871bead7d4 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: users fk_rails_87dbf420c1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT fk_rails_87dbf420c1 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: truelayer_items fk_rails_8928bf0044; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.truelayer_items
    ADD CONSTRAINT fk_rails_8928bf0044 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: sophtron_accounts fk_rails_89834a6fe7; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sophtron_accounts
    ADD CONSTRAINT fk_rails_89834a6fe7 FOREIGN KEY (sophtron_item_id) REFERENCES public.sophtron_items(id);


--
-- Name: trades fk_rails_89e7d6c7d0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.trades
    ADD CONSTRAINT fk_rails_89e7d6c7d0 FOREIGN KEY (security_id) REFERENCES public.securities(id);


--
-- Name: kraken_accounts fk_rails_8bd55ce583; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.kraken_accounts
    ADD CONSTRAINT fk_rails_8bd55ce583 FOREIGN KEY (kraken_item_id) REFERENCES public.kraken_items(id);


--
-- Name: family_documents fk_rails_8c96cc234e; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_documents
    ADD CONSTRAINT fk_rails_8c96cc234e FOREIGN KEY (uploader_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: lunchflow_accounts fk_rails_8f1fcd8aa3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lunchflow_accounts
    ADD CONSTRAINT fk_rails_8f1fcd8aa3 FOREIGN KEY (lunchflow_item_id) REFERENCES public.lunchflow_items(id);


--
-- Name: account_shares fk_rails_8f21052ce7; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_shares
    ADD CONSTRAINT fk_rails_8f21052ce7 FOREIGN KEY (account_id) REFERENCES public.accounts(id);


--
-- Name: financekit_account_lineages fk_rails_8f8b4cfd1b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_account_lineages
    ADD CONSTRAINT fk_rails_8f8b4cfd1b FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: plaid_accounts fk_rails_8fb63dd78c; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plaid_accounts
    ADD CONSTRAINT fk_rails_8fb63dd78c FOREIGN KEY (plaid_item_id) REFERENCES public.plaid_items(id);


--
-- Name: web_push_subscriptions fk_rails_8fc1f7ca71; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.web_push_subscriptions
    ADD CONSTRAINT fk_rails_8fc1f7ca71 FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: recurrence_rules fk_rails_901ffedde5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurrence_rules
    ADD CONSTRAINT fk_rails_901ffedde5 FOREIGN KEY (recurring_transaction_id) REFERENCES public.recurring_transactions(id) ON DELETE CASCADE;


--
-- Name: properties fk_rails_9208a9ca27; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.properties
    ADD CONSTRAINT fk_rails_9208a9ca27 FOREIGN KEY (cost_tag_id) REFERENCES public.tags(id) ON DELETE SET NULL;


--
-- Name: rule_actions fk_rails_933d41413c; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_actions
    ADD CONSTRAINT fk_rails_933d41413c FOREIGN KEY (rule_id) REFERENCES public.rules(id);


--
-- Name: mercury_accounts fk_rails_934709c5df; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mercury_accounts
    ADD CONSTRAINT fk_rails_934709c5df FOREIGN KEY (mercury_item_id) REFERENCES public.mercury_items(id);


--
-- Name: financekit_transactions fk_rails_9433a58b39; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_transactions
    ADD CONSTRAINT fk_rails_9433a58b39 FOREIGN KEY (entry_id) REFERENCES public.entries(id) ON DELETE SET NULL;


--
-- Name: balances fk_rails_9452e1f8fd; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.balances
    ADD CONSTRAINT fk_rails_9452e1f8fd FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: redbark_items fk_rails_94a41f2319; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.redbark_items
    ADD CONSTRAINT fk_rails_94a41f2319 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: ibkr_accounts fk_rails_957c465857; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ibkr_accounts
    ADD CONSTRAINT fk_rails_957c465857 FOREIGN KEY (ibkr_item_id) REFERENCES public.ibkr_items(id);


--
-- Name: recurring_allocations fk_rails_961a162f6a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_allocations
    ADD CONSTRAINT fk_rails_961a162f6a FOREIGN KEY (recurring_occurrence_id) REFERENCES public.recurring_occurrences(id) ON DELETE CASCADE;


--
-- Name: holding_lots fk_rails_964ce6413b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lots
    ADD CONSTRAINT fk_rails_964ce6413b FOREIGN KEY (origin_security_id) REFERENCES public.securities(id) ON DELETE SET NULL;


--
-- Name: financekit_balance_observations fk_rails_970f6efe29; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_balance_observations
    ADD CONSTRAINT fk_rails_970f6efe29 FOREIGN KEY (financekit_account_lineage_id) REFERENCES public.financekit_account_lineages(id);


--
-- Name: coinspot_accounts fk_rails_9873bf338f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinspot_accounts
    ADD CONSTRAINT fk_rails_9873bf338f FOREIGN KEY (coinspot_item_id) REFERENCES public.coinspot_items(id);


--
-- Name: sharesight_accounts fk_rails_98c4b0cf8b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_accounts
    ADD CONSTRAINT fk_rails_98c4b0cf8b FOREIGN KEY (funding_account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: active_storage_variant_records fk_rails_993965df05; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.active_storage_variant_records
    ADD CONSTRAINT fk_rails_993965df05 FOREIGN KEY (blob_id) REFERENCES public.active_storage_blobs(id);


--
-- Name: retirement_plans fk_rails_9a55f4c610; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plans
    ADD CONSTRAINT fk_rails_9a55f4c610 FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: plaid_items fk_rails_9c72cf4f53; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plaid_items
    ADD CONSTRAINT fk_rails_9c72cf4f53 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: tool_calls fk_rails_9c8daee481; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tool_calls
    ADD CONSTRAINT fk_rails_9c8daee481 FOREIGN KEY (message_id) REFERENCES public.messages(id);


--
-- Name: accounts fk_rails_9d788ddfbc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT fk_rails_9d788ddfbc FOREIGN KEY (plaid_account_id) REFERENCES public.plaid_accounts(id);


--
-- Name: transfers fk_rails_9d957b82f0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transfers
    ADD CONSTRAINT fk_rails_9d957b82f0 FOREIGN KEY (outflow_transaction_id) REFERENCES public.transactions(id) ON DELETE CASCADE;


--
-- Name: enable_banking_items fk_rails_9f61ad61e0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.enable_banking_items
    ADD CONSTRAINT fk_rails_9f61ad61e0 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: taggings fk_rails_9fcd2e236b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.taggings
    ADD CONSTRAINT fk_rails_9fcd2e236b FOREIGN KEY (tag_id) REFERENCES public.tags(id);


--
-- Name: accounts fk_rails_a30ca24798; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.accounts
    ADD CONSTRAINT fk_rails_a30ca24798 FOREIGN KEY (simplefin_account_id) REFERENCES public.simplefin_accounts(id);


--
-- Name: snaptrade_items fk_rails_a34a4871a3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snaptrade_items
    ADD CONSTRAINT fk_rails_a34a4871a3 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: plaid_items fk_rails_a34f116250; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.plaid_items
    ADD CONSTRAINT fk_rails_a34f116250 FOREIGN KEY (owner_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: webauthn_credentials fk_rails_a4355aef77; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.webauthn_credentials
    ADD CONSTRAINT fk_rails_a4355aef77 FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: snaptrade_accounts fk_rails_a5c59ec8bb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.snaptrade_accounts
    ADD CONSTRAINT fk_rails_a5c59ec8bb FOREIGN KEY (snaptrade_item_id) REFERENCES public.snaptrade_items(id);


--
-- Name: budget_categories fk_rails_a928ada795; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budget_categories
    ADD CONSTRAINT fk_rails_a928ada795 FOREIGN KEY (budget_id) REFERENCES public.budgets(id) ON DELETE CASCADE;


--
-- Name: financekit_items fk_rails_aa47580c8f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_items
    ADD CONSTRAINT fk_rails_aa47580c8f FOREIGN KEY (replaces_financekit_item_id) REFERENCES public.financekit_items(id) ON DELETE SET NULL;


--
-- Name: retirement_plan_streams fk_rails_aa5439b776; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.retirement_plan_streams
    ADD CONSTRAINT fk_rails_aa5439b776 FOREIGN KEY (retirement_plan_id) REFERENCES public.retirement_plans(id) ON DELETE CASCADE;


--
-- Name: brex_accounts fk_rails_ab4e0e4ead; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.brex_accounts
    ADD CONSTRAINT fk_rails_ab4e0e4ead FOREIGN KEY (brex_item_id) REFERENCES public.brex_items(id);


--
-- Name: syncs fk_rails_ac338208d1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.syncs
    ADD CONSTRAINT fk_rails_ac338208d1 FOREIGN KEY (parent_id) REFERENCES public.syncs(id);


--
-- Name: holding_lots fk_rails_ae762da026; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lots
    ADD CONSTRAINT fk_rails_ae762da026 FOREIGN KEY (source_entry_id) REFERENCES public.entries(id) ON DELETE CASCADE;


--
-- Name: web_push_subscriptions fk_rails_b006f28dac; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.web_push_subscriptions
    ADD CONSTRAINT fk_rails_b006f28dac FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: entries fk_rails_b244e013b5; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.entries
    ADD CONSTRAINT fk_rails_b244e013b5 FOREIGN KEY (reconciled_by_statement_id) REFERENCES public.account_statements(id) ON DELETE SET NULL;


--
-- Name: financekit_accounts fk_rails_b468b5fa4c; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_accounts
    ADD CONSTRAINT fk_rails_b468b5fa4c FOREIGN KEY (financekit_account_lineage_id) REFERENCES public.financekit_account_lineages(id);


--
-- Name: oauth_access_grants fk_rails_b4b53e07b8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_access_grants
    ADD CONSTRAINT fk_rails_b4b53e07b8 FOREIGN KEY (application_id) REFERENCES public.oauth_applications(id);


--
-- Name: family_documents fk_rails_b5ecae413f; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_documents
    ADD CONSTRAINT fk_rails_b5ecae413f FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: transfers fk_rails_b7f6b2cde7; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.transfers
    ADD CONSTRAINT fk_rails_b7f6b2cde7 FOREIGN KEY (inflow_transaction_id) REFERENCES public.transactions(id) ON DELETE CASCADE;


--
-- Name: questrade_accounts fk_rails_b87c0262ea; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.questrade_accounts
    ADD CONSTRAINT fk_rails_b87c0262ea FOREIGN KEY (questrade_item_id) REFERENCES public.questrade_items(id);


--
-- Name: indexa_capital_accounts fk_rails_bab5d0452b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.indexa_capital_accounts
    ADD CONSTRAINT fk_rails_bab5d0452b FOREIGN KEY (indexa_capital_item_id) REFERENCES public.indexa_capital_items(id);


--
-- Name: holding_lots fk_rails_bb875b7968; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lots
    ADD CONSTRAINT fk_rails_bb875b7968 FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: indexa_capital_items fk_rails_bc63a78aa4; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.indexa_capital_items
    ADD CONSTRAINT fk_rails_bc63a78aa4 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: financekit_conflicts fk_rails_bcdf9748be; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_conflicts
    ADD CONSTRAINT fk_rails_bcdf9748be FOREIGN KEY (financekit_transaction_id) REFERENCES public.financekit_transactions(id) ON DELETE SET NULL;


--
-- Name: recurring_transaction_suggestions fk_rails_bea3502da6; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transaction_suggestions
    ADD CONSTRAINT fk_rails_bea3502da6 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: account_statements fk_rails_c255ad87a3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.account_statements
    ADD CONSTRAINT fk_rails_c255ad87a3 FOREIGN KEY (suggested_account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: kraken_items fk_rails_c3449678b6; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.kraken_items
    ADD CONSTRAINT fk_rails_c3449678b6 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: active_storage_attachments fk_rails_c3b3935057; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.active_storage_attachments
    ADD CONSTRAINT fk_rails_c3b3935057 FOREIGN KEY (blob_id) REFERENCES public.active_storage_blobs(id);


--
-- Name: coinspot_items fk_rails_c51fe5a0dc; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinspot_items
    ADD CONSTRAINT fk_rails_c51fe5a0dc FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_transaction_suggestions fk_rails_c61f00fba3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transaction_suggestions
    ADD CONSTRAINT fk_rails_c61f00fba3 FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: rule_groups fk_rails_c6d78b9a71; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_groups
    ADD CONSTRAINT fk_rails_c6d78b9a71 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_transaction_suggestions fk_rails_c73391bc32; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transaction_suggestions
    ADD CONSTRAINT fk_rails_c73391bc32 FOREIGN KEY (entry_id) REFERENCES public.entries(id) ON DELETE CASCADE;


--
-- Name: tags fk_rails_c7b66bad79; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tags
    ADD CONSTRAINT fk_rails_c7b66bad79 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: eval_results fk_rails_c82ad869ef; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_results
    ADD CONSTRAINT fk_rails_c82ad869ef FOREIGN KEY (eval_sample_id) REFERENCES public.eval_samples(id);


--
-- Name: debug_log_entries fk_rails_c8b25c3bfd; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.debug_log_entries
    ADD CONSTRAINT fk_rails_c8b25c3bfd FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: recurring_price_changes fk_rails_c8efac0508; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_price_changes
    ADD CONSTRAINT fk_rails_c8efac0508 FOREIGN KEY (entry_id) REFERENCES public.entries(id) ON DELETE SET NULL;


--
-- Name: import_sessions fk_rails_ca993637b7; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.import_sessions
    ADD CONSTRAINT fk_rails_ca993637b7 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: holding_lot_disposals fk_rails_cc816e0229; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holding_lot_disposals
    ADD CONSTRAINT fk_rails_cc816e0229 FOREIGN KEY (sale_entry_id) REFERENCES public.entries(id) ON DELETE CASCADE;


--
-- Name: impersonation_sessions fk_rails_cca4e14dea; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.impersonation_sessions
    ADD CONSTRAINT fk_rails_cca4e14dea FOREIGN KEY (impersonated_id) REFERENCES public.users(id);


--
-- Name: ibkr_items fk_rails_cca73920f6; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ibkr_items
    ADD CONSTRAINT fk_rails_cca73920f6 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: holdings fk_rails_cd86ce9d77; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holdings
    ADD CONSTRAINT fk_rails_cd86ce9d77 FOREIGN KEY (security_id) REFERENCES public.securities(id);


--
-- Name: sharesight_accounts fk_rails_ce1bc7725d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sharesight_accounts
    ADD CONSTRAINT fk_rails_ce1bc7725d FOREIGN KEY (settlement_account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: financekit_batches fk_rails_d09f01dbc2; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_batches
    ADD CONSTRAINT fk_rails_d09f01dbc2 FOREIGN KEY (sync_id) REFERENCES public.syncs(id) ON DELETE SET NULL;


--
-- Name: akahu_items fk_rails_d198e3fd1e; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.akahu_items
    ADD CONSTRAINT fk_rails_d198e3fd1e FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: eval_results fk_rails_d1e43bddbb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_results
    ADD CONSTRAINT fk_rails_d1e43bddbb FOREIGN KEY (eval_run_id) REFERENCES public.eval_runs(id);


--
-- Name: budgets fk_rails_d298be5805; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budgets
    ADD CONSTRAINT fk_rails_d298be5805 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: family_documents fk_rails_d2b69b5a92; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_documents
    ADD CONSTRAINT fk_rails_d2b69b5a92 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: debug_log_entries fk_rails_d464a367f0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.debug_log_entries
    ADD CONSTRAINT fk_rails_d464a367f0 FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: security_constituents fk_rails_d546b55721; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_constituents
    ADD CONSTRAINT fk_rails_d546b55721 FOREIGN KEY (security_id) REFERENCES public.securities(id) ON DELETE CASCADE;


--
-- Name: coinstats_items fk_rails_d581dcba42; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.coinstats_items
    ADD CONSTRAINT fk_rails_d581dcba42 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: goal_pledges fk_rails_d5da6aad5d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_pledges
    ADD CONSTRAINT fk_rails_d5da6aad5d FOREIGN KEY (goal_id) REFERENCES public.goals(id) ON DELETE CASCADE;


--
-- Name: subscriptions fk_rails_d8acfbffc8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.subscriptions
    ADD CONSTRAINT fk_rails_d8acfbffc8 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_transactions fk_rails_dc9ca6eb37; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT fk_rails_dc9ca6eb37 FOREIGN KEY (merchant_id) REFERENCES public.merchants(id);


--
-- Name: ai_generation_runs fk_rails_dce19c6e84; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.ai_generation_runs
    ADD CONSTRAINT fk_rails_dce19c6e84 FOREIGN KEY (family_id) REFERENCES public.families(id) ON DELETE CASCADE;


--
-- Name: imports fk_rails_df06a79e75; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.imports
    ADD CONSTRAINT fk_rails_df06a79e75 FOREIGN KEY (source_import_id) REFERENCES public.imports(id) ON DELETE SET NULL;


--
-- Name: financekit_account_lineages fk_rails_e16f8dc68a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_account_lineages
    ADD CONSTRAINT fk_rails_e16f8dc68a FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE SET NULL;


--
-- Name: recurring_transactions fk_rails_e209c15dd3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT fk_rails_e209c15dd3 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: notification_deliveries fk_rails_e2e19750bb; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.notification_deliveries
    ADD CONSTRAINT fk_rails_e2e19750bb FOREIGN KEY (transaction_id) REFERENCES public.transactions(id) ON DELETE CASCADE;


--
-- Name: up_accounts fk_rails_e3250be7be; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.up_accounts
    ADD CONSTRAINT fk_rails_e3250be7be FOREIGN KEY (up_item_id) REFERENCES public.up_items(id);


--
-- Name: rules fk_rails_e4bc52f9b6; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rules
    ADD CONSTRAINT fk_rails_e4bc52f9b6 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: goal_accounts fk_rails_e4c27679ad; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.goal_accounts
    ADD CONSTRAINT fk_rails_e4c27679ad FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE RESTRICT;


--
-- Name: chats fk_rails_e555f43151; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.chats
    ADD CONSTRAINT fk_rails_e555f43151 FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: security_splits fk_rails_e583e32cb1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_splits
    ADD CONSTRAINT fk_rails_e583e32cb1 FOREIGN KEY (security_id) REFERENCES public.securities(id) ON DELETE CASCADE;


--
-- Name: imports fk_rails_e61e27f7d9; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.imports
    ADD CONSTRAINT fk_rails_e61e27f7d9 FOREIGN KEY (account_statement_id) REFERENCES public.account_statements(id);


--
-- Name: budgets fk_rails_e708f32fd8; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.budgets
    ADD CONSTRAINT fk_rails_e708f32fd8 FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: redbark_accounts fk_rails_e72ced6517; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.redbark_accounts
    ADD CONSTRAINT fk_rails_e72ced6517 FOREIGN KEY (redbark_item_id) REFERENCES public.redbark_items(id);


--
-- Name: eval_samples fk_rails_e8e5655e33; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.eval_samples
    ADD CONSTRAINT fk_rails_e8e5655e33 FOREIGN KEY (eval_dataset_id) REFERENCES public.eval_datasets(id);


--
-- Name: recurring_transactions fk_rails_e97ae60042; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transactions
    ADD CONSTRAINT fk_rails_e97ae60042 FOREIGN KEY (destination_account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: merchants fk_rails_ea5781c1b9; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.merchants
    ADD CONSTRAINT fk_rails_ea5781c1b9 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_allocations fk_rails_ea9ffab0b0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_allocations
    ADD CONSTRAINT fk_rails_ea9ffab0b0 FOREIGN KEY (entry_id) REFERENCES public.entries(id) ON DELETE SET NULL;


--
-- Name: insights fk_rails_ecdc52c427; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.insights
    ADD CONSTRAINT fk_rails_ecdc52c427 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: wise_accounts fk_rails_ecf5591142; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.wise_accounts
    ADD CONSTRAINT fk_rails_ecf5591142 FOREIGN KEY (wise_item_id) REFERENCES public.wise_items(id) ON DELETE CASCADE;


--
-- Name: up_items fk_rails_eddac159d3; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.up_items
    ADD CONSTRAINT fk_rails_eddac159d3 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: sso_audit_logs fk_rails_ee372936da; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sso_audit_logs
    ADD CONSTRAINT fk_rails_ee372936da FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: holdings fk_rails_ef2ad271e6; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holdings
    ADD CONSTRAINT fk_rails_ef2ad271e6 FOREIGN KEY (account_id) REFERENCES public.accounts(id) ON DELETE CASCADE;


--
-- Name: financekit_conflicts fk_rails_ef2ed5b370; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.financekit_conflicts
    ADD CONSTRAINT fk_rails_ef2ed5b370 FOREIGN KEY (financekit_account_lineage_id) REFERENCES public.financekit_account_lineages(id) ON DELETE SET NULL;


--
-- Name: recurring_transaction_suggestions fk_rails_f03164bbd0; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_transaction_suggestions
    ADD CONSTRAINT fk_rails_f03164bbd0 FOREIGN KEY (recurring_transaction_id) REFERENCES public.recurring_transactions(id) ON DELETE CASCADE;


--
-- Name: recurring_match_rejections fk_rails_f39643fc8d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_match_rejections
    ADD CONSTRAINT fk_rails_f39643fc8d FOREIGN KEY (recurring_transaction_id) REFERENCES public.recurring_transactions(id) ON DELETE CASCADE;


--
-- Name: mobile_devices fk_rails_f61b19cc7b; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.mobile_devices
    ADD CONSTRAINT fk_rails_f61b19cc7b FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: family_merchant_associations fk_rails_f6ec19d267; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.family_merchant_associations
    ADD CONSTRAINT fk_rails_f6ec19d267 FOREIGN KEY (merchant_id) REFERENCES public.merchants(id);


--
-- Name: notification_deliveries fk_rails_f7ee4fe386; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.notification_deliveries
    ADD CONSTRAINT fk_rails_f7ee4fe386 FOREIGN KEY (rule_id) REFERENCES public.rules(id) ON DELETE CASCADE;


--
-- Name: entries fk_rails_f8a7316f9a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.entries
    ADD CONSTRAINT fk_rails_f8a7316f9a FOREIGN KEY (import_id) REFERENCES public.imports(id);


--
-- Name: brex_items fk_rails_f90f0bab2d; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.brex_items
    ADD CONSTRAINT fk_rails_f90f0bab2d FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: oidc_identities fk_rails_f976bdec82; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oidc_identities
    ADD CONSTRAINT fk_rails_f976bdec82 FOREIGN KEY (user_id) REFERENCES public.users(id);


--
-- Name: rules fk_rails_f991fcf732; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rules
    ADD CONSTRAINT fk_rails_f991fcf732 FOREIGN KEY (rule_group_id) REFERENCES public.rule_groups(id) ON DELETE SET NULL;


--
-- Name: akahu_accounts fk_rails_fa8741294a; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.akahu_accounts
    ADD CONSTRAINT fk_rails_fa8741294a FOREIGN KEY (akahu_item_id) REFERENCES public.akahu_items(id);


--
-- Name: wise_items fk_rails_fb19a55171; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.wise_items
    ADD CONSTRAINT fk_rails_fb19a55171 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: security_prices fk_rails_fb42b7e597; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.security_prices
    ADD CONSTRAINT fk_rails_fb42b7e597 FOREIGN KEY (security_id) REFERENCES public.securities(id);


--
-- Name: rejected_transfers fk_rails_fbdaa55382; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rejected_transfers
    ADD CONSTRAINT fk_rails_fbdaa55382 FOREIGN KEY (inflow_transaction_id) REFERENCES public.transactions(id) ON DELETE CASCADE;


--
-- Name: holdings fk_rails_fce9c5a998; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.holdings
    ADD CONSTRAINT fk_rails_fce9c5a998 FOREIGN KEY (provider_security_id) REFERENCES public.securities(id);


--
-- Name: imports fk_rails_fef4f8a5b1; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.imports
    ADD CONSTRAINT fk_rails_fef4f8a5b1 FOREIGN KEY (family_id) REFERENCES public.families(id);


--
-- Name: recurring_allocations fk_recurring_allocations_currency_matches_occurrence; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.recurring_allocations
    ADD CONSTRAINT fk_recurring_allocations_currency_matches_occurrence FOREIGN KEY (recurring_occurrence_id, currency) REFERENCES public.recurring_occurrences(id, currency) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

\unrestrict IIjmFg5DQQbLJfWTLJsvOWDifjrxOnO8COQ6rpcFsMSV9ywuygHr3LCjIgIUiFm

