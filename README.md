# Visst

A small, self-hosted budget app: connect your bank through [Enable Banking](https://enablebanking.com), see every transaction, let AI put them in categories, and follow it all on a dashboard.

It began as a stripped-back fork of [Sure](https://github.com/we-promise/sure), which is itself a community fork of Maybe Finance, and has since been rewritten in Go and React. It is not affiliated with or endorsed by Sure or Maybe Finance Inc.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dashboard-dark.webp">
  <img alt="The dashboard" src="docs/screenshots/dashboard-light.webp">
</picture>

## What it does

- **Accounts** come from Enable Banking only: checking and savings accounts, credit cards and loans.
- **Transactions**: search, filters, categories, tags, merchants, notes, splitting and transfer matching.
- **AI categories**: after every bank sync, or when you press "Categorize with AI". It never overwrites a category you picked.
- **Dashboard**: cashflow and outflows.
- **Sharing** with other people in your household, and sign-in with a password or a passkey.

## Get it running

See [Getting started](docs/getting-started.md): run it, connect your bank, turn on AI. It is one small container next to PostgreSQL.

## Development

The server is in `server/` (Go) and the app in `frontend/` (React). They meet at the [API contract](docs/api/openapi.yml). You need Go 1.27, Node 24 and Docker.

```sh
docker run -d --name visst-dev-db -e POSTGRES_PASSWORD=dev -p 127.0.0.1:5433:5432 postgres:18

cd server
export DATABASE_URL="postgres://postgres:dev@localhost:5433/postgres?sslmode=disable"
export SECRET_KEY_BASE=$(openssl rand -hex 64)   # keep the same one for this database
export SELF_HOSTED=true RAILS_FORCE_SSL=false RAILS_ASSUME_SSL=false
go run ./cmd/visst-api create-user you@example.com
go run ./cmd/visst-api

# In another terminal
cd frontend && npm install && npm run dev
```

Then open the address Vite prints. [AGENTS.md](AGENTS.md) has the conventions and checks, and [server/README.md](server/README.md) how the server is put together.

## License

Distributed under the [AGPLv3 license](LICENSE), like the projects it is based on. "Maybe" is a trademark of Maybe Finance, Inc.
