-- Account delegates subtype to its accountable (delegated_type), so it is
-- read from the table of the account's type. institution_name falls back to
-- the linked bank account's metadata, as Account#institution_name does.
-- name: ListAccessibleAccounts :many
SELECT
  a.id, a.name, a.accountable_type,
  COALESCE(d.subtype, cc.subtype, l.subtype) AS subtype,
  a.classification,
  a.balance::numeric(19, 4)::text AS balance, a.currency,
  COALESCE(NULLIF(btrim(a.institution_name), ''), bank.institution_name) AS institution_name,
  a.status,
  EXISTS (SELECT 1 FROM account_providers ap WHERE ap.account_id = a.id) AS linked
FROM accounts a
LEFT JOIN depositories d ON a.accountable_type = 'Depository' AND d.id = a.accountable_id
LEFT JOIN credit_cards cc ON a.accountable_type = 'CreditCard' AND cc.id = a.accountable_id
LEFT JOIN loans l ON a.accountable_type = 'Loan' AND l.id = a.accountable_id
LEFT JOIN LATERAL (
  SELECT CASE WHEN jsonb_typeof(eba.institution_metadata) = 'object' AND eba.institution_metadata <> '{}'::jsonb
    THEN COALESCE(eba.institution_metadata ->> 'name', eba.institution_metadata ->> 'aspsp_name', ebi.aspsp_name) END AS institution_name
  FROM account_providers ap
  JOIN enable_banking_accounts eba ON ap.provider_type = 'EnableBankingAccount' AND eba.id = ap.provider_id
  LEFT JOIN enable_banking_items ebi ON ebi.id = eba.enable_banking_item_id
  WHERE ap.account_id = a.id
  ORDER BY ap.created_at
  LIMIT 1
) bank ON true
WHERE a.family_id = @family_id
  AND (
    a.owner_id = @user_id
    OR EXISTS (SELECT 1 FROM account_shares sh WHERE sh.account_id = a.id AND sh.user_id = @user_id)
  )
  AND (
    (NOT @include_inactive::boolean AND a.status IN ('draft', 'active'))
    OR (@include_inactive::boolean AND a.status <> 'pending_deletion')
  )
ORDER BY a.name;
