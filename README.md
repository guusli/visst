# Visst

A small, self-hosted budget app: connect your bank through [Enable Banking](https://enablebanking.com), see every transaction, let AI put them in categories, and follow it all on a dashboard.

It is a stripped-back fork of [Sure](https://github.com/we-promise/sure), which is itself a community fork of Maybe Finance. It is not affiliated with or endorsed by Sure or Maybe Finance Inc.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dashboard-dark.webp">
  <img alt="The dashboard: cashflow, net worth, spending and outflows" src="docs/screenshots/dashboard-light.webp">
</picture>

## What it does

- **Accounts** come from Enable Banking only: checking and savings accounts, credit cards and loans.
- **Transactions**: search, filters, categories, tags, merchants, notes, attachments and transfer matching.
- **AI categories**: after every bank sync, or when you press "Categorize with AI". It never overwrites a category you picked.
- **Dashboard**: cashflow, net worth, spending and balances.
- **Sharing** with other people in your household, and sign-in with a password or a passkey.

## Get it running

See [Getting started](docs/getting-started.md): run it, connect your bank, turn on AI.

## Development

You need the Ruby version in `.ruby-version`, Node, PostgreSQL and Redis.

```sh
cp .env.local.example .env.local
bin/setup
bin/dev
```

Then visit http://localhost:3000. See the [development guide](docs/llm-guides/development.md) for tests and checks.

## License

Distributed under the [AGPLv3 license](LICENSE), like the projects it is based on. "Maybe" is a trademark of Maybe Finance, Inc.
