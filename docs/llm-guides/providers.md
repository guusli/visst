# Provider integration guidance

Read [architecture](architecture.md) first. Enable Banking is the only bank connection;
its pending state lives in `extra["enable_banking"]["pending"]` on the transaction.

## Support diagnostics

When a provider sync/import path encounters a recoverable error, suspicious partial
response or other support-relevant incident, prefer
[`DebugLogEntry.capture`](../../app/models/debug_log_entry.rb) over `Rails.logger.*`
so operators can inspect it in the super-admin `/settings/debug` UI.

- Include `category`, `level`, `message`, `source`, `provider_key` and useful
  structured `metadata`.
- Attach `family` and `account_provider` whenever available so support can filter
  and trace the affected connection. Account/user associations can add context.
- Reserve raw Rails logging for low-value local noise; incidents operators need
  to investigate belong in the debug log.

## Exchange rate providers

Exchange rate providers include
[`Provider::ExchangeRateConcept`](../../app/models/provider/exchange_rate_concept.rb),
which validates their responses: a rate that `ExchangeRate.valid_rate?` rejects
(zero, negative, NaN, infinite or missing) turns a single lookup into a failed
response and is dropped from a series, with a `DebugLogEntry` in the
`exchange_rates` category. Providers do not need their own check. A database
constraint on `exchange_rates.rate` rejects anything that still gets through.
