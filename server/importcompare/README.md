# Import compare

Checks that the Go port of an Enable Banking item sync
(`internal/ebimport`) has exactly the effects of Rails'
`EnableBankingItem::Syncer`. For each scenario `cmd/importcompare`:

1. puts both database copies (`wc_rails_split`, `wc_go_split`) back to their
   writecompare snapshot and empties both Redis DBs (4 for Rails, 5 for Go);
2. runs the scenario's `setup_sql` on both copies;
3. loads the scenario's canned Enable Banking answers into the fake
   (each side gets its own copy);
4. runs `perform_sync` and then `perform_post_sync` on the scenario's sync:
   in Rails through one `rails runner` process kept in `visst-wc-rails-eb`
   (in the family's time zone, as `Sync#perform` does), then in Go in-process
   (`ebimport.PerformSync` / `PerformPostSync`);
5. compares, normalized as writecompare does (new UUIDs, timestamps of the
   run, encrypted values, numbers): every row each side changed, the
   sequences, the Sidekiq jobs and other Redis keys, every request each side
   sent the fake (method, path, query, headers, JWT), and the errors each
   side raised.

JSON held in a string, such as the plaintext of an encrypted jsonb column
(`raw_payload`, `raw_transactions_payload`; Postgres keeps those as
`{"h":...,"p":...}` objects, which are decrypted too) or `syncs.sync_stats`,
shows as two things: `....<encrypted random>` (or `.<text>`), the exact text
(a SHA-256 when long, so key order, escapes and number formatting count),
and `....json.a.b[0]`, one line per leaf, to see where it differs.

## Run

```sh
importcompare/run.sh                 # every scenario of importcompare/scenarios.yml
importcompare/run.sh -run smoke -show
importcompare/run.sh -scenarios importcompare/other.yml -rails-log /tmp/rails.log
```

Needs `visst-wc-rails-eb` on `wc_rails_split` with Redis DB 4
(`RAILS_DB=wc_rails_split RAILS_REDIS_DB=4 writecompare/wc.sh up-eb`). The
runner points `Provider::EnableBanking::BASE_URL` at the container's
`ENABLE_BANKING_BASE_URL` itself and refuses to start if it would call the
real API. Flags: `-run`, `-show` (Rails' effects), `-max-diffs`, `-repeat`,
`-slack`, `-fake-eb`, `-rails-container`, `-rails-log`.

## Scenarios

```yaml
fixtures:                 # anchors, ignored by the tool
  connected: &connected |
    UPDATE enable_banking_items SET ...;
scenarios:
  - name: "first import"
    sync_id: 5c5c5c5c-0000-4000-8000-000000000001   # a syncs row setup_sql inserts
    setup_sql: *connected
    enable_banking:
      - method: GET
        path: /accounts/<uuid>/transactions
        query: { transaction_status: PDNG, continuation_key: k1 }   # optional
        status: 200          # default
        body: { transactions: [] }
    ignore_paths: []         # as writecompare
    ignore_columns: []       # table.column
    expect_error: "..."      # optional: what perform_sync raises on both sides
```

A canned answer goes to the first request with its method and path (query
left out) that has not had one yet and whose query has the `query` params
with those values (`""` or null: the param must be absent). Anything else
gets a 404.

In the whole file `${TODAY}`, `${D-3}` and `${D+2}` become dates relative to
today (UTC); in `setup_sql`, `${NOW}` becomes a timestamp taken once per
scenario, the same on both copies. Use fixed old timestamps for rows the
setup inserts, so they are not taken for the run's.

`before` runs steps ahead of the compared sync, on both copies, to build
the state a later sync meets (an earlier import, a user's edit):

```yaml
    before:
      - sync_id: 5c5c...0002     # optional: run this sync (perform_sync and
        enable_banking: [...]    #   post-sync) with these answers
        sql: "..."               # optional: SQL run first
        after: "..."             # optional: SQL run after the sync
```

A step's errors must be the same on both sides. The first step's start
counts as the start of the run, so rows the steps write are normalized as
the run's own.

`expect_different: true` and `go_setup_sql` (Go copy only) are for checking
the tool itself.

## Recorded answers

`cmd/ebrecord` records a real connection's Enable Banking answers as canned
answers, for a scenario that replays them through both sides:

```sh
set -a; . /path/to/env-with-the-app-key; set +a   # SECRET_KEY_BASE etc., never printed
go run ./cmd/ebrecord -db 'postgres://.../db' -item <enable_banking_items.id> \
  -out recorded.yml -as-fixture
```

It reads the item's session and its accounts as the importer would, calls
the API (`-base-url`, default the real one) for the session, each account's
details, balances and booked and pending transactions with every page, and
writes them as `enable_banking:` answers. `-as-fixture` rewrites the session
and account ids to the fixture connection's; `-stored` answers transactions
with the rows stored in `raw_transactions_payload` instead of calling the
API; `-since-days N` records an incremental sync's requests. It prints no
key, token or cookie. The scenario "recorded: Enable Banking sandbox, Mock
ASPSP" was recorded so (that bank's sandbox returns empty transactions and
balances).
