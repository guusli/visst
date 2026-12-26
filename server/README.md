# visst API in Go (spike)

The Go API that is replacing Rails, one endpoint of `docs/api/openapi.yml` at
a time, against the same database.

Go serves what has been ported and passes every other request, writes to the
same paths included, on to Rails (`RAILS_URL`). So the whole app works through
Go while the main address stays on Rails: if Go misbehaves, only the address
that goes through it is affected. Go reads the cookies Rails sets, so one
sign-in works for both.

Go and Rails share the database. Reads from Go cannot change anything, but a
ported write can: take a backup (`docker compose run --rm backup create`)
before using one, and compare it with Rails first.

## What it serves

| Endpoint | Notes |
|---|---|
| `GET /api/v1/me` | `csrf_token` comes from the Rails session cookie, and Rails accepts it for writes. `picture_url` is not ported: for a user with a profile picture, Rails answers. |
| `GET /api/v1/accounts` | |
| `GET /api/v1/dashboard` | Every period preset, custom ranges, the family's month start and time zone. |
| `GET /api/v1/transactions` | Filters, paging (past the last page gives the last page, as Pagy does) and transfer hints. |
| `GET /api/v1/tags`, `GET /api/v1/categories`, `GET /api/v1/me/passkeys` | |
| `GET /api/v1/merchants` | Own, assigned and recently unlinked merchants, with `removed_ids`. |
| `GET /api/v1/family` | Invitation links are built from the request's host the way Rails does. Rails answers when a member has a profile picture, when the family's time zone is not in the usual list, when `SMTP_ADDRESS` is set on a self-hosted server (whether invitations are emailed) and for a request with a `Forwarded` header. The time zone list is Rails' for its image's tzdata: regenerate `internal/api/family_options.go` from Rails' answer when that changes. |
| `GET /api/v1/server_settings` | Reads the settings table as rails-settings-cached does, with the same environment overrides. |
| `GET /api/v1/sync` | The family's sync. Rails answers with `account_id` or `bank_connection_id`, and when AutoSync would start a sync first. |
| `GET /api/v1/transactions/{id}` | The details, with split, transfer, tags, attachments (metadata only) and possible duplicate. An id with a format suffix (`.json`) goes to Rails. |
| `GET /api/v1/transactions/{id}/duplicate_candidates` | |
| `GET /api/v1/transactions/{id}/transfer_candidates` | The dialog's matching SQL is `internal/api/transfer_match_candidates.sql`. |
| `GET /api/v1/transactions/uncategorized` | Transactions on the same date are ordered newest-created first; Rails leaves their order to Postgres. So in a group of more than 100, which same-day transactions at the cut-off fall in the first 100 can differ from Rails; the rest come in the next request either way. A `skip` too big for a 64-bit integer goes to Rails, which fails on it. |
| `GET /api/v1/accounts/{id}` | An id with a dot (`/accounts/{id}.json`) goes to Rails, which reads the dot as a format. |
| `GET /api/v1/accounts/{id}/balances` | Every period preset and custom ranges, daily, weekly or monthly as Rails picks. |
| `GET /api/v1/accounts/{account_id}/balance_updates` | Paging as for transactions. |
| `GET /api/v1/accounts/{account_id}/sharing` | |
| `GET /api/v1/bank_connections` | `callback_url` is built from the request as Rails builds it (`RAILS_ASSUME_SSL`, `X-Forwarded-Host`, `X-Forwarded-Proto`). Rails answers a request with a `Forwarded` header, and sync stats whose errors Go cannot spell as Ruby would. |
| `PATCH`/`PUT /api/v1/transactions/{id}` | Transaction::UserEdit: field locks with family-zone stamps, `user_modified`, tag add/remove, category usage and AI/Bayes claim supersession, kind from `one_time`, the auto-excluded mark and Rails' dirty-tracking quirks around it. SyncJob when balances change (or joins/flags an existing sync), EntryScheduledSyncJob for a future date. Rails answers: dates not in plain `YYYY-MM-DD` form from 1583 (Date.iso8601 takes more), details Go does not render (possible duplicate, profile pictures), no `REDIS_URL`, and excluded with an auto-excluded mark plus tags but no entry change (Rails raises a 500 there). |
| `DELETE /api/v1/transactions/{id}` | Destroys the entry with split parts, taggings, enrichments, rejected and confirmed transfers (releasing the other leg's kind, deleting fee transactions), then syncs the account. Rails answers for transactions with attachments (Active Storage purge). |
| `POST /api/v1/transactions/bulk_update` | Entry.bulk_update! with Rails' saved-changes quirks: with tags, entry field locks are lost and the category lock goes, as in Rails. Same Rails hand-offs as the single update. |
| `POST /api/v1/transactions/bulk_delete` | As delete, per entry; one sync per account in Rails' order. |
| `POST /api/v1/transactions/{id}/unlock` | |
| `PUT`/`DELETE /api/v1/transactions/{id}/split` | Transaction::Split under its locks, through the original or any part: new parts copy the original's merchant, tags, kind, import lock, reconciled status and exchange rate, a chosen category is recorded and locked; changed parts keep their notes and tags; dropped parts go as a delete does. Then the original's account sync (and EntryScheduledSyncJob for a future date). Rails answers when the original's details are left to it (as for `GET`), when its date fails validation, when a dropped part has attachments or a transfer with fees, and for an exchange rate that is not a positive JSON number (Ruby's `Float()` and the validation). |
| `POST /api/v1/transactions/auto_categorize` | The refusals in Rails' order (OpenAI not configured, AI turned off, no categories), then `AutoCategorizeJob` with the ids in the order Rails' query returns them (`internal/api/auto_categorize_ids.sql` is that query). Never calls OpenAI. |
| `PUT /api/v1/transactions/{id}/transfer` | Transaction::TransferLink: confirms the suggested match (validated as pending, within 4 days), links a dialog candidate (`transaction_id`, compared exactly as Rails compares strings) or adds the other side to an account (`account_id`, named "Transfer to ...", user-modified). Leg kinds as `Transfer#confirm!`; `SyncJob` per leg and fee account from the leg's date, `EntryScheduledSyncJob` for a future leg. |
| `DELETE /api/v1/transactions/{id}/transfer` | Rejects the transfer (`RejectedTransfer`, fees deleted, confirmed legs released) and syncs each fee's account, or dismisses the "Transfer?" hint (a `RejectedTransfer` per offered pair). |
| `POST /api/v1/transactions/{id}/merge` | `Transaction#merge_into!`: the merge record in `extra.manual_merge`, the pending category and date unless the booked entry is protected, notes, tags, user-modified, then the pending entry is destroyed. Syncs the booked entry's account from its date before the merge, as Rails does with its stale record. Rails answers when the pending transaction has attachments (they move). |
| `POST /api/v1/transactions/{id}/dismiss_duplicate` | Rails answers a `potential_posted_match` that is present but not an object (it fails on it). |
| `POST /api/v1/categories`, `PATCH`/`DELETE /api/v1/categories/{id}` | Deleting moves the transactions to `replacement_id` or to none, touches their entries and ends automatic category claims; subcategories move to the top level. Rails answers a category with budgets. |
| `POST /api/v1/categories/merge`, `POST /api/v1/categories/defaults` | Default categories get their English names: the API always runs in the default locale. |
| `POST /api/v1/tags`, `PATCH`/`DELETE /api/v1/tags/{id}` | |
| `POST /api/v1/merchants`, `PATCH`/`DELETE /api/v1/merchants/{id}`, `POST /api/v1/merchants/merge` | Changing a bank merchant makes an own copy, deleting one unlinks it, as in Rails. Rails answers for a merchant with an uploaded logo, for deleting one that other rows still reference, and for a website Go does not read as Ruby's `URI.parse` does while Brandfetch is set up. |
| `PATCH /api/v1/accounts/{id}` | Account and accountable (Depository, CreditCard, Loan) attributes, balance (opening anchor or today's valuation, then a sync), owner, sharing and locked attributes. Rails answers a change of `institution_domain` (its logo job is paced through `Rails.cache`), an account with no owner, balance or currency, and any other accountable type. |
| `DELETE /api/v1/accounts/{id}` | Marks the account for deletion and enqueues `DestroyJob`. |
| `POST /api/v1/accounts/{account_id}/sync` | Joins a sync Rails would join, or creates one and enqueues `SyncJob`. Rails answers for a link other than Enable Banking. |
| `PATCH /api/v1/accounts/{account_id}/sharing` | |
| `POST /api/v1/accounts/{account_id}/balance_updates`, `PATCH /api/v1/balance_updates/{id}`, `DELETE /api/v1/balance_updates/{id}` | Dates in strict `YYYY-MM-DD` from 1583; Rails answers other ISO 8601 forms. Rails deletes an entry with child entries. |
| `PATCH /api/v1/me` | Names (encrypted), theme, default period, AI, and a new email address on a self-hosted server that does not require confirmation (`User#initiate_email_change` changes it at once: uniqueness against the encrypted and the plain address, saved after the other changes, as Rails does). Rails answers a new email address when it would email a confirmation (not self-hosted, or `require_email_confirmation`), an address Go cannot downcase or encrypt as Rails does, a user Rails would find invalid as saved, and a user with a profile picture. |
| `PUT /api/v1/me/password` | The `rate_limit` (10 a minute per user) counts in the same Redis counter as Rails (`rate-limit:api/v1/me:USER_ID` in `Rails.cache`, `INCRBY` plus `EXPIRE NX`), so the two count together; a Redis error lets the request through, as Rails' failsafe does. Then the params, User's password validations in Rails' order and messages, the current password checked against the digest as bcrypt-ruby does (first 72 bytes), a cost 12 `$2a$` digest Rails accepts, the `SecurityAuditLog` row (`request.remote_ip` as Rails computes it, address and user agent encrypted as the binary strings Rails holds) and every other session destroyed, in one transaction. Rails answers a digest bcrypt-ruby reads but Go does not (other than `$2a$`, `$2b$`, `$2y$`), a `Client-IP` header or an `X-Forwarded-For` entry that is not a plain IPv4 address, a user Rails would find invalid as saved, and a user with a profile picture. Without `REDIS_URL` Rails answers (its counter is elsewhere). |
| `DELETE /api/v1/session` | Destroys the session (counter cache included) and deletes the `session_token` cookie. |
| `POST /api/v1/me/passkeys/options` | Its `rate_limit` counter (`rate-limit:api/v1/passkeys:password-check:USER_ID`, shared with Rails as for the password change), the password (bcrypt, first 72 bytes; a user without one is refused), `User#ensure_webauthn_id!` under a row lock, then the registration options as the webauthn gem renders them (same keys and order, ES256/PS256/RS256, 300000 ms, excluded credentials in Rails' query order). The challenge goes into the Rails session cookie (`webauthn_registration_challenge`), which Rails reads, and Go reads Rails'. The relying party comes from `WEBAUTHN_RP_ID`, `WEBAUTHN_ALLOWED_ORIGINS` and `APP_DOMAIN` as Rails' initializer reads them; Rails' encrypted credentials can hold them too, which Go cannot read: set the variables. Rails answers a password param that is not a string or boolean and a digest other than `$2a$`, `$2b$`, `$2y$`. Without `REDIS_URL` Rails answers. |
| `POST /api/v1/me/passkeys` | The webauthn gem's registration check as the controller runs it (`internal/webauthn`): attestation statements are not verified (any of the gem's seven formats passes), user presence or verification and verification itself required, origin, rp id hash, challenge, backup flags, the gem's three algorithms, credential id length; the credential's `id` and the base64url COSE key stored as the gem gives them, transports as Rails filters them, a `SecurityAuditLog` row with the address and user agent as binary encrypted strings; the challenge leaves the session unless the rate limit (`password-confirm`) or the password stops the request. Every outcome where Ruby would raise an error the controller does not rescue (a 500 that keeps the challenge) goes to Rails untouched, as do odd inputs Go is not sure Ruby reads alike: a credential that is not an object, non-canonical CBOR, floats, tags, duplicate keys, COSE keys the cose gem might refuse, a `name` that is not a string or boolean, transports given as an object, and the remote IP cases of the password change. `cmd/webauthndiff` checks this against the gem (see there). |
| `DELETE /api/v1/me/passkeys/{id}` | Deletes the user's passkey (404 for another user's), then the audit log row; a failed log entry is logged and the passkey stays deleted, as in Rails. No password. Rails answers for the remote IP cases above. |
| `DELETE /api/v1/me` | `User#deactivate`: `active` off and the address turned into the deactivated one (encrypted deterministically), refused for an admin with other users and for the last super admin; on commit `UserPurgeJob`, then signs out as above. Sends no email. Rails answers a user with a profile picture, one Rails would find invalid as saved, and an address too long for Go to encrypt deterministically. |
| `PATCH /api/v1/family` | Rails answers when the new or saved time zone is not in the usual list, when the family's currency is not a known code or it has `enabled_currencies` (Family normalizes those on save), when a member has a profile picture, and when SMTP decides on emails (as for `GET`). |
| `DELETE /api/v1/family/members/{id}` | `User#purge` for a family that keeps other users: accounts go to an admin (else the oldest user), then sessions, passkeys, sent invitations, shares and the user; then the member's own invitation. Rails answers for a member with a profile picture, an email Go cannot downcase or encrypt as Rails does, and when the user is still referenced elsewhere (a foreign key refuses the delete). |
| `POST /api/v1/family/invitations` | Self-hosted without SMTP only: otherwise invitations are emailed and Rails sends them. The email and token are encrypted deterministically, as Rails does. |
| `DELETE /api/v1/family/invitations/{id}` | |
| `POST /api/v1/family/clear_cache` | Enqueues `DataCacheClearJob`. Rails answers when the Accept header does not start with JSON (the content type of its empty answer). |
| `PATCH /api/v1/server_settings` | Clears Rails' settings cache in Redis after saving. Rails answers changes to the sync schedules (they reschedule Sidekiq cron jobs), a new OpenAI access token (encrypted with a random IV), text values that YAML would quote, and an OpenAI base URL with `@`. |
| `POST /api/v1/sync` | The family's sync: joins a waiting one or creates one and enqueues `SyncJob`. With a truthy `account_id` or `bank_connection_id` (Ruby's truthiness) it is that record's sync, as `POST /api/v1/bank_connections/{id}/sync`. Rails answers an id given as a list or an object. |
| `DELETE /api/v1/sync` | Cancels the family's showing syncs and the pending ones below. Rails answers when a sync in the tree asked for a full resync (cancelling starts another) and for a showing sync with a parent. With `account_id` or `bank_connection_id`, as `DELETE /api/v1/bank_connections/{id}/sync`. |
| `GET /api/v1/bank_connections/{id}/banks` | Admins only. The connection's Enable Banking ASPSPs for `country` (the last one given), non-beta first, then by downcased name, rendered as Rails does. Enable Banking errors as the controller renders them (422 "The bank couldn't be reached. …"). Rails answers a connection without credentials, a key Go does not read as OpenSSL does (only one unencrypted PKCS#1 or PKCS#8 RSA PEM block is read), a `Forwarded` header and a path with a dot. |
| `POST /api/v1/bank_connections` | Go checks the admin, the CSRF token and the params Rails refuses before saving, then hands the request to Rails: Rails encrypts the key deterministically after zlib compression, which Go cannot reproduce. |
| `PATCH`/`PUT /api/v1/bank_connections/{id}` | Name, country, application id, PSU type (checked against the stored ASPSP types) and the sync schedule (`sync_interval` of 15, 30, 60, 120, 240, 360 or 720 minutes; the next run on the interval's boundary; none deletes it), with EnableBankingItem's validations and messages; nothing is written when nothing changes. Refused while the credentials are in use. Rails answers a new `private_key` (see create) and stored ASPSP types Go cannot read as Rails does. |
| `DELETE /api/v1/bank_connections/{id}` | `unlink_all!`, then `revoke_session` (`DELETE /sessions/{id}` at Enable Banking; its errors are logged, and the session is forgotten in any case), then `destroy_later`: `scheduled_for_deletion` and `DestroyJob` after commit. A body Enable Banking calls JSON that does not parse fails as Rails fails (a 500 after the session is forgotten). Rails answers a key Go cannot read. |
| `POST /api/v1/bank_connections/{id}/authorize` | Renews access to the connected bank, or connects one (`bank`, `country`): a pending connection is reused, a connection with another bank gets a new one with a copy of its credentials (the key's ciphertext copied as it is). Fetches the ASPSP list for its metadata (an error there goes on without it, as in Rails), then `POST /auth` with Rails' body, key order, PSU type and auth method choice, and the consent ladder (the bank's maximum or `ENABLE_BANKING_CONSENT_DAYS`, default 180, then 180/90/45/30 days, each 60 s short; retried only on a consent validity refusal), `valid_until` in the family's zone. The PSU address is `request.remote_ip`, stored encrypted. The OAuth state goes into the Rails session (`enable_banking_oauth_states`, at most 5) as `with_oauth_state_for` writes it. Enable Banking's redirect URL must be `https` on one of its hosts (`SafeProviderRedirect`), or the start is refused. Enable Banking errors as for banks, including the callback-not-allowed message. Rails answers a key Go cannot read, the remote IP cases of the password change, a request whose base URL Go does not build as Rails does, and numbers in params Go does not print as Ruby does. |
| `POST /api/v1/bank_connections/{id}/accounts` | Account set-up: `sync_start_date`, then each choice in Rails' order (create a Depository, CreditCard or Loan account with its opening anchor two years back and the family's default sharing, link to an existing account, or ignore), `pending_account_setup` off, all in one transaction; then the connection's sync (`SyncJob`) when anything was linked. Validation messages as Rails'. |
| `POST`/`DELETE /api/v1/bank_connections/{id}/sync` | As `POST`/`DELETE /api/v1/sync` for the connection: joins or creates its sync and enqueues `SyncJob`; cancels its showing syncs. Rails answers the same cancel cases as the family's. |
| `DELETE /api/v1/accounts/{id}/bank_link` | Removes the account's provider links and answers the account as `GET`. 403 without full control, 422 when it is not linked. Rails answers the account details Go leaves to it (as for `GET`). |

## Layout

- `cmd/visst-api`: the server.
- `cmd/compare`: sends the same requests to Rails and Go, reports differences in the JSON and times both.
- `cmd/writecompare` and `writecompare/`: checks that a write has the same effects in Go as in Rails (response, database rows, Sidekiq jobs), on two resettable copies of the database. See [writecompare/README.md](writecompare/README.md).
- `internal/railscompat`: signed and encrypted cookies, CSRF tokens and Active Record encryption, as Rails 8.1 writes them.
- `internal/webauthn`: passkey registration checks as the webauthn gem makes them; `webauthntest` is a software authenticator for tests and the harness. `cmd/webauthndiff` runs thousands of credentials (valid, edge cases, random corruptions) through Go and, with `writecompare/webauthn_diff.rb`, through the gem, and lists every disagreement.
- `internal/enablebanking`: the Enable Banking client as `Provider::EnableBanking` calls the API: URLs, headers, the RS256 JWT, bodies, the 120 s timeout and its error messages.
- `internal/railsjobs`: enqueues Active Job jobs into Sidekiq byte for byte as Rails' `perform_later` does, for write handlers.
- `internal/balance`: an account's daily balances, materialized as Rails' account sync does (see [Balances](#balances)); `cmd/balancecompare` checks it against Rails.
- `internal/api`: the handlers, one file per area.
- `db/queries`: SQL for `sqlc`, which generates `internal/store`. `db/schema.sql` is `pg_dump --schema-only` of the Rails schema.
- `internal/api/transfer_candidates.sql`: the transfer-matching SQL from `Family::AutoTransferMatchable`, as Rails renders it for the "Transfer?" hint.

## Run it

Go needs the same `SECRET_KEY_BASE` as Rails, plus the `ACTIVE_RECORD_ENCRYPTION_*` keys if Rails has them set explicitly. `REDIS_URL` (Rails' Sidekiq Redis) is optional: without it Go enqueues no jobs, and a write that would have to goes to Rails. Enable Banking calls read `ENABLE_BANKING_CONSENT_DAYS`, `SSL_VERIFY` and `SSL_CA_FILE` as Rails does; `ENABLE_BANKING_BASE_URL` (default `https://api.enablebanking.com`) points them elsewhere, as the harness does.

With Docker Compose, next to the Rails app: `docker compose --profile go up -d --build`, then open port 3001 (`GO_PORT` in `.env` changes it). Plain `docker compose up` leaves Go out.

Without it:

```sh
SECRET_KEY_BASE=... DATABASE_URL=postgres://... RAILS_URL=http://localhost:3000 SELF_HOSTED=true go run ./cmd/visst-api   # listens on :3001
```

Passkeys check the address they are used from: add Go's address to `WEBAUTHN_ALLOWED_ORIGINS` to sign in with one through Go.

After changing SQL in `db/queries`, run `sqlc generate`. If the Rails schema changes, dump it to `db/schema.sql` again.

## Compare with Rails

Put a signed-in `Cookie` header value in a file (copy it from the browser), then run:

```sh
go run ./cmd/compare -rails http://localhost:3000 -go http://localhost:3001 \
  -cookie-file cookie.txt -paths compare/paths.txt -repeat 20
```

Numbers compare by value (Ruby's `10.0` equals Go's `10`). `csrf_token` is skipped, because it is random on every request. Add `-host localhost:3001` (Go's address) so both backends build invitation links on `/family` from the same host.
Numbers compare by value (Ruby's `10.0` equals Go's `10`). `csrf_token` is skipped, because it is random on every request. Go gets the Host of the Rails address, as Rails does when Go passes a request on, so URLs built from it agree.

## Compare writes with Rails

A ported write must have the same effects as Rails: same response, same rows changed in every table, same Sidekiq jobs. `writecompare/wc.sh` sets up two copies of the database that reset in milliseconds, a Rails on one, and runs Go on the other; `cmd/writecompare` sends each case to both and diffs everything. Setup, cases, how to read the output and what is normalized: [writecompare/README.md](writecompare/README.md).

```sh
writecompare/wc.sh create-dbs && writecompare/wc.sh up
writecompare/wc.sh go &   # Go on :33011 against wc_go
writecompare/wc.sh compare -cookie admin=/path/to/cookie -cookie member=/path/to/cookie-member
```

Every write runs through `writeRoute` (`internal/api/csrf_write.go`), which
does what `Api::V1::BaseController` does before an action, in its order: the
CSRF check of `verify_authenticity_token` (the Origin header, then the
`authenticity_token` parameter or the `X-CSRF-Token` header against the Rails
session: unmasked, masked, global and per-form tokens), then
`authenticate_user!` (401, deleting a `session_token` cookie that was sent). It
sets the Rails session cookie again whenever Rails would have read the
session. It hands the request to Rails untouched when Go would not read it as
Rails does: a query string, a body that is not a JSON object (or is not UTF-8,
nests deeper than Ruby's parser takes, holds NUL or lone surrogates, or is over
1 MB), a `Forwarded` header, a dot in the path (a format) and a family time
zone Rails does not know (it logs it). A session that has expired or whose
user is inactive is destroyed and the write refused with a 401, as
`Session.find_active_by_cookie` does. Jobs are enqueued after commit in the family's time zone,
as Rails does inside `Localize`. Syncs go through one `sync_later`
(`internal/api/sync_later.go`): joining, window widening and full resync
requests as `Syncable#sync_later` and `Sync#take_request` do.

## Balances

`internal/balance` is the balance step of an account sync
(`Account::Syncer#perform_sync`): `balance.SyncAccount(ctx, pool, accountID,
balance.Options{WindowStartDate, Today})` computes the account's daily
balances and stores them as `Balance::Materializer` does, in one transaction.
Nothing calls it yet: it is for a Go job runner. The caller passes `Today`,
the date in the family's zone (`api.FamilyLocation`), as `Sync#perform` runs
in `Time.use_zone(family.resolved_time_zone)`, and the sync's
`window_start_date`.

What it reproduces:

- The strategy from `Account#linked?`: forward (`Balance::ForwardCalculator`)
  for manual accounts, reverse from the current anchor
  (`Balance::ReverseCalculator`) for linked ones, with the opening anchor,
  reconciliation waypoints, the opening-boundary adjustment, the window
  start bounded by `calculation_start_date` (entries older than the opening
  anchor), cash versus non-cash components (`Loan` is non-cash) and the
  liability sign (`flows_factor`). `CreditCard`, `Depository` and `Loan` are
  the only account types, as in Rails (holdings and trades do not exist in
  this app).
- The anchors as the managers read them: the opening anchor by
  `valuations.id`, the newest current anchor by entry date, created_at, id;
  without one, the cached `accounts.balance` (no balance at all fails, as in
  Rails).
- `Balance::SyncCache`: pending transactions (`enable_banking.pending`) and
  split parents left out, nothing after today, valuations and transactions
  converted into the account's currency. A transaction's own
  `extra.exchange_rate` comes first, read as Ruby does (`present?` then
  `to_d`: a JSON float keeps 16 digits of its shortest form, a string is read
  loosely, `"NaN"` and `0` are no rate, `true` or a non-empty array fails the
  sync), then the stored rate of the day, then the newest within five days
  before (`ExchangeRate.find_or_fetch_rate`, rates of zero or less skipped).
  The converted amount is rounded to 4 places, as assigning it to the
  entry's `decimal(19, 4)` attribute does in Rails. An entry with no rate is
  left out and one `debug_log_entries` row says so, as
  `report_missing_rates` writes it. An unknown currency fails the sync, as
  `Money::Currency.new` raises.
- Incremental forward syncs: seeded from the persisted balance of the day
  before the window, unless the account has entries in another currency or
  its currency is not the family's, or that day has no balance (full
  recalculation then).
- `Balance::Materializer`: the account row locked, upserts in batches of
  2000 with Rails' columns (`updated_at` the same for every row,
  `created_at` the transaction's `CURRENT_TIMESTAMP` for new rows, ids kept
  on conflict), values rounded half away from zero to 4 places, then the
  purge of every balance row (any currency) outside the calculated range;
  with nothing calculated only an incremental sync purges, beyond the day
  before its window. Forward syncs then set `accounts.balance` and
  `cash_balance` from the newest balance through today (0 without one) as
  `account.update!` does: only changed columns and `updated_at` are written;
  an account without owner gets the default owner; the validations run
  (blank name, an owner from another family: the sync fails), including the
  `FOR UPDATE` on the owner's user row.

Left out:

- `import_market_data` and the exchange rate provider: Go never asks
  Frankfurter. A rate that is not stored is missing, as in Rails when the
  provider does not answer; Rails would fetch it, store it and enqueue
  `ExchangeRate::BalanceRefresh`. Running the importer (daily market data
  job) before Go syncs narrows the gap.
- The `Sync` record's lifecycle (locks, state machine, child syncs), the post
  sync (`auto_match_transfers!`) and the sync complete broadcast: the job
  runner's part.
- Logging, and Rails' `log_invalid_timezone_once` debug log for a family
  whose time zone Rails does not know.

### Compare with Rails

`cmd/balancecompare` runs Rails' balance step (`runner.rb` in `bin/rails
runner`, with the provider replaced by one that never answers) on one copy
of the database and Go's on the other, for every account in scope, then
compares `balances` and `accounts` row by row, the `debug_log_entries` the
runs added, and every other table either side changed. Ids and timestamps
compare by what happened to them (kept, or written by the run). It uses the
writecompare snapshot to reset the copies before each scenario (`wc.sh
create-dbs`).

```sh
# Rails container on the Rails copy (wc.sh up):
go run ./cmd/balancecompare -rails-container visst-wc-rails \
  -rails-db postgres://visst:spike@localhost:55432/wc_rails?sslmode=disable \
  -go-db postgres://visst:spike@localhost:55432/wc_go?sslmode=disable \
  -scenarios cmd/balancecompare/scenarios.yml

# Any other pair of copies with the snapshot, Rails in a one-off container
# from visst-spike-rails' image and environment:
go run ./cmd/balancecompare -rails-db .../bal_sbx_rails -go-db .../bal_sbx_go \
  -rails-run-db-url postgres://visst:spike@visst-spike-db:5432/bal_sbx_rails \
  -scenarios cmd/balancecompare/scenarios-all-accounts.yml
```

`scenarios.yml` covers the fixtures (full and incremental windows) and
setups built with the helpers in `prelude.sql`: entries around a
reconciliation, opening anchor only, entries older than the anchor, current
anchor only, linked accounts with waypoints, no anchors, two current
anchors, future entries and anchors, foreign currencies with and without
rates and custom rates, liabilities, empty accounts, stale balances purged,
very old dates, 600 entries on one day with rounding, pending and split
entries, owners and validation failures, and a family in another time zone.
`-run REGEXP` picks scenarios. A scenario with `expect: error` passes when
both sides fail.

## Not ported, or different on purpose

- Attachments and merchant logos (Active Storage uploads, downloads and deletes) stay on Rails for now: they are rarely used, and notes cover most of what an attachment was for. Go only lists attachment metadata, and hands any write that would move or purge a file to Rails.
- Every write goes to Rails when it has a query string, a body that is not a JSON object, or an id with a dot.
- Rails deletes an expired session when it sees one. Go does so on writes; on reads it only refuses it.
- Rails caches the dashboard totals. Go computes them on every request.
- `picture_url` on `/me` (see above).
