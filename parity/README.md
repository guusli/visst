# Parity check (temporary)

Checks that the new frontend works the same when its reads come from the Go
API as when everything comes from Rails. It exists only for the migration:
**when Rails is gone, delete this folder.** Nothing outside it depends on it.

## How it works

`check.mjs` walks the frontend twice in Playwright:

1. Straight against Rails.
2. Through `proxy.mjs`, which sends `GET /api/v1/me`, `/accounts`, `/dashboard`
   and `/transactions` to Go and everything else to Rails.

At each step it compares the page's accessibility tree and the shapes of the
charts. It also lists failed API calls and console errors. Finally it changes
a transaction's category and changes it back, so a write reaches Rails with
the CSRF token Go handed out.

The walk covers the dashboard with three periods, the transaction list with
search, type, category and date filters, the accounts page, and the write.

## Run it

Rails and Go must both be running against the same database.

```sh
cd parity
npm install
npx playwright install chromium
COOKIE_FILE=/path/to/cookie.txt npm run check
```

`cookie.txt` holds a signed-in `Cookie` header value, for example `session_token=...`.
`RAILS_URL` (default `http://localhost:33000`), `GO_URL` (default
`http://localhost:33001`) and `PROXY_PORT` (default `33100`) change where it
looks.

The results go to `report/summary.md`, with a screenshot of every step for
each backend in `report/rails/` and `report/go/`. The exit code is 1 when
anything differs.

## Remove it

```sh
rm -rf parity
```
