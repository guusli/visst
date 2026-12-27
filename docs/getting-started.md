# Getting started

## 1. Run it

You need [Docker](https://docs.docker.com/engine/install/).

```bash
git clone https://github.com/guusli/visst.git && cd visst
cp compose.example.yml compose.yml
cp .env.example .env
```

In `.env`, set `SECRET_KEY_BASE` to the output of `openssl rand -hex 64`, and `POSTGRES_PASSWORD` to a password of your own, of letters and digits. Keep a copy of `SECRET_KEY_BASE`: your bank credentials can't be decrypted without it.

```bash
docker compose up -d --build
```

## 2. Give it an HTTPS address

Enable Banking sends you back to this address and passkeys only work on it, so do this first. With [Tailscale](https://tailscale.com) on the machine that runs Docker, and MagicDNS and HTTPS turned on for your tailnet:

```bash
tailscale serve --bg 3000
```

It prints your address, such as `https://machine.tailnet.ts.net`. Set `APP_DOMAIN=machine.tailnet.ts.net` in `.env` and run `docker compose up -d` again.

## 3. Create your account

There is no sign-up page. This prints a password to sign in with, which you then change under **Settings > You**:

```bash
docker compose exec web /visst create-user you@example.com
```

The first account is the administrator. To add someone to your household, invite them under **Settings > Household** and send them the link it shows. Running `create-user` again makes a separate household.

If someone forgets their password, this prints a new one and signs them out everywhere:

```bash
docker compose exec web /visst reset-password you@example.com
```

## 4. Connect your bank

1. Create an application in the [Enable Banking control panel](https://enablebanking.com/cp/applications) and download its private key.
2. Add `https://<your address>/enable_banking_items/callback` to its redirect URLs.
3. In the app, open **Settings > Banks**, paste the application ID and private key, pick your bank and approve the connection.
4. Back in the app, choose what kind of account each one is.

When the bank ends the connection, usually after 90 to 180 days, the app shows a "Reconnect" button.

## 5. Turn on AI categories

1. Add an OpenAI key under **Settings > Server**, or as `OPENAI_ACCESS_TOKEN` in `.env`. Another server with the same API, such as Ollama, works too: set its address and model there.
2. Turn on AI under **Settings > You**. Transaction names, amounts and merchants are then sent to that provider.

New transactions get a category after every bank sync. A category you pick yourself is never overwritten.

## Back up and restore

```bash
docker compose run --rm backup create            # one backup, now
docker compose --profile backup up -d backup     # one a day, the last seven kept
```

They go to `backups/`, each with the database and your `.env`, so keep them private. To put one back:

```bash
docker compose stop web
docker compose run --rm --entrypoint pg_restore backup --clean --if-exists -d sure_production /backups/<backup>/db.dump
docker compose start web
```

## Update

```bash
docker compose run --rm backup create
git pull
docker compose up -d --build
```

The server updates the database itself when it starts.

## Delete an account

The app can turn an account off, which hides it, but not delete it. [delete-account.sql](delete-account.sql) does that, and says how to run it.

## Move from the Rails version

The database stays as it is, and so do sign-ins, passkeys and bank connections.

1. Make a backup with the version you run now.
2. `git pull`, then replace `compose.yml` with the new `compose.example.yml`, keeping what you changed in it. Keep `.env`: `SECRET_KEY_BASE` and the `POSTGRES_` and `ACTIVE_RECORD_ENCRYPTION_` values must stay the same.
3. `docker compose up -d --build --remove-orphans`, which also stops the Rails, Sidekiq and Redis containers.

If the server then says that the database is from an older Rails version, start commit `c54ff2ed1` with its own `compose.example.yml` once, and repeat these steps.

Attachments and pictures that were uploaded are not shown any more. Their files stay in the `app-storage` volume.
