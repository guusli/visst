# Repository guidance

## Layout

- `server/`: the Go server, which answers the API, serves the app and runs the background jobs. Read [server/README.md](server/README.md) before changing it.
- `frontend/`: the React app. `src/style.css` and `src/styles/` hold the design tokens.
- `docs/api/openapi.yml`: the contract between them. The frontend's types are generated from it (`npm run api`), so change it together with the server.
- `compose.example.yml`, `Dockerfile` and `bin/backup.sh`: how it is run.

## Working in the repository

- Every query is limited to the signed-in user's family and the accounts they can see. Keep that boundary, and the role checks, in every change.
- Prefer the standard library and the dependencies that are there. New dependencies need a strong reason. Keep changes focused, readable and consistent with nearby code.
- Keep comments focused on non-obvious intent, constraints and current behavior, not on history. Update or remove stale comments when changing code.
- Return and wrap every Go error with what was being done. Log an incident that support needs with `internal/debuglog`.
- A schema change is a new file in `server/db/migrations`; leave the ones that have run, and `schema.sql`, as they are. Then run `sqlc generate` in `server/`.
- Never commit secrets. Settings come from environment variables, listed in `.env.example`.
- Enable Banking is the only bank connection. AI goes through an OpenAI-compatible server, for categories only.

## The app

- Use the functional tokens, such as `bg-container`, `text-primary` and `text-destructive`: no raw Tailwind palette classes or hex literals.
- Look in `src/ui.tsx` before building a button, field, dialog or menu by hand. Icons come from `lucide-react`.
- Check a changed page on a desktop and a phone, in light and dark.

## Checks

Run all of them before a pull request:

```sh
(cd server && go vet ./... && go test ./...)
npm install && npm run lint
(cd frontend && npm install && npm run build)
```

`TEST_DATABASE_URL` pointing at an empty throwaway database adds the test of the migrations.

- Commits use imperative subjects of at most 72 characters, with the reason in the body where it helps. Target `main` with small, cohesive changes.
- Pull requests explain the problem, the resulting behavior and how it was checked, with screenshots for changes to the app.
