# Write compare

Checks that a write ported to Go has exactly the same effects as the Rails
action it replaces. For each case `cmd/writecompare`:

1. puts two copies of the database (`wc_rails`, `wc_go`) back to the same
   snapshot and empties two Redis DBs (one per side);
2. runs the case's setup SQL on both copies;
3. signs in on both sides (`GET /api/v1/me` for the CSRF token and the
   refreshed `_sure_session` cookie), then empties the Redis DBs again so only
   the write's own traces count, and runs the case's `setup_redis` and
   `after_sign_in_sql` (state signing in would refuse or undo);
4. sends the write to Rails, then to Go;
5. compares, after normalizing what is random or depends on the moment:
   - the response: status, content type, `Location`, the cookies set (names
     and attributes, not values) and the body;
   - every row of every public table the request inserted, updated or deleted
     on each copy, plus the sequences;
   - the Sidekiq jobs each side enqueued (queues, scheduled, retry and dead
     sets) and any other Redis key it wrote;
6. prints the differences, times both requests, and exits 1 if any case
   differs.

The database comparison is a comparison of the full state: both copies start
from the same snapshot (checked with a digest before the first case), so equal
changes mean equal tables.

## Pieces

| | |
|---|---|
| `wc.sh` | creates the copies, starts and stops the containers, runs the tool. `./wc.sh` with no argument lists the commands. |
| `snapshot.sql` | installed in each copy by `wc.sh create-dbs`: the snapshot (schema `writecompare`) and the functions that reset to it and list changes. |
| `cases.yml` | the starter cases. |
| `cases-transaction.yml` | transaction writes: update, delete, bulk update, bulk delete, unlock. |
| `cases-catalog.yml` | categories, tags and merchants writes. |
| `cases-account.yml` | account, account sync and sharing, and balance update writes. |
| `cases-household.yml` | `/me`, `/family` (members, invitations, clear_cache), server settings and the family sync writes. |
| `cases-split.yml` | splitting and unsplitting transactions, and `auto_categorize`. |
| `cases-auth.yml` | password change (rate limit, audit log, other sessions), sign out, deactivation and email change writes. |
| `cases-passkey.yml` | passkey options, registration (with the software authenticator) and removal. |
| `webauthn_diff.rb` | runs `cmd/webauthndiff`'s credentials through the webauthn gem (see that command). |
| `cases-transfer.yml` | transfer link/unlink, pending-duplicate merge and dismiss writes, and deleting transfer legs with fees. |
| `cases-bank.yml` | Enable Banking writes: bank connections (create, update, delete, banks, authorize, account set-up), their syncs and unlinking an account. Needs `up-eb` and `-fake-eb` (see [Enable Banking](#enable-banking)). |
| `enable_banking_base_url.rb` | an initializer mounted only into `visst-wc-rails-eb`: points `Provider::EnableBanking::BASE_URL` at `ENABLE_BANKING_BASE_URL`. The app's code is not changed. |
| `frankfurter_base_url.rb` | an initializer mounted only into `visst-wc-rails-rates`: refuses to boot unless `FRANKFURTER_URL` is the fake Frankfurter's `/rails` URL (the app already reads `FRANKFURTER_URL`). The app's code is not changed. |
| `enable_banking_test_key.pem` | an RSA key made for `cases-bank.yml` only (no Enable Banking application knows it): the fixture connection's key, and what the fake checks JWT signatures with. |
| `../cmd/writecompare` | the comparison. |
| `../internal/railsjobs` | enqueues Active Job jobs into Sidekiq as Rails does, for Go write handlers. |

What runs where (all on the docker network of `visst-spike-rails`):

| | Address | Database | Redis |
|---|---|---|---|
| `visst-wc-rails` (Rails under comparison, no Sidekiq worker) | localhost:33010 | `wc_rails` | DB 2 |
| Go under comparison (`wc.sh go`, on the host) | localhost:33011 | `wc_go` | DB 3 |
| `visst-wc-rails-b` (only during `wc.sh self-check`) | localhost:33011 | `wc_go` | DB 3 |
| `visst-wc-redis-proxy` (socat, Redis has no host port) | localhost:36379 | | → `visst-spike-redis` |
| `visst-wc-rails-eb` (`wc.sh up-eb`, Rails whose Enable Banking calls go to the fake) | localhost:33022 | `RAILS_DB` | `RAILS_REDIS_DB` |
| fake Enable Banking (started by `compare -fake-eb`, on the host) | localhost:33023 | | |
| `visst-wc-rails-rates` (`wc.sh up-rates`, Rails whose Frankfurter calls go to the fake) | localhost:33024 | `RAILS_DB` | `RAILS_REDIS_DB` |
| fake Frankfurter (started by `synccompare -fake-frankfurter`, on the host) | localhost:33025 | | |

Nothing here writes to `visst_spike` or Redis DB 0 (the spike Rails'): the
copies are made with `pg_dump`, and the tool refuses a database without the
snapshot schema and Redis DB 0. The Rails containers take their image and
environment from `visst-spike-rails` (`docker inspect`), with `DATABASE_URL`
and `REDIS_URL` replaced.

## Set up

From `server/`:

```sh
writecompare/wc.sh create-dbs   # wc_rails and wc_go from visst_spike, with the snapshot (about 3 s)
writecompare/wc.sh up           # Redis proxy and visst-wc-rails on :33010
writecompare/wc.sh status
```

`create-dbs` drops and recreates the copies (`WITH (FORCE)`, so a running
`visst-wc-rails` loses its connections and reconnects on the next request).
Run it again to start over from `visst_spike`. `wc.sh down` stops the
containers; the copies stay.

The cookie files hold a signed-in `Cookie` header value. They refer to
session rows in `visst_spike`, which the copies have too. Don't print or
commit them.

## Run

Against the Go API (the normal use, when porting a write):

```sh
writecompare/wc.sh go           # in another terminal: Go on :33011, wc_go, Redis DB 3
writecompare/wc.sh compare -cookie admin=/path/to/cookie -cookie member=/path/to/cookie-member \
  -cases writecompare/cases.yml -run 'tags'
```

`wc.sh go` runs `go run ./cmd/visst-api` with the template Rails' secrets,
`DATABASE_URL` to `wc_go`, `REDIS_URL=redis://localhost:36379/3` and
`RAILS_URL=http://127.0.0.1:9`, an address where nothing listens: a request
Go would pass on to Rails fails with 502 instead of reaching a Rails that
writes somewhere else. The tool says so (`Go answered 502: ...`). If Go is
pointed at a real Rails, a response with Rails' `X-Runtime` header on the Go
side fails the case too. Set `GO_RAILS_URL` for `wc.sh go` only if you know
why.

Checking the tool itself (both sides Rails; starts `visst-wc-rails-b` on
:33011, so stop `wc.sh go` first, and stops it again at the end):

```sh
writecompare/wc.sh self-check -cookie admin=/path/to/cookie -cookie member=/path/to/cookie-member
```

All cases must pass, the sabotage ones included (they expect a difference).
Add `-repeat 10` to look for flaky normalization.

Useful flags (`go run ./cmd/writecompare -h` for all): `-run REGEXP` picks
cases by name, `-show` prints every case's effects (on the Rails side) even
when they match, which is the quickest way to see what a Rails write does;
`-repeat N`; `-max-diffs 0`; `-slack` (see below).

## Cases

YAML (or JSON) with a list under `cases:`:

```yaml
cases:
  - name: "tags: create (admin)"          # required, unique is kinder
    cookie: admin                         # a -cookie name, or a file path relative to this file
    method: POST
    path: /api/v1/tags
    body: { name: Groceries, color: "#4da568" }   # sent as JSON; a string is sent as it is
    headers: { Accept-Language: sv }      # optional extra headers ("" sends an empty one)
    drop_cookies: [session_token]         # optional: cookies left out of the write (after signing in)
    setup_sql: |                          # optional, runs on both copies after the reset
      UPDATE families SET name = 'X' WHERE id = '0b631e3a-088a-52b3-a227-d61eba1c12fd';
    after_sign_in_sql: UPDATE sessions SET updated_at = now() - interval '31 days'  # optional, runs after signing in
    setup_redis: [[SET, "rate-limit:api/v1/me:USER_ID", "10", EX, "60"]]       # optional, Redis commands after signing in
    bcrypt_passwords: ["NewPassw0rd!"]    # optional: passwords bcrypt digests are named by
    ignore_columns: [tags.color]          # optional: table.column left out of the row comparison
    ignore_body: [color, items[].token]   # optional: response body paths left out
    ignore_paths: ["response set-cookie _sure_session", "db syncs[*].window_start_date"]
    compare_cache: false                  # optional: fail on Rails.cache differences too
    before:                               # optional: requests sent first on each side, cookies carried on
      - { method: POST, path: /api/v1/me/passkeys/options, body: { password: "..." } }
    credential: { key: rs256 }            # optional: body.credential from the software authenticator
    challenge_from: 0                     # optional: which before step's options.challenge to sign for
```

`before` steps run after signing in (and after the Redis DBs are emptied),
with the same CSRF token and the cookies each response set, so a two-step
flow such as a passkey registration (options stores a challenge in the
session, create consumes it) runs on each side with that side's own
challenge. Their database and Redis effects count with the write's, the
timestamp window starts with the first step, and their statuses are compared
as `before[i] response status`. `credential` (on a case or a step) replaces
`body.credential` with a credential built by `internal/webauthn/webauthntest`
for the challenge of step `challenge_from`, or of the last step that answered
with `options.challenge`; its fields (key type, origin, rp id, flags,
format, credential id, sign count, transports, ...) are in `Spec`. Keys come
from a seed, so both sides get the same credential id and public key. Cases
without these fields run as before.

Ignore only what is random in Rails itself (`Tag::COLORS.sample` when no
color is given is the example in `cases.yml`) and say why in a comment.
`ignore_paths` takes the paths exactly as the output prints them, `*` for any
text, and drops everything under a matched path.

Every case starts from the snapshot, so cases are independent and can be in
any order. Use setup SQL to build the state a case needs (a second tag, a
locked transaction, a pending sync). Rows it inserts are part of the state
before the request: their UUIDs stay as they are in the output.

Fields for testing the tool only: `go_body` replaces the body on the Go side,
`go_setup_sql` runs extra SQL on the Go copy, `expect_different: true` makes
the case pass only when a difference is found.

To change the data every case starts from: `wc.sh create-dbs`, change both
copies alike (psql into `wc_rails` and `wc_go`), then
`wc.sh snapshot --keep-changes`. Plain `wc.sh snapshot` first resets each
copy to its current snapshot, so a case's leftovers are never baked in.

## Enable Banking

Writes that call Enable Banking are compared against a fake API that both
sides call, so a case also compares what each side sent. `wc.sh up-eb`
starts `visst-wc-rails-eb` (:33022) with `enable_banking_base_url.rb`
mounted as an initializer and `ENABLE_BANKING_BASE_URL` set to
`http://host.docker.internal:33023/rails`; `wc.sh go` sets Go's to
`http://127.0.0.1:33023/go` (`GO_ENABLE_BANKING_BASE_URL` overrides it), so
without the fake Go's calls fail rather than reach the real API. Then:

```sh
RAILS_PORT=33022 writecompare/wc.sh compare -cookie admin=... -cookie member=... \
  -fake-eb 127.0.0.1:33023 -cases writecompare/cases-bank.yml
```

A case lists the fake's answers under `enable_banking:`; each side gets its
own copy, and a request takes the first unused answer with its method and
path (`status` defaults to 200, `body` is sent as JSON or, as a string, as
it is, `headers` replace the JSON content type). A request no answer matches
gets a 404. A case with `enable_banking:` and no `-fake-eb` is an error;
without `-fake-eb` nothing changes for other case files.

Every request the fake received is compared, in order, as
`enable_banking[i] ...`: method, path and query, the headers (not the ones
that depend on the HTTP client: `Accept-Encoding`, `Connection`,
`Content-Length`, `Host`, `Transfer-Encoding`), the JWT's header and claims
(`iat` as `<now>`, `exp - iat`, and whether it is signed RS256 by the test
key), and the body. In the body an OAuth state becomes
`next-<random 43>` (it is random) and `access.valid_until` becomes how far
it is from when the fake received it, in minutes, and its zone offset.
The bearer token itself is never printed.

The fixture connection's key is the test key encrypted as Rails stores it;
to make another ciphertext, encrypt it with `EnableBankingItem` in the
Rails container (`rails runner`) and paste the result into the setup SQL.

## Reading the output

```
PASS  tags: create (admin)
      rails 4ms · go 5ms · reset+setup+sign-in 30ms · case 54ms
FAIL  sabotage: Go gets another family name
      differences:
        body.name
            rails: "The Renamed Family"
            go:    "Not The Same Family"
        db families[0b631e3a-088a-52b3-a227-d61eba1c12fd].name
            rails: "The Dylan Family" → "The Renamed Family"
            go:    "The Dylan Family" → "Not The Same Family"
```

Paths:

- `response status`, `response content-type`, `response location`,
  `response set-cookie NAME` (attributes only: path, httponly, secure,
  samesite, whether it expires; `deleted` for a removed cookie);
- `body.a.b[0].c`: the JSON body, one line per leaf (`body` alone for an
  empty or non-JSON body);
- `db TABLE[KEY]`: `inserted` or `deleted`, then for an insert one line per
  column, for an update `before → after` per changed column (into JSON
  columns, per changed leaf). KEY is the primary key (columns joined by `,`);
- `db sequence NAME`: a sequence that moved;
- `sidekiq queues`, `sidekiq queue:NAME[i]` (the job class, then its payload
  per leaf, newest first as Sidekiq keeps the list), `sidekiq schedule[i]`
  with `... at` (run time), `sidekiq retry[i]`, `sidekiq dead[i]`;
- `redis KEY`: any other key the write left (type, value, `(expires)` if it
  has a TTL);
- `rails.cache KEY`: a Rails.cache entry (see below).

`(missing)` means that side has no such line. A row or job only one side has
is shown by its first line only.

## Normalization

Applied to both sides the same way, so what is left is a real difference:

- **New UUIDs** become `<uuid:N>`. A UUID is new when it is not anywhere in
  the snapshot (`writecompare.snapshot_uuids()`: every UUID in every column,
  JSON and text included) or in the rows the setup SQL wrote. They are
  numbered in the order the effects are walked: changed rows (tables by name,
  rows by their content with new UUIDs blanked), then jobs, then the
  response. So a tag inserted with id `<uuid:1>` is `<uuid:1>` in the
  response and in a job's GlobalID too, and a body that names the wrong new
  record shows up.
- **Timestamps within the request** (from sending it to the end of the
  response, widened by `-slack`, 2 s by default, for clock differences between
  the host and the containers) become `<now>`: `created_at`, `updated_at`,
  `locked_attributes` stamps, Active Job's `enqueued_at`. Strings in ISO 8601
  or Postgres' form, in any zone, anywhere (columns, JSON, body).
- **Timestamps computed from now** (in a changed column or a job, later than
  the request, within 400 days, with a fraction of a second, which
  date-derived times don't have) become `<now+DURATION>`, the duration from
  when the request was sent truncated to whole seconds (`set(wait: 30.seconds)`
  gives `<now+30s>`). The response gets the same label for the same instant (to
  the millisecond). Times from dates (`2027-01-10T00:05:00Z`) stay as they are.
- **Encrypted columns** (Active Record encryption, random IV) become
  `<encrypted random: plaintext>` or `<encrypted deterministic: plaintext>`,
  so a Go write that encrypts in the other mode, or not at all, differs.
- **Encrypted binary values** (Rails writes an `e` header for a string that
  is not UTF-8, such as a request header) show the encoding:
  `<encrypted random ASCII-8BIT: plaintext>`.
- **bcrypt digests** (`has_secure_password`, random salt) become
  `<bcrypt $2a$12$ of "password">` for the case's `bcrypt_passwords` the
  digest matches, else `<bcrypt $2a$12$ of an unknown password>`: version,
  cost and password compare, the salt does not.
- **Numbers** compare by value (`10.0` and `10`).
- **Sidekiq**: `jid`, `created_at` and `enqueued_at` (Sidekiq's milliseconds)
  become placeholders, and a non-null `provider_job_id`. Active Job's
  `job_id` is a new UUID, so it is `<uuid:N>`.

Not normalized, on purpose: row order in response arrays, dates,
`locale`/`timezone` of jobs, cookie attributes, sequence values, the order of
jobs in a queue.

No table is ignored. Signing in (`GET /api/v1/me`) wrote nothing to the
database with Rails, and the session row's `updated_at` is compared like any
other column.

**Rails.cache** entries (Redis strings starting with Rails' cache format
marker `\x00\x11`) are listed as differences but don't fail a case unless it
sets `compare_cache: true`. Rails fills the cache while rendering (dashboard
totals, settings), Go doesn't use it, so these would always differ for reads
done inside a write; what matters for a write is the invalidation, which Rails
does by touching rows (`updated_at`, compared) or by deleting keys, which an
empty cache can't show. A write that uses the cache for its own logic
(`AccountLogoFetchJob.perform_paced` claims slots with `Rails.cache.write`)
needs `compare_cache: true`. Values aren't decoded (Marshal); only the keys
are compared.

## Not compared

- **Action Cable broadcasts** (Redis pub/sub, not stored; channel prefix
  `sure_production` on the same Redis server for every DB). Writes broadcast
  from sync jobs, not from the API actions seen so far.
- **Rails.cache values** (see above), and in-process caches of either server.
- **Active Storage files** (the Disk service writes under `/rails/storage` in
  the container): blobs and attachments rows are compared, the bytes are not.
- **Emails, HTTP calls to providers, logs**: emails sent with `deliver_later`
  are jobs (`ActionMailer::MailDeliveryJob`) and compared as such;
  `deliver_now` and outbound HTTP are not seen, except Enable Banking calls
  made to the fake (see [Enable Banking](#enable-banking)).
- What happens after the response: no Sidekiq worker runs, so enqueued jobs
  stay in Redis to be compared, but their effects are not compared.
- **Row order** of queries without a full `ORDER BY` is kept the same on both
  copies (the reset reloads tables in snapshot order and analyzes them,
  autovacuum is off for the copies' tables, `create-dbs` analyzes every
  table), so it does not show up as a difference between two Rails; Go has to
  get it right by the same `ORDER BY` as Rails, ties included.

## Reset

`writecompare.reset()` finds the tables that differ from the snapshot
(`EXCEPT ALL` over `to_jsonb` rows, both ways), adds every table referencing
them by foreign key (TRUNCATE needs those in the same statement), truncates
them, inserts the snapshot rows again with `session_replication_role =
replica` (no triggers, no foreign key checks; generated columns left out),
analyzes them and sets every sequence back. The servers stay connected.

Measured on visst_spike (174 tables, 20 MB): finding no change takes about
25 ms; a reset after a tag write (3 tables) 5 ms more; after a family write
(136 tables, since nearly everything references `families`) about 70 ms. A
case takes 40–170 ms end to end (median about 60 ms, two Rails requests
included); 150 cases (`-repeat 10` of the starter file) ran in 12.7 s.

## Jobs

`internal/railsjobs` writes exactly what Rails' `perform_later` writes
(`testdata/captured.jsonl` is Rails' own output, and the tests rebuild it byte
for byte):

```go
jobs.Enqueue(ctx, railsjobs.Job{
	Class: "SyncJob", Queue: "high_priority",
	Args:  []any{railsjobs.Record("Sync", syncID)},
})
```

- Enqueue **after the transaction commits**: `ApplicationJob` sets
  `enqueue_after_transaction_commit`, so Rails pushes on commit and never for a
  rolled-back write.
- `railsjobs.QueueFor(class)` knows every job's `queue_as` (a test checks it
  against `app/jobs`).
- Arguments: `Record(model, id)` (GlobalID), `Hash` (symbol keys unless
  `StringKey`), `Kwargs`, `IndifferentHash`, `Symbol`, `Date`, `time.Time`
  (Ruby Time), `TimeWithZone`, `decimal.Decimal` (BigDecimal), strings,
  numbers, booleans, nil, slices.
- `Locale` and `Timezone` default to `en` and `UTC`, what API requests
  enqueue with; `RunAt` schedules (`set(wait:)` / `set(wait_until:)`).
- Without `REDIS_URL` the API has no jobs client (`Server.jobs` is nil): a
  handler that must enqueue then hands the request to Rails.
- `wc.sh capture-jobs` captures the payloads again from the Rails image (after
  a Rails or Sidekiq upgrade); `wc.sh check-jobs` enqueues one job of every
  argument kind from Go and has Rails load each back and serialize it to the
  same arguments.

Not covered: Sidekiq options on a job class (`SyncAllJob` and
`SyncScheduledItemsJob` use sidekiq-unique-jobs locks; they are cron jobs, no
write enqueues them), Sentry's trace fields (added only with `SENTRY_DSN`),
mailer jobs, and argument types the app doesn't pass (Duration, DateTime,
Module, Range).

What the starter writes enqueue (Rails, captured with `-show`):

| Write | Jobs |
|---|---|
| `PATCH /transactions/{id}` category, name, notes | none |
| `PATCH /transactions/{id}` date or amount | `SyncJob` (high_priority, GlobalID of a new Sync row) unless a joinable sync exists; a future date also schedules `EntryScheduledSyncJob` (low_priority, `[entry_id, account_id]`, at 00:05 on that date in the family's zone) |
| `DELETE /transactions/{id}` | `SyncJob` for the account |
| `PATCH /family`, `POST /tags`, `DELETE /tags/{id}` | none |
| `POST /family/clear_cache` | `DataCacheClearJob` (low_priority, the family) |
| `POST /sync` | `SyncJob` for the family's sync |
| `DELETE /bank_connections/{id}` | `DestroyJob` (low_priority, the EnableBankingItem), after `scheduled_for_deletion` is set |
| `POST /bank_connections/{id}/accounts`, `POST /bank_connections/{id}/sync`, `POST /sync` with `bank_connection_id` or `account_id` | `SyncJob` for the connection's or account's sync (account set-up only when something was linked) |

Every one of these was enqueued with `locale: "en"` and `timezone: "UTC"`.
