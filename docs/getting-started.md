# Getting started

## 1. Run it

You need [Docker](https://docs.docker.com/engine/install/).

```bash
git clone https://github.com/guusli/visst.git && cd visst
cp compose.example.yml compose.yml
cp .env.example .env
```

In `.env`, set `SECRET_KEY_BASE` to the output of `openssl rand -hex 64`, and `POSTGRES_PASSWORD` to a password of your own. Keep a copy of `SECRET_KEY_BASE`: your bank credentials can't be decrypted without it.

```bash
docker compose up -d --build
```

## 2. Give it an HTTPS address

Enable Banking sends you back to this address and passkeys only work on it, so do this first. With [Tailscale](https://tailscale.com) on the machine that runs Docker, and MagicDNS and HTTPS turned on for your tailnet:

```bash
tailscale serve --bg 3000
```

It prints your address, such as `https://machine.tailnet.ts.net`. Set `APP_DOMAIN=machine.tailnet.ts.net` in `.env` and run `docker compose up -d` again.

Open that address and create your account. The first one is the administrator. Then close sign-ups under **Settings > Self-Hosting**.

## 3. Connect your bank

1. Create an application in the [Enable Banking control panel](https://enablebanking.com/cp/applications) and download its private key.
2. Add `https://<your address>/enable_banking_items/callback` to its redirect URLs.
3. In the app, open **Settings > Bank sync**, paste the application ID and private key, pick your bank and approve the connection.
4. Back in the app, choose what kind of account each one is.

When the bank ends the connection, usually after 90 to 180 days, the app shows a "Reconnect" button.

## 4. Turn on AI categories

1. Add an OpenAI key under **Settings > Self-Hosting**. Another server with the same API, such as Ollama, works too: set its address and model there.
2. Turn on AI under **Settings > Preferences**. Transaction names, amounts and merchants are then sent to that provider.

New transactions get a category after every bank sync. A category you pick yourself is never overwritten.

## Update and back up

```bash
docker compose run --rm backup create
git pull
docker compose up -d --build
```

## Moving from Sure

You can bring your accounts, transactions, categories and tags along. Update Sure to its latest version first, and leave it as it is afterwards: you work on a copy, so it stays your way back.

1. In your Sure folder, stop the app and copy the database:

   ```bash
   docker compose stop web worker
   docker compose exec -T db sh -c 'pg_dump -Fc -U "$POSTGRES_USER" "$POSTGRES_DB"' > sure.dump
   ```

2. Follow step 1 above in a new folder, but don't start the app yet. In `.env`, use the **same** `SECRET_KEY_BASE` as Sure, and the same `ACTIVE_RECORD_ENCRYPTION_*` values if you had set any.

3. Copy `sure.dump` to that folder, load it, and see what would change:

   ```bash
   docker compose build
   docker compose up -d --wait db redis
   docker compose exec -T db sh -c 'pg_restore --no-owner -U "$POSTGRES_USER" -d "$POSTGRES_DB"' < sure.dump
   docker compose run --rm web bin/rails db:migrate
   docker compose run --rm web bin/rails sure:convert
   ```

4. Convert, and start the app:

   ```bash
   docker compose run --rm web bin/rails "sure:convert[1]"
   docker compose up -d
   ```

Investment, crypto, property and other accounts become plain accounts that keep their balance and its month-end history. Trades, budgets, rules, goals and the connections to other banks are removed from the copy. An Enable Banking connection keeps working if the app has the same address; otherwise add the new callback URL and reconnect. To connect an account that used another bank connection, open it and choose to link it. Attached files are not copied.
