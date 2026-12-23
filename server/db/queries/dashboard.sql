-- name: FinanceAccountIDs :many
SELECT a.id
FROM accounts a
WHERE a.family_id = @family_id
  AND (
    a.owner_id = @user_id
    OR EXISTS (
      SELECT 1 FROM account_shares sh
      WHERE sh.account_id = a.id AND sh.user_id = @user_id AND sh.include_in_finances
    )
  );

-- name: FamilyCategories :many
SELECT id, name, color, lucide_icon, parent_id
FROM categories
WHERE family_id = $1;

-- Mirrors IncomeStatement::Totals: reportable transactions in the period,
-- converted to the family currency and grouped by category and direction.
-- name: IncomeStatementTotals :many
SELECT
  c.id AS category_id,
  c.parent_id AS parent_category_id,
  (CASE WHEN t.kind = 'loan_payment' THEN 'expense' WHEN e.amount < 0 THEN 'income' ELSE 'expense' END)::text AS classification,
  COALESCE(ABS(SUM(
    CASE WHEN t.kind = 'loan_payment' THEN ABS(e.amount * fx.rate) ELSE e.amount * fx.rate END
  )), 0)::text AS total
FROM transactions t
JOIN entries e ON e.entryable_id = t.id AND e.entryable_type = 'Transaction'
JOIN accounts a ON a.id = e.account_id
LEFT JOIN categories c ON c.id = t.category_id
CROSS JOIN LATERAL (
  SELECT CASE WHEN e.currency = @currency::text THEN 1 ELSE COALESCE(
    (SELECT r.rate FROM exchange_rates r
      WHERE r.from_currency = e.currency AND r.to_currency = @currency::text AND r.date <= e.date AND r.rate > 0
      ORDER BY r.date DESC LIMIT 1),
    (SELECT r.rate FROM exchange_rates r
      WHERE r.from_currency = e.currency AND r.to_currency = @currency::text AND r.date > e.date AND r.rate > 0
      ORDER BY r.date ASC LIMIT 1)
  ) END AS rate
) fx
WHERE a.family_id = @family_id
  AND a.status IN ('draft', 'active')
  AND a.exclude_from_reports = false
  AND a.id = ANY(@account_ids::uuid[])
  AND NOT (COALESCE(t.extra -> 'enable_banking' ->> 'pending', '') NOT IN ('0', 'f', 'F', 'false', 'FALSE', 'off', 'OFF', ''))
  AND e.date <= @today::date
  AND e.date BETWEEN @start_date::date AND @end_date::date
  AND t.kind NOT IN ('funds_movement', 'one_time', 'cc_payment')
  AND e.excluded = false
GROUP BY c.id, c.parent_id, 3;

-- name: EarliestTransactionDate :one
SELECT min(e.date)::date
FROM entries e
JOIN accounts a ON a.id = e.account_id
WHERE a.family_id = $1 AND e.entryable_type = 'Transaction';

-- name: OldestEntryDate :one
SELECT min(e.date)::date
FROM entries e
JOIN accounts a ON a.id = e.account_id
WHERE a.family_id = $1;
