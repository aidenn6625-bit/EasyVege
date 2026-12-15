# EasyVege

Vegetable inventory dashboard + customer live ordering.
Go + PostgreSQL backend, vanilla HTML/Tailwind/JS frontend.

```
backend/
  cmd/api/            HTTP server entrypoint
  cmd/web/            tiny static file server for the frontend (local dev only)
  internal/api/       routes, CORS, JSON in/out, error -> status mapping
  internal/inventory/ products, batches, FEFO allocation, stock ledger, Qty type
  internal/orders/    create / edit / delete orders, RunExpirySweep
  internal/notify/    ntfy push notifications (sent after commit)
  internal/config/, db/, apperr/, testdb/   settings, pool, error types, test databases
  migrations/         versioned schema (golang-migrate naming: NNNNNN_name.up/down.sql)
  seeds/              dev-only sample data (never run in production)
  scripts/            docker init script, schema smoke test
frontend/             static site: vanilla HTML + Tailwind (CDN) + ES modules, no build step
  config.js           API base URL (edit per environment)
  index.html, admin-inventory.html, admin-orders.html, customer.html
  js/api.js           one function per backend endpoint
  js/ui.js            nav, badges, safe HTML templating, dialogs, auto-refresh
  js/pages/*.js       one module per page
e2e/                  Playwright browser tests (tests/easyvege.spec.js), config, DB reset script
.github/workflows/    CI: migrations + Go tests, Playwright e2e
docs/ERD.md           schema diagram + stock-flow rules
docker-compose.yml    local PostgreSQL 16
.env.example          copy to .env
```

## Local database

Requires Docker Desktop.

```powershell
Copy-Item .env.example .env          # then set POSTGRES_PASSWORD (and the same password in DB_URL)
docker compose up -d                 # first start applies migrations/*.up.sql, then seeds/*.sql
docker compose logs db               # look for "easyvege: applying ..." lines and no ERROR
Get-Content backend/scripts/smoke_test.sql | docker compose exec -T db psql -U easyvege -d easyvege -v ON_ERROR_STOP=1
```

The init script only runs on an **empty** data volume. To re-run migrations from scratch:

```powershell
docker compose down -v; docker compose up -d
```

## Production (Supabase)

Apply `backend/migrations/*.up.sql` in order, either in the Supabase SQL editor or with
`migrate -path backend/migrations -database "$DB_URL" up`. Do **not** apply `backend/seeds/`.

## Backend (Go)

Requires Go 1.25+ and the local database running (see above). Configuration comes from `.env`
(found automatically from `backend/`) or real environment variables, which take precedence.

```powershell
cd backend
go run ./cmd/api          # serves on :8080 (PORT); Ctrl+C shuts down gracefully
go test ./...             # unit + integration tests against easyvege-db
```

The tests never touch the `easyvege` dev database: each one creates a throwaway
`easyvege_test_*` database in the same container, applies `migrations/*.up.sql`, and drops it.

### API

| Method | Path | Purpose |
|---|---|---|
| GET | `/health` | `{"status":"ok","db":"connected"}`, or 500 if the DB is unreachable |
| GET | `/api/products` | products with available (non-expired) stock and FEFO batch breakdown |
| POST | `/api/batches` | restock: `{product_id, quantity, expiry_date, arrival_date?}` |
| GET | `/api/ledger` | stock ledger, newest first; `?product_id=&order_id=&limit=` |
| POST | `/api/orders` | customer order: `{company_name, idempotency_key, items:[{product_id, quantity}]}` |
| GET | `/api/orders` | orders; default active + expired, `?status=deleted` or `?status=all` |
| POST | `/api/admin/orders` | manual order (same body and rules, no notification) |
| PUT | `/api/admin/orders/{id}` | edit `{company_name?, items?}`; items replace the order's items |
| DELETE | `/api/admin/orders/{id}` | mark deleted and return its stock |
| POST | `/api/admin/run-expiry` | run the expiry sweep now |

Status codes: `201` order/batch created, `200` repeated `idempotency_key` (existing order returned,
no stock deducted), `400` invalid input (`details` lists every bad field), `404` unknown order,
`409` insufficient stock (`details` shows requested vs available) or editing a non-active order.

Quantities are JSON numbers with up to 3 decimals (`2.5`). Dates are `YYYY-MM-DD`. "Today" and
batch expiry use the database's `CURRENT_DATE` (UTC in docker and on Supabase).

**Expiry sweep:** expires active orders past `expires_at` (returns their stock) and writes off
stock in batches past `expiry_date`. It runs at startup, every `EXPIRY_SWEEP_INTERVAL` (default 1m),
before every read and stock change, and on demand via `/api/admin/run-expiry`.

## Frontend

Plain static files: no Node, no build. Pages load Tailwind from its CDN, so the browser needs
internet access. The API address is set in `frontend/config.js` (default `http://localhost:8080`);
the page's origin must be listed in `ALLOWED_ORIGINS`.

Run locally (two terminals, both from `backend/`, with `docker compose up -d` already done):

```powershell
go run ./cmd/api          # terminal 1: API on http://localhost:8080
go run ./cmd/web          # terminal 2: frontend on http://localhost:5500
```

Then open http://localhost:5500. Pages: Home (`index.html`), Admin Inventory, Admin Orders,
Customer Order. Opening the HTML files directly (`file://`) does not work: ES modules and CORS
need a real origin.

## End-to-end tests (Playwright)

Requires Node 20+, Go, and the local database running. From `e2e/`:

```powershell
npm install                        # first time only
npx playwright install chromium    # first time only
npx playwright test                # whole suite
npx playwright show-report         # HTML report of the last run
```

`npx playwright test` needs nothing else running: it recreates an `easyvege_e2e` database (on the
server in `DB_URL`), starts `go run ./cmd/api` on :18080 and `go run ./cmd/web` on :15500 against it
with `NTFY_TOPIC` empty, runs the tests in Chromium, and stops both servers. Your dev database and
any dev servers on :8080 / :5500 are not touched.

## CI

`.github/workflows/ci.yml` runs on every push and pull request, each job with its own PostgreSQL 16
service container:

- **Migrations + Go tests:** applies `backend/migrations/*.up.sql` and the seed, runs the schema
  smoke test, then `go vet ./...` and `go test ./...`.
- **Playwright e2e:** installs Chromium and runs `npx playwright test`; on failure the HTML report,
  traces and screenshots are uploaded as the `playwright-report` artifact.
