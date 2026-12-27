# The visst server

One Go process answers the API in [openapi.yml](../docs/api/openapi.yml), serves the built app, runs the background jobs and keeps their schedule. PostgreSQL is all it needs next to it.

It took over from a Rails app, on the same database. That explains the Rails cookie and encryption formats, the shape of some tables, and comments that name a Ruby class: they say what the code has to stay compatible with. The Ruby code is in the git history, at `c54ff2ed1`.

## Layout

- `cmd/visst-api`: the server, and the commands `create-user` and `reset-password`.
- `db`: the schema and its migrations, applied at start. `db/queries` is the SQL that `sqlc generate` turns into `internal/store`.
- `internal/api`: the handlers, one file per area, and the served app.
- `internal/railscompat`: signed and encrypted cookies, CSRF tokens and encrypted columns.
- `internal/webauthn`: passkeys. `webauthntest` is a software authenticator for tests.
- `internal/enablebanking`: the Enable Banking client. `internal/ebimport` imports a connection's accounts, balances and transactions with it.
- `internal/syncs`: what a sync of a family, account or bank connection does.
- `internal/balance`: an account's daily balances.
- `internal/exchangerates`: rates from Frankfurter, imported daily or fetched when one is missing.
- `internal/categorize`: categories for new transactions, from earlier ones and from AI.
- `internal/jobs`: the names and arguments of the jobs. `internal/jobqueue` queues and runs them, `internal/scheduler` queues the ones that run at set times, and `internal/maintenance` has the clean-ups.
- `internal/memcache`: small values with an end time, such as rate limits.

## One process

Rate limits, some locks and the cache are in memory, so run one server per database. Syncs of the same account or connection exclude each other with a PostgreSQL advisory lock.

## Schema changes

Add `db/migrations/<14 digit timestamp>_<what it does>.sql` and run `sqlc generate`. The server applies the files it has not recorded in `schema_migrations`, in one transaction, before it listens. An empty database first gets `db/schema.sql`, the schema as Rails left it.

## Jobs

A job is a row in `go_jobs.jobs`, so it survives a restart. Queue one in the transaction of the change it belongs to with `EnqueueInTx`. A worker holds a job with a lease that it renews; when the process dies, the job is taken again once the lease ends. A job that fails is retried with growing waits, 25 times, and then kept with the status `dead`.

To add one, name it in `internal/jobs`, and register what it does in `internal/jobqueue/jobs_<area>.go`:

```go
Register(JobType{
	Class:   jobs.CleanData,
	Perform: func(ctx context.Context, run *Run) error { ... },
})
```

`Perform` returns `ErrDiscard` when there is nothing left to do, such as when the record is gone. For set times, add it to `internal/scheduler/entries.go`.

An error inside a sync does not fail its job: it is stored on the sync, which the app shows.

| When | What |
|---|---|
| Every hour | Ends syncs that hang |
| Every 15 minutes | Syncs the connections that have their own schedule |
| 03:00 to 04:15 UTC | Cleans old sessions, logs and unused data |
| Daily, at the time in the settings | Syncs everything |
| Monday to Friday, at the time in the settings | Imports exchange rates |

A time the server missed by more than ten minutes is skipped. Opening the app starts the day's sync as well.
