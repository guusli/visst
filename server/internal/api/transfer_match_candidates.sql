-- Family::AutoTransferMatchable#transfer_match_candidates_sql as
-- Transaction#transfer_match_candidates runs it for the "match as transfer"
-- dialog: one side fixed by inflow_transaction_id or outflow_transaction_id,
-- rejected pairs included, no window, writer or category conditions. The
-- options that are off are left out. Keep in sync with Rails.
SELECT transfer_match_candidates.inflow_transaction_id, transfer_match_candidates.outflow_transaction_id
FROM (
  SELECT
    inflow_candidates.entryable_id AS inflow_transaction_id,
    outflow_candidates.entryable_id AS outflow_transaction_id,
    ABS(inflow_candidates.date - outflow_candidates.date) AS date_diff,
    0 AS match_rank
  FROM entries inflow_candidates
  JOIN accounts inflow_accounts ON inflow_accounts.id = inflow_candidates.account_id
  JOIN entries outflow_candidates ON (
    outflow_candidates.entryable_type = 'Transaction' AND
    outflow_candidates.excluded = FALSE AND
    outflow_candidates.amount > 0 AND
    outflow_candidates.account_id <> inflow_candidates.account_id AND
    outflow_candidates.date BETWEEN inflow_candidates.date - @date_window::integer AND inflow_candidates.date + @date_window::integer AND
    outflow_candidates.currency = inflow_candidates.currency AND
    outflow_candidates.amount = -inflow_candidates.amount
  )
  JOIN accounts outflow_accounts ON outflow_accounts.id = outflow_candidates.account_id
  JOIN transactions exact_inflow_txns ON exact_inflow_txns.id = inflow_candidates.entryable_id
  JOIN transactions exact_outflow_txns ON exact_outflow_txns.id = outflow_candidates.entryable_id
  LEFT JOIN transfers existing_transfers ON (
    existing_transfers.inflow_transaction_id = inflow_candidates.entryable_id OR
    existing_transfers.outflow_transaction_id = outflow_candidates.entryable_id
  )
  WHERE
    inflow_candidates.entryable_type = 'Transaction' AND
    inflow_candidates.excluded = FALSE AND
    inflow_candidates.amount < 0 AND
    inflow_accounts.family_id = @family_id::uuid AND
    outflow_accounts.family_id = @family_id::uuid AND
    inflow_accounts.status IN ('draft', 'active') AND
    outflow_accounts.status IN ('draft', 'active') AND
    existing_transfers.id IS NULL AND
    (@inflow_transaction_id::uuid IS NULL OR inflow_candidates.entryable_id = @inflow_transaction_id::uuid) AND
    (@outflow_transaction_id::uuid IS NULL OR outflow_candidates.entryable_id = @outflow_transaction_id::uuid)
  UNION ALL
  SELECT
    inflow_candidates.entryable_id AS inflow_transaction_id,
    outflow_candidates.entryable_id AS outflow_transaction_id,
    ABS(inflow_candidates.date - outflow_candidates.date) AS date_diff,
    1 AS match_rank
  FROM entries inflow_candidates
  JOIN accounts inflow_accounts ON inflow_accounts.id = inflow_candidates.account_id
  JOIN entries outflow_candidates ON (
    outflow_candidates.entryable_type = 'Transaction' AND
    outflow_candidates.excluded = FALSE AND
    outflow_candidates.amount > 0 AND
    outflow_candidates.account_id <> inflow_candidates.account_id AND
    outflow_candidates.date BETWEEN inflow_candidates.date - @date_window::integer AND inflow_candidates.date + @date_window::integer AND
    outflow_candidates.currency <> inflow_candidates.currency
  )
  JOIN accounts outflow_accounts ON outflow_accounts.id = outflow_candidates.account_id
  JOIN transactions inflow_txns ON inflow_txns.id = inflow_candidates.entryable_id
  JOIN transactions outflow_txns ON outflow_txns.id = outflow_candidates.entryable_id
  LEFT JOIN exchange_rates direct_rates ON (
    direct_rates.date = outflow_candidates.date AND
    direct_rates.from_currency = outflow_candidates.currency AND
    direct_rates.to_currency = inflow_candidates.currency
  )
  LEFT JOIN exchange_rates outflow_family_rates ON (
    outflow_family_rates.date = outflow_candidates.date AND
    outflow_family_rates.from_currency = outflow_candidates.currency AND
    outflow_family_rates.to_currency = @family_currency::text
  )
  LEFT JOIN exchange_rates inflow_family_rates ON (
    inflow_family_rates.date = outflow_candidates.date AND
    inflow_family_rates.from_currency = inflow_candidates.currency AND
    inflow_family_rates.to_currency = @family_currency::text
  )
  LEFT JOIN transfers existing_transfers ON (
    existing_transfers.inflow_transaction_id = inflow_candidates.entryable_id OR
    existing_transfers.outflow_transaction_id = outflow_candidates.entryable_id
  )
  WHERE
    inflow_candidates.entryable_type = 'Transaction' AND
    inflow_candidates.excluded = FALSE AND
    inflow_candidates.amount < 0 AND
    inflow_accounts.family_id = @family_id::uuid AND
    outflow_accounts.family_id = @family_id::uuid AND
    inflow_accounts.status IN ('draft', 'active') AND
    outflow_accounts.status IN ('draft', 'active') AND
    existing_transfers.id IS NULL AND
    ABS(inflow_candidates.amount / NULLIF(outflow_candidates.amount * COALESCE(
      NULLIF(direct_rates.rate, 0),
      (CASE WHEN outflow_candidates.currency = @family_currency::text THEN 1 ELSE outflow_family_rates.rate END) /
        NULLIF(CASE WHEN inflow_candidates.currency = @family_currency::text THEN 1 ELSE inflow_family_rates.rate END, 0)
    ), 0))
      BETWEEN @lower_exchange_rate_bound::numeric AND @upper_exchange_rate_bound::numeric AND
    (@inflow_transaction_id::uuid IS NULL OR inflow_candidates.entryable_id = @inflow_transaction_id::uuid) AND
    (@outflow_transaction_id::uuid IS NULL OR outflow_candidates.entryable_id = @outflow_transaction_id::uuid)
) transfer_match_candidates
ORDER BY
  transfer_match_candidates.match_rank ASC,
  transfer_match_candidates.date_diff ASC,
  transfer_match_candidates.inflow_transaction_id ASC,
  transfer_match_candidates.outflow_transaction_id ASC
