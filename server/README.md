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
| `POST /api/v1/transactions/auto_categorize` | The refusals in Rails' order (OpenAI not configured, AI turned off, no categories), then `AutoCategorizeJob` with the ids in the order Rails' query returns them (`internal/api/auto_categorize_ids.sql` is that query), on Go's queue with `GO_JOBS=1`. The request never calls OpenAI. |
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
- `internal/exchangerates`: exchange rates as Rails gets and stores them: the Frankfurter client (`Provider::Frankfurter`), `ExchangeRate::Importer`, `find_or_fetch_rate`, `ExchangeRate::BalanceRefresh` and `MarketDataImporter` (see [Exchange rates](#exchange-rates)); `cmd/synccompare` with `scenarios-rates.yml` checks it against Rails.
- `internal/ebimport`: an Enable Banking item's import, as `EnableBankingItem::Syncer#perform_sync` runs it (see [Enable Banking import](#enable-banking-import)); `cmd/importcompare` checks it against Rails, `cmd/ebrecord` records a real connection's answers for it.
- `internal/syncs`: `SyncJob` and `EntryScheduledSyncJob` as Rails performs them: the `Sync` lifecycle, the family, account and item syncers and the post sync (see [Go job runner](#go-job-runner)).
- `internal/categorize`: `CategorizeTransactionsJob` and `AutoCategorizeJob` (`Family::Categorizable`, `Family::AutoCategorizer`, `Provider::Openai`); see [Categorization jobs](#categorization-jobs).
- `internal/jobqueue`: Go's job queue (`go_jobs.jobs`), its worker and the router that hands syncs Go cannot run to Sidekiq; `cmd/synccompare` checks a sync's effects against Rails.
- `internal/scheduler`: Go's cron (`go_jobs.schedule`) and its handover from sidekiq-cron; `cmd/schedhandover` checks the handover against a real sidekiq-cron. `internal/maintenance` and `internal/debuglog`: the cleaner jobs and Rails' debug log entries.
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
  before (`ExchangeRate.find_or_fetch_rate`, rates of zero or less skipped),
  then Frankfurter, asked on demand as Rails does (see
  [Exchange rates](#exchange-rates)).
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

- The `Sync` record's lifecycle (locks, state machine, child syncs) and the
  post sync: see [Go job runner](#go-job-runner).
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

## Go job runner

With `GO_JOBS=1` (or `true`) Go runs, on its own queue, the jobs it has
ported, and with them the cron schedule:

- `SyncJob` and `EntryScheduledSyncJob` (see [What runs in Go](#what-runs-in-go));
- the scheduled jobs: `SyncAllJob`, `SyncScheduledItemsJob`,
  `SyncCleanerJob`, `DataCleanerJob`, `DebugLogCleanupJob`,
  `SessionCleanerJob` (see [Scheduled jobs](#scheduled-jobs));
- `AutoMatchTransfersJob` and `DataCacheClearJob`;
- the exchange rate jobs `ImportMarketDataJob` and
  `ExchangeRateBalanceRefreshJob` (see [Exchange rates](#exchange-rates));
- the categorization jobs `CategorizeTransactionsJob` and
  `AutoCategorizeJob` (see [Categorization jobs](#categorization-jobs));
- the cron schedule itself, taken over from sidekiq-cron (see
  [Cron schedule](#cron-schedule-and-the-handover-from-sidekiq-cron)).

Go runs these when Go enqueues them (its writes, its scheduler, its own
jobs). What Rails enqueues still runs on Sidekiq, as does every class Go
has not registered: `DestroyJob`, `UserPurgeJob`,
the logo jobs and the rest. Off by default:
then every job is enqueued into Rails' Sidekiq and sidekiq-cron runs the
schedule, as before.

Turn it on in Compose with `GO_JOBS=1` in `.env` (the `api-go` service
passes it, `GO_SCHEDULER` and `GO_JOBS_CONCURRENCY`, how many jobs run at
once, default 1, through), then `docker compose --profile go up -d`. The
default is 1 because Rails' Sidekiq worker runs these jobs one at a time:
with two, two account syncs of one family can auto-match at once and
enqueue an `AutoMatchTransfersJob` Rails never does. To turn
it off, remove it or set `GO_JOBS=0` and restart `api-go`: on start with
GO_JOBS off, Go hands every job still on its queue to Sidekiq (same class,
queue, arguments, zone and run time; Active Job's retry counters start
again), so no job is stranded, and gives the cron schedule back to
sidekiq-cron. `GO_SCHEDULER=0` with `GO_JOBS=1` keeps the jobs in Go but
the schedule on sidekiq-cron. `GO_JOBS` needs `REDIS_URL`: jobs Go cannot
run go to Sidekiq. Without Go running at all, jobs left on its queue wait
until the next start (their syncs stay pending; Rails' stale cleaner marks
them stale after a day, as for a lost Sidekiq job), and the schedule's ticks
are missed until Go is back or the schedule is given back (below).

### Adding a job class

A class runs in Go once it is registered, one file per area
(`internal/jobqueue/jobs_<area>.go`, e.g. `jobs_sync.go`, `jobs_sched.go`):

```go
func init() {
	Register(JobType{
		Class:     "ImportMarketDataJob",
		Perform:   func(ctx context.Context, run *Run) error { ... },
		RailsArgs: ..., // Go's arguments -> Active Job's, for a hand-off to Sidekiq
		FromRails: ..., // Active Job's arguments -> Go's; without it the class
		                // is only known (handed back), not run, in Go
		RetryOn:   ..., // optional: Rails' retry_on for this class
	})
}
```

`Router.Enqueue` then sends the class to Go's queue instead of Sidekiq, for
every enqueue Go makes, the scheduler's included. `Perform` gets the job, a
connection, the sync runner, the router and the Rails client;
`ErrDiscard` drops the job (Active Job's `discard_on`), a `*syncs.HandOff`
hands it to Sidekiq, any other error retries as Sidekiq would.

### Queue

The queue is a Postgres table, `go_jobs.jobs`, in the app database
(`jobqueue.EnsureSchema` creates it; the `go_jobs` schema is outside
`public`, so Rails' schema dumps and the harnesses ignore it). Postgres
rather than a Redis list because the enqueue can share the write's database
and its commit, `FOR UPDATE SKIP LOCKED` gives each job to one worker across
processes, a delayed job is a `run_at` in the future, and nothing is lost
on restart without extra Redis persistence. A worker claims the due job with
the highest priority (`high_priority`, `medium_priority`, then `low_priority`,
then `run_at`) under a 5-minute lease it renews while the job runs; a job
whose worker died is claimed again when its lease runs out (a sync it had
started is then no longer pending, and the rerun only skips it, as Rails'
would). Shutdown stops claiming and waits up to 25 s for running jobs.

Retries are Rails': `Sync::ConcurrentSyncError` is retried every 30 s (plus
Active Job's 15% jitter), without limit, counted in `executions` and
`exception_executions`; `ActiveRecord::Deadlocked` (Postgres 40P01) every
3 s, 5 attempts; any other error that escapes the job is retried as Sidekiq
retries (`retry_count`, `count**4 + 15 + rand(10 * (count + 1))` seconds,
dead after 25 retries, kept as `status = 'dead'` with the error). An error
inside a sync is not one of those: it is recorded on the `Sync` record (failed,
`error`), as `Sync#perform` rescues it.

### Locks and coexistence with Sidekiq

- A sync runs under the same session advisory lock as Rails'
  (`MD5("sync:<type>:<id>") % 2**62`, `pg_try_advisory_lock`), on one
  database connection held for the whole job, so a Rails and a Go run of the
  same syncable never overlap, and Rails' hung-lock check sees Go's holder.
  A lock held elsewhere raises the concurrent sync retry above; a lock found
  released at the end writes Rails' "lost lock" debug log entry.
- Auto-matching transfers takes Rails' family lock
  (`SHA1("auto_match_transfers:<family>") % 2**63`, transaction-level) and,
  when it is held, Rails' Redis guard (`auto_match_transfers:retry:<family>`,
  50 s) and `AutoMatchTransfersJob` in a minute (on Go's queue).
- A sync is routed when it is enqueued and checked again when it runs: one
  that needs something Go does not run goes to Sidekiq as the `SyncJob` Rails
  would have enqueued (and leaves Go's queue). Joining works across both:
  Rails' `sync_later` can join a sync Go queued and the other way round; the
  job already queued runs it.
- Jobs the sync enqueues (`CategorizeTransactionsJob`,
  `AutoMatchTransfersJob`) go through the router after the commit, carrying
  the family's zone as Rails' do: on Go's queue for the classes Go registered
  with `FromRails` (`jobqueue.Register`, one `jobs_<area>.go` per area),
  into Sidekiq otherwise.

### What runs in Go

`Sync#perform` (states and their timestamps, `last_attempted_at`, the
family's `latest_sync_activity_at` and `latest_sync_completed_at`, windows,
`may_start?`, a scheduled-for-deletion syncable, error recording), `finalize`
up the tree (stale, failed or completed from the children, post-sync unless
stale, a requested full resync queued or passed to a running sync),
`request_cancel!`, `sync_later` with joining and window widening, the
report for a job waiting longer than an hour, `Family::Syncer` (child syncs
for active Enable Banking items and manual accounts, cancel checks, then
auto-match, the Brandfetch logo backfill for provider merchants and
`CategorizeTransactionsJob`), `Account::Syncer` (balances through
`Account::MarketDataImporter` (rescued and logged, as Rails does), then
`internal/balance` in the family's zone with rates fetched on demand, then
auto-match from the window start), `EnableBankingItem::Syncer` around an `ItemImporter` (child account
syncs, post-sync, the full-history follow-up), and `EntryScheduledSyncJob`.

Handed to Sidekiq (`syncs.handOffReason`), when the sync is pending:

- any syncable type other than family, account and Enable Banking item.
  `visst-api` wires `ebimport.ItemImporter`, so with `GO_JOBS=1` Enable
  Banking item syncs, and family syncs with an active item, run in Go. A
  runner built without an `ItemImporter` (`syncs.Config.ItemImporter` nil)
  still hands those to Sidekiq;
- an account that needs exchange rates, only when the runner is built
  without an exchange rate service (`syncs.Config.ExchangeRates` nil);
  `visst-api` wires one, so these run in Go;
- a family whose time zone ActiveSupport does not know (Rails logs it and
  runs in UTC);
- a family sync whose logo backfill would read a merchant website Go cannot
  parse as Ruby's `URI` does;
- a sync whose syncable is gone (Rails' start callback raises and leaves it
  syncing).

Not done, on purpose: the Turbo Stream broadcasts at the end of a sync
(`Family::SyncCompleteEvent` replacing the sync toast and the accounts' sync
controls, `Account::SyncCompleteEvent`'s family broadcast and
`broadcast_refresh`, `EnableBankingItem::SyncCompleteEvent`). They only
refresh Rails' pages over Action Cable; the React app polls `/api/v1/sync`.

### Scheduled jobs

Each is the Rails job's `perform`, in the job's zone:

- `SyncAllJob`: every family's `sync_later`, in id order (a family that
  fails is logged and skipped).
- `SyncScheduledItemsJob`: each due `SyncSchedule` advanced to its next
  interval boundary under the row lock, then its connection's
  `sync_later`; a schedule whose type or connection is gone is destroyed, a
  connection scheduled for deletion skipped, a failure written to the debug
  log as Rails does.
- `SyncCleanerJob` (`Sync.clean`): hung execution locks of recently staled
  syncs released (an idle holder's backend terminated, with Rails' debug log
  entry), then every sync incomplete for a day marked stale, which finalizes
  parents and queues a requested full resync.
- `DataCleanerJob`: unlinked merchant associations older than 30 days
  deleted; a PSU IP kept past the consent window
  (`ENABLE_BANKING_CONSENT_DAYS`, default 180) cleared, with its debug log
  entry (an item that fails validation raises, as `update!` does).
- `DebugLogCleanupJob`: entries older than `DEBUG_LOG_RETENTION_DAYS`
  (default 90) deleted.
- `SessionCleanerJob`: sessions idle for 30 days deleted and the user's
  `sessions_count` decremented, each under the row lock.
- `AutoMatchTransfersJob(family)`: `family.auto_match_transfers!`.
- `DataCacheClearJob(family)`: retried in a minute while a sync of the
  family runs; then balances deleted and the family synced, under the family
  and account locks. A family whose accounts need exchange rates goes to
  Sidekiq (the market-data refresh calls the provider).

A family or record that is gone discards the job, as Active Job's
deserialization error does. `DestroyJob` and `UserPurgeJob` stay on
Sidekiq: their cascades run dozens of model callbacks and purge Active
Storage files (logos, attachments, profile pictures), which Go does not
port. Rails enqueues them itself; Go's account delete and user purge write
them into Sidekiq.

### Cron schedule and the handover from sidekiq-cron

`internal/scheduler` enqueues the cron jobs Go owns:

| Name | When | Class |
|---|---|---|
| `clean_syncs` | `0 * * * *` | `SyncCleanerJob` |
| `sync_scheduled_items` | `*/15 * * * *` | `SyncScheduledItemsJob` (unique) |
| `clean_data` | `0 3 * * *` | `DataCleanerJob` |
| `clean_debug_log_entries` | `30 3 * * *` | `DebugLogCleanupJob` |
| `clean_sessions` | `15 4 * * *` | `SessionCleanerJob` |
| `sync_all_accounts` | `auto_sync_time` daily, in `auto_sync_timezone` | `SyncAllJob` (unique) |
| `import_market_data` | `market_data_sync_time` Mon–Fri, in its zone | `ImportMarketDataJob` |

The first five are `config/schedule.yml`'s (UTC, as sidekiq-cron reads a
line without a zone). The last two are `AutoSyncScheduler`'s and
`MarketDataScheduler`'s: Go reads the settings (`Setting.auto_sync_*`,
`market_data_sync_*`, with the same env defaults, `AUTO_SYNC_ENABLED`,
`AUTO_SYNC_TIME`, `AUTO_SYNC_TIMEZONE`, `MARKET_DATA_SYNC_*`) on every
poll, so a change in the settings is picked up without a restart; a time
that is not `HH:MM` falls back to the default as Rails does, a Rails zone
name (`Stockholm`) maps to its IANA zone. `ImportMarketDataJob` is
enqueued into Sidekiq until a Go class is registered for it.
`backfill_account_logos` stays on sidekiq-cron.

How a tick is fired: every 15 s Go computes each entry's latest tick
(fugit's `previous_time`: a time a DST change skips does not fire that day,
a repeated one fires once per occurrence) and fires it if it is no older
than `SIDEKIQ_CRON_GRACE_PERIOD_SECONDS` (default 600, as Rails'). In one
transaction it locks the entry's row in `go_jobs.schedule`, skips a tick at
or before its `last_tick`, records the tick, claims it in sidekiq-cron's own
`cron_job:default:<name>:enqueued` set (the `ZADD` sidekiq-cron uses for
the same purpose) and enqueues the job; a tick already in that set
(sidekiq-cron or another Go took it) is recorded and not enqueued. So each
tick is enqueued once across restarts, across Go processes (the row lock),
and across Go and a sidekiq-cron that still fires it. A unique job
(`SyncAllJob`, `SyncScheduledItemsJob`, `lock: :until_executed`) is
skipped while one is queued or running in Go. Go also keeps sidekiq-cron's
`last_enqueue_time` and jid history, so the Sidekiq web UI shows the runs.

The handover: on every poll Go disables the jobs above in sidekiq-cron and
records each in the Redis hash `go_scheduler:owned` (name → its status
before: `enabled`, `disabled` or `absent`), atomically (Lua). Rails would
re-enable them on its own: Sidekiq's boot reloads `schedule.yml`, and
`AutoSyncScheduler`/`MarketDataScheduler` recreate their job on a settings
change. So `CronScheduler` (app/services/cron_scheduler.rb) creates a job
Go owns as `disabled`, and a third Sidekiq `on(:startup)` hook
(config/initializers/sidekiq.rb) runs `CronScheduler.disable_go_owned_jobs!`
after sidekiq-cron's loader. Without Go the hash is absent and nothing
changes in Rails (test/services/cron_scheduler_test.rb).

Turning it off: start `api-go` with `GO_JOBS=0`, or `GO_SCHEDULER=0`. On
start Go gives the jobs back: each one that was enabled before (or that
Rails created while Go owned it) is enabled again, one disabled by hand
before stays disabled, and `go_scheduler:owned` is deleted. If Go is gone
for good, do the same by hand: enable the jobs in the Sidekiq web UI
(Cron tab) and `DEL go_scheduler:owned` in Sidekiq's Redis (else the
next Sidekiq boot disables them again).

Go and Rails must agree on `SIDEKIQ_CRON_GRACE_PERIOD_SECONDS`,
`AUTO_SYNC_*`, `MARKET_DATA_SYNC_*`, `DEBUG_LOG_RETENTION_DAYS` and
`ENABLE_BANKING_CONSENT_DAYS` (the `api-go` service shares Rails' env in
Compose).

### Compare with Rails

`cmd/synccompare` resets two writecompare copies, runs the same setup and
steps (`SyncJob.perform_now`, the queued and scheduled jobs, cancel, a lock
held by another connection, SQL, routing, API requests) with `bin/rails
runner` on one and Go's runner on the other, and compares every changed row,
the Sidekiq jobs (Rails' Redis DB against Go's DB plus Go's queue, with known
delays such as `<now+30s>`) and other Redis keys.

```sh
# Rails container on the Rails copy (wc.sh up), no Go server on the Go copy:
go run ./cmd/synccompare -rails-container visst-wc-rails-transfer \
  -rails-db 'postgres://visst:spike@localhost:55432/wc_rails_transfer?sslmode=disable' \
  -go-db 'postgres://visst:spike@localhost:55432/wc_go_transfer?sslmode=disable' \
  -rails-redis redis://localhost:36379/6 -go-redis redis://localhost:36379/7

# End to end: a Go server with GO_JOBS=1 on the Go copy (GO_JOBS=1 wc.sh go)
# gets the requests and runs the jobs; Rails gets the same requests:
go run ./cmd/synccompare -scenarios cmd/synccompare/scenarios-e2e.yml \
  -rails-url http://localhost:33030 -go-url http://localhost:33031 -cookie cookie.txt ...
```

`scenarios.yml` covers account syncs (manual, liability, linked, windowed, in
a family zone), family syncs with nested children, joined and widened
windows, full resync requests, the lock held elsewhere (retry, then the
retry's run, the long-wait report), cancel while pending and while running,
a failing balance step and a failed child, stale syncs, auto-match
(displacing a pending guess, disabled), future-dated entries, and routing
and hand-offs at enqueue and at run time. `-run REGEXP` picks scenarios,
`-show` prints the effects.

`scenarios-eb.yml` runs Enable Banking item syncs through the runner with
the `ItemImporter` wired, against a fake Enable Banking (`-fake-eb`, Rails at
`/rails`, Go at `/go`; the Rails runner refuses a base URL that is not the
fake's): an item sync with its account syncs as children and post-sync, an
expired session (requires_update, no children), a failing transactions
fetch (Rails' sync error), and a family sync with an item. It needs the
Enable Banking Rails container (`importcompare/README.md`):

```sh
go run ./cmd/synccompare -scenarios cmd/synccompare/scenarios-eb.yml \
  -rails-container visst-wc-rails-eb -fake-eb 127.0.0.1:33023 \
  -rails-db 'postgres://visst:spike@localhost:55432/wc_rails_split?sslmode=disable' \
  -go-db 'postgres://visst:spike@localhost:55432/wc_go_split?sslmode=disable' \
  -rails-redis redis://localhost:36379/4 -go-redis redis://localhost:36379/5
```

`scenarios-jobs.yml` runs the scheduled and family jobs (`perform_job`:
`ActiveJob::Base.execute` of the job's payload in Rails, the worker's
`PerformNow` in Go): `SyncAllJob` (joining a pending sync), due, not due
and broken `SyncSchedule`s, stale syncs and hung locks, each
`DataCleanerJob` case including a failing validation, the debug log and
session cleaners, auto-match, `DataCacheClearJob` (waiting for a running
sync) and families that are gone. Same flags as `scenarios.yml`
(`-scenarios cmd/synccompare/scenarios-jobs.yml`).

`cmd/schedhandover` checks the handover against a real sidekiq-cron:
Rails' Sidekiq boot (`schedule.yml`, `AutoSyncScheduler`,
`MarketDataScheduler`, this checkout's `CronScheduler`) in a Rails
container, Go's scheduler, both on a Redis DB of their own (15, emptied
first; never DB 0). It checks that the takeover disables the jobs, that a
Sidekiq reboot and a settings change keep them disabled, that each tick is
enqueued once across two Go schedulers, a restart and a sidekiq-cron that
still fires it, that a unique job is skipped while queued, that Go's
`ImportMarketDataJob` push is sidekiq-cron's payload, and that the release
gives back each job's status:

```sh
go run ./cmd/schedhandover   # defaults: visst-wc-rails-transfer, Redis DB 15, wc_go_transfer
```

The tick computation is checked against fugit's `previous_time` over
10,000 recorded cases (`internal/scheduler/testdata`, regenerated with
`fugit_previous.rb`), DST transitions included.

Risks: an error Go raises outside the validations Rails spells (a database
error in the balance step, say) is recorded with Go's text, not Ruby's; a
child Go runs may finalize a parent Rails started and run its post-sync in
Go (and the other way round); `TRANSFER_MATCH_EXCHANGE_RATE_TOLERANCE`
must be the same for both; Go reads the family zone from Go's tzdata,
Rails from `tzinfo-data`.

## Exchange rates

`internal/exchangerates` ports what Rails does to get and store rates:

- `Provider::Frankfurter` (with `RateLimitable` and `RateValidation`):
  `FRANKFURTER_URL` or `https://api.frankfurter.dev/v2`, the same paths,
  query, headers (Faraday's user agent) and timeouts (20 s, 5 s to
  connect); Faraday's retry (3 retries, 0.5 s doubling with
  jitter) only on timeouts and refused connections, never on 429 or 5xx;
  the answer read as Ruby's `JSON.parse` and `to_f`/`Date.parse` read it;
  invalid rates logged as the `exchange_rates` debug log entry. The pacing
  between requests is per client, as in Rails (a new client per call, so in
  practice no wait).
- `ExchangeRate::Importer`: the clamped start, the start rate from the
  database or the provider, the gap fill (last observation carried forward,
  weekends and holidays), the inverse pairs (`1 / rate` rounded to 12
  places), upserts in batches of 200 with Rails' SQL (`updated_at` only when
  the rate changed) and `ExchangeRate::BalanceRefresh` for the inserted rows.
  Values are Ruby's: a Float rate becomes a decimal as `Float#to_d` does
  (`values_test.go` checks 615 values Ruby produced).
- `ExchangeRate::Provided`: `import_provider_rates` under Rails' cache lock
  (`exchange_rate_import:FROM:TO:START` in `Rails.cache`'s Redis, written in
  Rails' cache entry format, so the two lock each other out) and
  `find_or_fetch_rate`'s provider step: fetch, `find_or_create_by!`, and
  `ExchangeRateBalanceRefreshJob` after the commit (also when the row was
  already there, as Rails does).
- `ExchangeRate::BalanceRefresh` and `ExchangeRateBalanceRefreshJob`: the
  accounts with entries on or after each stored rate's date, a full resync
  flagged on a running sync, a new account sync otherwise.
- `MarketDataImporter` and `ImportMarketDataJob` (full and snapshot modes,
  every pair the families' accounts and entries need) and
  `Account::MarketDataImporter` in account syncs.

Go enqueues `ImportMarketDataJob` and `ExchangeRateBalanceRefreshJob` on
its own queue (`jobqueue.Router.EnqueueImportMarketDataJob`, enqueued as
Rails would with the zone); with `GO_JOBS` off a job left there goes to
Sidekiq with Rails' arguments (`ExchangeRateBalanceRefreshJob`'s date and
time serializers included). Both classes are registered with
`jobqueue.Register` in `internal/jobqueue/jobs_rates.go`, `FromRails`
included (sidekiq-cron's string-keyed options or symbol keys, a String or
Symbol mode), so any enqueue through the router's `Enqueue`, a Go
scheduler's market data tick included, puts them on Go's queue. Without a Go
scheduler, Rails' cron still enqueues its own `ImportMarketDataJob` on
Sidekiq. Handed back to Sidekiq, `ImportMarketDataJob`'s options go as
sidekiq-cron writes them (string keys), whatever keys Rails used.

Not ported: the provider-down guard (`PROVIDER_DOWN_KEY`) and `rates_for`
used by request paths that stay on Rails, `Family::MarketDataRefresher`,
Sentry reporting and logging. `Date.parse` is ported for the forms
Frankfurter sends (ISO and compact dates); others are skipped as unparsable.
An error enqueuing the refresh job is logged with Go's text.

### Compare with Rails

`cmd/synccompare -scenarios cmd/synccompare/scenarios-rates.yml` runs the
rate scenarios against a fake Frankfurter the tool starts (`-fake-frankfurter`,
default `127.0.0.1:33025`; Rails at `/rails`, Go at `/go`, canned answers per
scenario, every request recorded and compared). The Rails container
(`wc.sh up-rates`, `visst-wc-rails-rates` on :33024) mounts
`writecompare/frankfurter_base_url.rb`, which stops Rails from booting
unless `FRANKFURTER_URL` points at the fake; the runner refuses too, and the
Go side only gets the fake's URL, so no run reaches the real Frankfurter.

```sh
writecompare/wc.sh up-rates
go run ./cmd/synccompare -scenarios cmd/synccompare/scenarios-rates.yml \
  -rails-container visst-wc-rails-rates \
  -rails-db 'postgres://visst:spike@localhost:55432/wc_rails_split?sslmode=disable' \
  -go-db 'postgres://visst:spike@localhost:55432/wc_go_split?sslmode=disable' \
  -rails-redis redis://localhost:36379/4 -go-redis redis://localhost:36379/5
```

The scenarios cover gaps over weekends, rates already stored (equal and
changed), the start rate from the database and from the provider, inverse
pairs, 429, 500, a timeout with Faraday's retries, an answer that is not
JSON, odd values (strings, integers, zero, nulls), an unsupported currency,
foreign-currency account syncs fetching missing rates on demand (with the
refresh job and its account syncs), the refresh job with a running sync and
in a family zone, and the market data job in both modes with several pairs.

Risks: like Rails, an on-demand fetch is an HTTP request inside the balance
transaction (up to 20 s plus retries per missing day). The sidekiq-cron
arguments are taken as string-keyed (`{"mode" => "full"}`), as the schedule
writes them.

## Enable Banking import

`internal/ebimport` is `EnableBankingItem::Syncer#perform_sync` and
`#perform_post_sync` with what they call: `EnableBankingItem::Importer`
(session fetch and expiry, the item and account snapshots, uid sync, the
full-history early fetch and its follow-up, transactions with pagination,
merging, dedup and the pending/booked reconciliation, balances with Rails'
type priority, freshness and tiebreaks), the account, transactions and entry
processors, `Account::ProviderImportAdapter`, the pending cleanup,
`set_current_balance`, sync stats and the debug log entries. It writes what
Rails writes, column by column, encrypted columns included, and enqueues the
jobs Rails enqueues (`SyncJob` through the runner's router,
`CategorizeTransactionsJob` through the same router when `GO_JOBS=1`, so it
runs in Go, else through `internal/railsjobs`).

Two entry points:

- `ebimport.ItemImporter` is `syncs.ItemImporter`, what the job runner
  calls: `Import(ctx, db, syncID, itemID, window) (scheduleAccountSyncs bool,
  err error)` does `perform_sync` up to `schedule_account_syncs` on the
  sync's connection. The runner then schedules the child account syncs (only
  when `scheduleAccountSyncs`: Rails returns early for a session that needs
  re-authorization), runs post-sync and finalizes the sync. An error fails
  the sync with Rails' message (`RubyMessage()`). `visst-api` builds it from
  `ENABLE_BANKING_BASE_URL`, the app's encryption keys and `REDIS_URL`.
- `ebimport.PerformSync` / `PerformPostSync(ctx, pool, syncID, opts)` run
  the whole of `perform_sync` (schedule included) and `perform_post_sync`,
  for `cmd/importcompare`.

Kept as Rails does it, on purpose, because the database shows it:

- JSON Rails parses with `symbolize_names` and assigns to a jsonb column
  always counts as a change, so `updated_at` moves on every sync even when
  the payload is the same.
- Error texts: a session failure finishes the sync with the item set to
  `requires_update`; network, API and unexpected errors fail it with
  Rails' fixed messages; per-account failures fail it with "N accounts
  failed, M transactions failed".
- Pagination stops at Rails' page caps, on a repeated continuation key, and
  takes a 400 or 422 mid-pagination as the end of the list (except
  `WRONG_TRANSACTIONS_PERIOD`), each with Rails' debug log entry.
- A row with text Postgres cannot store (a NUL byte) is skipped on both
  sides.

Not ported: `set_current_balance` for a manual account (an Enable Banking
account is never manual; Go returns an error) and `sync_later` for a
syncable other than an account or item. The Turbo Stream broadcast
(`EnableBankingItem::SyncCompleteEvent`) is left out as for the other syncs.

### Compare with Rails

`cmd/importcompare` runs each scenario's `perform_sync` and post-sync in
Rails (`visst-wc-rails-eb`) and in Go against a fake Enable Banking, and
compares every changed row, the Sidekiq jobs, Redis keys and every request
sent to the bank. `importcompare/scenarios.yml` covers a first import, an
incremental sync with overlap, pending then booked (amount, date and
reference changing), pending that disappears, rotated identifiers,
duplicates, a user's edit the bank later changes, merchants and odd
remittance text, foreign currency, a credit card, pagination (continuation
keys, a repeated key, 400/422 mid-list), 401, 429, 5xx and a balances-only
503, an expired consent, a removed account (404), unicode, the full-history
early fetch, pending sync turned off, and answers recorded from the Enable
Banking sandbox with `cmd/ebrecord`. How to run it and the scenario format:
[importcompare/README.md](importcompare/README.md).

A sync takes about 47 ms in Go against 92 ms in Rails (median over the
scenarios, same fake bank).

Risks: the bank's real answers vary more than the scenarios do. The only
recorded real answers come from the sandbox's Mock ASPSP, whose
transactions and balances are empty, so real banks' rows are only covered
through hand-written answers. Errors Go raises outside the paths Rails
spells (a database error, say) carry Go's text.

## Categorization jobs

`internal/categorize`, registered in `internal/jobqueue/jobs_cat.go`, runs
`CategorizeTransactionsJob` (enqueued after every family sync, by Go's
runner and by `internal/ebimport`) and `AutoCategorizeJob` (its AI batches,
and `POST /api/v1/transactions/auto_categorize`) on Go's queue when
`GO_JOBS=1`; with it off they go to Sidekiq as before.

- `Family#categorize_new_transactions`: the near-duplicate merchant fill
  (`SimilarMerchantFiller`/`SimilarMatcher`, its pool and self-copy rule),
  Bayes (`BayesCategorizer` with every `BayesSettings` option but
  `amount_field`, its training set, self-label rule, guard, threshold and
  `with_lock` recheck), each with Rails' debug log entry, then
  `AutoCategorizeJob` for the uncategorized, enrichable rest when the provider
  is configured and an admin has AI on. Writes as `Enrichable` does: the
  column and `updated_at`, the entry's touch, `clear_merchant_unlinked_association`,
  the superseded claims, `data_enrichments` found or created and saved when
  changed (metadata as Ruby writes it: `confidence` rounded half up, the
  settings digest), `lock_attr!` with `Time.current` in the job's zone.
  Floats are summed as Ruby's `Array#sum` (Kahan-Babuska) and products kept
  out of fused multiply-adds.
- `AutoCategorizeJob`: the first `items_per_call`, the rest re-enqueued after
  a success; `Family::AutoCategorizer` (the categorizable transactions and
  categories in the database's order, the request input and schema,
  `decisions_from` and `category_named`, `apply` under row locks, the log
  entry); `discard_on Provider::Openai::Error` and `retry_on
  RetryableError` (polynomially longer, 5 attempts) with `log_failure`.
- `Provider::Openai`: configuration from `ENV` first, then the settings
  table (YAML values; the access token decrypted with the key from
  `SECRET_KEY_BASE`, a value it does not decrypt used as stored), the JSON
  modes tried in turn, ruby-openai's URL (`File.join`), body (ActiveSupport
  JSON escaping), headers and per-read timeouts, Faraday's json and
  raise_error middlewares, and the error classes and messages
  (`"<status>: <provider message>"`, Faraday's own text, `Net::ReadTimeout
  with #<TCPSocket:(closed)>`).

Handed to Sidekiq before anything is written (`*syncs.HandOff`): Bayes
settings with `amount_field` on (`Math.log10` is libm's) or values Go is not
sure to coerce as Ruby does, non-UUID excluded categories, settings YAML Go
does not read, a stored token Go cannot decrypt for lack of
`SECRET_KEY_BASE` or whose payload is not a JSON string.

### Compare with Rails

`cmd/synccompare -prelude cmd/synccompare/categorize_prelude.sql
-fake-openai 0.0.0.0:PORT` with `scenarios-categorize.yml` (in-process) and
`scenarios-categorize-e2e.yml` (a Go server with `GO_JOBS=1` and the default
`GO_JOBS_CONCURRENCY=1`). The prelude seeds a history and new
transactions by label (`{{id:txn:<label>}}`); the fake OpenAI answers each
side in order (Rails at `/rails` through `host.docker.internal`, Go at
`/go`), and every request (path, headers with the token as a digest, body
byte for byte) is compared. `openai_env` sets Provider::Openai's variables
for both sides (`{{openai_base}}` is the side's fake); the Rails runner
refuses any URL but the fake's, Go's jobs get only the scenario's
environment and refuse the same. Retries show as `<retry wait N>`.
Scenarios: categorization after a sync, locks, transfers and excluded
entries left alone, its own locks and tuned settings, superseded claims,
consent and configuration, AI batches with the rest re-enqueued, partial and
invalid answers and unknown names, the JSON mode fallback, 400/422, 401,
404 with HTML, 429 (rate limit and out of credit), 5xx retried until the
attempts run out, timeouts, settings-based configuration turned off before
the rest runs, and the real API never reached.

Risks: Go's `math.Log`/`Exp` may differ from libm in the last bit, which
could flip a confidence exactly at the threshold or its third decimal; the
message of an answer whose JSON Ruby's parser rejects under a JSON content
type is Go's, not the json gem's; a proxy from `HTTP(S)_PROXY` is used as Go
reads it; rows read without `ORDER BY` (the AI batch, the categories) follow
the database's order as Rails' do, which is the same only on the same
physical rows.

## Not ported, or different on purpose

- Attachments and merchant logos (Active Storage uploads, downloads and deletes) stay on Rails for now: they are rarely used, and notes cover most of what an attachment was for. Go only lists attachment metadata, and hands any write that would move or purge a file to Rails.
- Every write goes to Rails when it has a query string, a body that is not a JSON object, or an id with a dot.
- Rails deletes an expired session when it sees one. Go does so on writes; on reads it only refuses it.
- Rails caches the dashboard totals. Go computes them on every request.
- `picture_url` on `/me` (see above).
