# Journix backend

Go API for the Journix trading journal. Runs as a single Vercel Go function (`api/index.go`);
`vercel.json` rewrites every `/api/*` request to it. All logic lives in `app/`.

| Endpoint | |
|---|---|
| `POST /api/login` `{"password"}` | sets a 30-day HttpOnly session cookie |
| `GET /api/trades?from=YYYY-MM-DD&to=YYYY-MM-DD` | trades in range (with `rr`, `r` computed) |
| `POST /api/trades`, `PUT /api/trades/{id}` | multipart: `executed_at`, `level`, `sl_pips`, `tp_pips`, `result` (`profit`/`loss`), `notes`, optional `chart`/`zoom` images |
| `DELETE /api/trades/{id}` | |
| `GET /api/trades/{id}/chart`, `/zoom` | the screenshot |
| `POST /api/extract` (multipart `image`) | Claude reads SL/TP pips, level, date, time, result off a chart screenshot |

R maths: R:R = TP / SL. A profit is worth +R:R, a loss −1R.

## Env vars

| Name | |
|---|---|
| `DATABASE_URL` | Postgres (set automatically by the Neon integration). The table is created on first request. |
| `APP_PASSWORD` | the login password. Use a long random one: there is no rate limit. Changing it logs out every session. Empty = everything locked. |
| `ANTHROPIC_API_KEY` | for screenshot extraction (`claude-opus-5-5`, ~1–2¢ per screenshot) |

## Local

```sh
vercel env pull .env.local           # or write DATABASE_URL / APP_PASSWORD / ANTHROPIC_API_KEY yourself
set -a; source .env.local; set +a
go run ./cmd/local                   # http://localhost:8080
go test ./...
```

## Deploy

```sh
vercel link
vercel install neon                  # provisions Postgres, sets DATABASE_URL
vercel env add APP_PASSWORD
vercel env add ANTHROPIC_API_KEY
vercel deploy --prod
```
