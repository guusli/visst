# visst API in Go (spike)

Step 6 of the migration plan: a small Go backend that serves a few read
endpoints of `docs/api/openapi.yml` next to Rails, against the same database,
so the two can be compared before anything more moves.

Rails still owns everything else, including sign-in, every write and the
background jobs. Go reads the cookies Rails sets, so one browser session works
against both.

## What it serves

| Endpoint | Notes |
|---|---|
| `GET /api/v1/me` | `csrf_token` comes from the Rails session cookie, and Rails accepts it for writes. `picture_url` is not ported: a user with a profile picture gets a 500. |
| `GET /api/v1/accounts` | |
| `GET /api/v1/dashboard` | Every period preset, custom ranges, the family's month start and time zone. |
| `GET /api/v1/transactions` | Filters, paging (past the last page gives the last page, as Pagy does) and transfer hints. |

## Layout

- `cmd/visst-api`: the server.
- `cmd/compare`: sends the same requests to Rails and Go, reports differences in the JSON and times both.
- `internal/railscompat`: signed and encrypted cookies, CSRF tokens and Active Record encryption, as Rails 8.1 writes them.
- `internal/api`: the handlers, one file per area.
- `db/queries`: SQL for `sqlc`, which generates `internal/store`. `db/schema.sql` is `pg_dump --schema-only` of the Rails schema.
- `internal/api/transfer_candidates.sql`: the transfer-matching SQL from `Family::AutoTransferMatchable`, as Rails renders it for the "Transfer?" hint.

## Run it

Go needs the same `SECRET_KEY_BASE` as Rails, plus the `ACTIVE_RECORD_ENCRYPTION_*` keys if Rails has them set explicitly.

```sh
SECRET_KEY_BASE=... DATABASE_URL=postgres://... SELF_HOSTED=true go run ./cmd/visst-api   # listens on :3001
```

or as a container: `docker build -t visst-go . && docker run -p 3001:3001 -e SECRET_KEY_BASE=... -e DATABASE_URL=... visst-go`.

After changing SQL in `db/queries`, run `sqlc generate`. If the Rails schema changes, dump it to `db/schema.sql` again.

## Compare with Rails

Put a signed-in `Cookie` header value in a file (copy it from the browser), then run:

```sh
go run ./cmd/compare -rails http://localhost:3000 -go http://localhost:3001 \
  -cookie-file cookie.txt -paths compare/paths.txt -repeat 20
```

Numbers compare by value (Ruby's `10.0` equals Go's `10`). `csrf_token` is skipped, because it is random on every request.

## Not ported, or different on purpose

- Rails deletes an expired session when it sees one. Go only refuses it.
- Rails caches the dashboard totals. Go computes them on every request.
- `picture_url` on `/me` (see above).
