-- Family::AutoTransferMatchable#transfer_match_candidates_sql with every
-- option bound, as auto_match_transfers! runs it. Keep in sync with Rails.
SELECT transfer_match_candidates.inflow_transaction_id::text, transfer_match_candidates.outflow_transaction_id::text,
  transfer_match_candidates.match_rank
FROM (
  SELECT
    inflow_candidates.entryable_id AS inflow_transaction_id,
    outflow_candidates.entryable_id AS outflow_transaction_id,
    ABS(inflow_candidates.date - outflow_candidates.date) AS date_diff,
    0 AS match_rank,
    rejected_transfers.id AS rejected_transfer_id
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
    (
      existing_transfers.inflow_transaction_id = inflow_candidates.entryable_id OR
      existing_transfers.outflow_transaction_id = outflow_candidates.entryable_id
    ) AND
    NOT (
      @displace_pending_cross_currency::boolean = TRUE AND
      (
        existing_transfers.status = 'pending' AND
        EXISTS (
          SELECT 1
          FROM transactions displaced_inflows
          JOIN entries displaced_inflow_entries ON (
            displaced_inflow_entries.entryable_type = 'Transaction' AND
            displaced_inflow_entries.entryable_id = displaced_inflows.id
          )
          JOIN transactions displaced_outflows ON displaced_outflows.id = existing_transfers.outflow_transaction_id
          JOIN entries displaced_outflow_entries ON (
            displaced_outflow_entries.entryable_type = 'Transaction' AND
            displaced_outflow_entries.entryable_id = displaced_outflows.id
          )
          WHERE
            displaced_inflows.id = existing_transfers.inflow_transaction_id AND
            displaced_inflows.kind = 'standard' AND
            displaced_outflows.kind = 'standard' AND
            displaced_inflow_entries.currency <> displaced_outflow_entries.currency
        ) AND
        NOT EXISTS (
          SELECT 1 FROM transactions displaced_fees
          WHERE displaced_fees.transfer_id = existing_transfers.id
        ) AND
        (existing_transfers.notes IS NULL OR btrim(existing_transfers.notes) = '')
      ) AND
      (
        exact_inflow_txns.category_id IS NULL OR
        exact_outflow_txns.category_id IS NULL OR
        exact_inflow_txns.category_id = exact_outflow_txns.category_id
      )
    )
  )
  LEFT JOIN rejected_transfers ON (
    rejected_transfers.inflow_transaction_id = inflow_candidates.entryable_id AND
    rejected_transfers.outflow_transaction_id = outflow_candidates.entryable_id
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
    (@account_id::uuid IS NULL OR inflow_candidates.account_id = @account_id::uuid OR outflow_candidates.account_id = @account_id::uuid) AND
    (@filter_transaction_ids::boolean = FALSE OR inflow_candidates.entryable_id = ANY (@transaction_ids::uuid[]) OR outflow_candidates.entryable_id = ANY (@transaction_ids::uuid[])) AND
    (@window_start::date IS NULL OR (inflow_candidates.date >= @window_start::date AND outflow_candidates.date >= @window_start::date)) AND
    (@window_end::date IS NULL OR (inflow_candidates.date <= @window_end::date AND outflow_candidates.date <= @window_end::date)) AND
    (@on_or_after::date IS NULL OR inflow_candidates.date >= @on_or_after::date OR outflow_candidates.date >= @on_or_after::date) AND
    (rejected_transfers.id IS NULL) AND
    EXISTS (
      SELECT 1 FROM users writers
      WHERE
        writers.family_id = @family_id::uuid AND
        (inflow_accounts.owner_id IS NULL OR (writers.id = inflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = inflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        ))) AND
        (outflow_accounts.owner_id IS NULL OR (writers.id = outflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = outflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        ))) AND
        ((writers.id = inflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = inflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        )) OR (writers.id = outflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = outflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        )))
    )
  UNION ALL
  SELECT
    inflow_candidates.entryable_id AS inflow_transaction_id,
    outflow_candidates.entryable_id AS outflow_transaction_id,
    ABS(inflow_candidates.date - outflow_candidates.date) AS date_diff,
    1 AS match_rank,
    rejected_transfers.id AS rejected_transfer_id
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
  LEFT JOIN (
    SELECT DISTINCT
      route_outflows.account_id AS outflow_account_id,
      route_inflows.account_id AS inflow_account_id
    FROM transfers confirmed_transfers
    JOIN entries route_outflows ON (
      route_outflows.entryable_type = 'Transaction' AND
      route_outflows.entryable_id = confirmed_transfers.outflow_transaction_id
    )
    JOIN entries route_inflows ON (
      route_inflows.entryable_type = 'Transaction' AND
      route_inflows.entryable_id = confirmed_transfers.inflow_transaction_id
    )
    JOIN accounts route_accounts ON route_accounts.id = route_outflows.account_id
    WHERE
      confirmed_transfers.status = 'confirmed' AND
      route_accounts.family_id = @family_id::uuid
  ) confirmed_routes ON (
    confirmed_routes.outflow_account_id = outflow_candidates.account_id AND
    confirmed_routes.inflow_account_id = inflow_candidates.account_id
  )
  LEFT JOIN transfers existing_transfers ON (
    existing_transfers.inflow_transaction_id = inflow_candidates.entryable_id OR
    existing_transfers.outflow_transaction_id = outflow_candidates.entryable_id
  )
  LEFT JOIN rejected_transfers ON (
    rejected_transfers.inflow_transaction_id = inflow_candidates.entryable_id AND
    rejected_transfers.outflow_transaction_id = outflow_candidates.entryable_id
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
    (@account_id::uuid IS NULL OR inflow_candidates.account_id = @account_id::uuid OR outflow_candidates.account_id = @account_id::uuid) AND
    ABS(inflow_candidates.amount / NULLIF(outflow_candidates.amount * COALESCE(
      NULLIF(direct_rates.rate, 0),
      (CASE WHEN outflow_candidates.currency = @family_currency::text THEN 1 ELSE outflow_family_rates.rate END) /
        NULLIF(CASE WHEN inflow_candidates.currency = @family_currency::text THEN 1 ELSE inflow_family_rates.rate END, 0)
    ), 0))
      BETWEEN @lower_exchange_rate_bound::numeric AND @upper_exchange_rate_bound::numeric AND
    (@filter_transaction_ids::boolean = FALSE OR inflow_candidates.entryable_id = ANY (@transaction_ids::uuid[]) OR outflow_candidates.entryable_id = ANY (@transaction_ids::uuid[])) AND
    (@window_start::date IS NULL OR (inflow_candidates.date >= @window_start::date AND outflow_candidates.date >= @window_start::date)) AND
    (@window_end::date IS NULL OR (inflow_candidates.date <= @window_end::date AND outflow_candidates.date <= @window_end::date)) AND
    (@on_or_after::date IS NULL OR inflow_candidates.date >= @on_or_after::date OR outflow_candidates.date >= @on_or_after::date) AND
    (rejected_transfers.id IS NULL) AND
    (
      (EXISTS (SELECT 1 FROM account_providers WHERE account_providers.account_id = inflow_accounts.id) AND
       EXISTS (SELECT 1 FROM account_providers WHERE account_providers.account_id = outflow_accounts.id)) OR
      confirmed_routes.outflow_account_id IS NOT NULL
    ) AND
    (
      inflow_txns.category_id IS NULL OR
      outflow_txns.category_id IS NULL OR
      inflow_txns.category_id = outflow_txns.category_id
    ) AND
    EXISTS (
      SELECT 1 FROM users writers
      WHERE
        writers.family_id = @family_id::uuid AND
        (inflow_accounts.owner_id IS NULL OR (writers.id = inflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = inflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        ))) AND
        (outflow_accounts.owner_id IS NULL OR (writers.id = outflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = outflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        ))) AND
        ((writers.id = inflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = inflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        )) OR (writers.id = outflow_accounts.owner_id OR EXISTS (
          SELECT 1 FROM account_shares writer_shares
          WHERE writer_shares.account_id = outflow_accounts.id AND writer_shares.user_id = writers.id AND writer_shares.permission = 'full_control'
        )))
    )
) transfer_match_candidates
ORDER BY
  transfer_match_candidates.match_rank ASC,
  transfer_match_candidates.date_diff ASC,
  transfer_match_candidates.inflow_transaction_id ASC,
  transfer_match_candidates.outflow_transaction_id ASC
