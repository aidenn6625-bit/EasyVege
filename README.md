# EasyVege

**Vegetable inventory and live B2B ordering that never oversells, never sells expired stock, and
can explain every kilo.**

[![CI](https://github.com/aidenn6625-bit/easyvege/actions/workflows/ci.yml/badge.svg)](https://github.com/aidenn6625-bit/easyvege/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.25-00ADD8?logo=go&logoColor=white)
![PostgreSQL](https://img.shields.io/badge/PostgreSQL-16-4169E1?logo=postgresql&logoColor=white)
![pgx](https://img.shields.io/badge/pgx-v5-336791)
![Tailwind CSS](https://img.shields.io/badge/Tailwind_CSS-v4-06B6D4?logo=tailwindcss&logoColor=white)
![JavaScript](https://img.shields.io/badge/Vanilla_JS-ES_modules-F7DF1E?logo=javascript&logoColor=black)
![Playwright](https://img.shields.io/badge/Playwright-e2e-2EAD33?logo=playwright&logoColor=white)
![Docker](https://img.shields.io/badge/Docker-distroless-2496ED?logo=docker&logoColor=white)
![Supabase](https://img.shields.io/badge/Supabase-Postgres-3FCF8E?logo=supabase&logoColor=white)
![Render](https://img.shields.io/badge/Render-API-46E3B7?logo=render&logoColor=white)
![Vercel](https://img.shields.io/badge/Vercel-frontend-000000?logo=vercel&logoColor=white)

**Live demo:** _coming soon: `https://<your-site>.vercel.app`_ · **API health:** _`https://<your-api>.onrender.com/health`_

Restaurants and cafés order vegetables for their company; the admin manages deliveries (batches
with expiry dates) and orders, and gets a Telegram alert for every new order. Under the hood every
stock movement is transactional, locked against races, and recorded in an append-only ledger.

## Screenshots

**Admin inventory:** live stock per vegetable, batches in FEFO order (expiring today in red,
tomorrow in amber), restock form, and the immutable ledger with all four movement types.

![Admin inventory dashboard with FEFO batch lists and the stock movement ledger](docs/screenshots/admin-inventory.png)

| Customer order | Double-click on *Confirm Order*: one order |
|---|---|
| ![Customer order page with live stock and an Out of Stock vegetable](docs/screenshots/customer-order.png) | ![Order modal showing request 1 created (201) and request 2 ignored as a duplicate (200)](docs/screenshots/customer-order-confirmed.png) |
| **Admin orders** | **Home: role selector and phone alerts** |
| ![Admin orders with active, expired and deleted orders and latest stock movements](docs/screenshots/admin-orders.png) | ![Home page with Customer Order and Admin Portal cards](docs/screenshots/home.png) |

<sub>Captured from the real app with demo data by `npm run screenshots` in `e2e/`.</sub>

## Engineering highlights

- **FEFO batch deduction with automatic spoilage.** Vegetables spoil by date, not by delivery
  order, so an order draws from the batch that **expires first** (`ORDER BY expiry_date, id`) and
  skips anything past its date. An expiry sweep runs at startup, every minute, and before every
  read. It writes off expired stock as `-spoilage` and releases 3-day order holds, so the dashboard
  never shows stock that can't be sold.

- **An immutable stock ledger.** Every change to a batch writes a ledger row in the **same
  transaction**: `+restock`, `-sale`, `-spoilage`, `+return`. Database `CHECK` constraints tie the
  sign to the reason and sales/returns to an order. Edits and deletes never rewrite history: they
  add `+return` then `-sale` rows. Any stock number can be explained, and the tests assert
  `quantity_remaining == SUM(ledger)` for every batch after every scenario.

- **Race-safe ordering: row locks, idempotency keys, post-commit notifications.** An order locks
  its products, then the batches (`SELECT … FOR UPDATE`), so concurrent buyers can't take the same
  last kilo: in the test, **25 simultaneous buyers race for 10 kg and exactly 10 succeed**. The
  idempotency key (created when the order form opens) is claimed with `INSERT … ON CONFLICT DO
  NOTHING` inside the transaction, so a double-click or network retry creates **one** order. A
  real double-click is verified in Playwright. The Telegram alert is sent only **after COMMIT** and in
  the background, so it never announces a rolled-back order and a slow messaging service never delays
  checkout.

## Architecture

```mermaid
flowchart LR
    B[Browser<br/>HTML + Tailwind + ES modules] -->|static files| V[Vercel]
    B -->|JSON / CORS| API[Go API<br/>net/http + pgx v5<br/>Docker on Render]
    API -->|transactions, row locks| DB[(PostgreSQL 16<br/>Supabase, via pooler)]
    API -->|after commit| T[Telegram Bot API] --> P[Owner phone]
```

## Data model

`batches` hold stock per delivery; `order_allocations` record which batch each order's stock came
from (so returns go back to the right batch); `stock_ledger` records every movement.
Full rules: [docs/ERD.md](docs/ERD.md).

```mermaid
erDiagram
    products ||--o{ batches           : "is delivered as"
    products ||--o{ order_items       : "is requested in"
    batches  ||--o{ order_allocations : "supplies"
    orders   ||--o{ order_items       : "requests"
    orders   ||--o{ order_allocations : "holds stock via"
    batches  ||--o{ stock_ledger      : "has movements"
    orders   |o--o{ stock_ledger      : "causes (sale / return)"

    products {
        bigint id PK
        text   name "unique"
        text   unit "kg, bunch, piece"
    }
    batches {
        bigint  id PK
        bigint  product_id FK
        numeric quantity_remaining "CHECK >= 0"
        date    expiry_date        "FEFO order"
    }
    orders {
        uuid        id PK
        text        company_name
        text        status          "active | expired | deleted"
        text        idempotency_key UK
        timestamptz expires_at      "created + 3 days"
    }
    order_items {
        uuid    order_id   FK
        bigint  product_id FK
        numeric quantity   "> 0"
    }
    order_allocations {
        uuid    order_id FK
        bigint  batch_id FK
        numeric quantity "taken from this batch"
    }
    stock_ledger {
        bigint  id PK
        bigint  batch_id      FK
        uuid    order_id      FK "sale / return only"
        numeric change_amount "sign must match reason"
        text    reason        "restock | sale | spoilage | return"
    }
```

## Tech stack

| Layer | Choice | Why |
|---|---|---|
| API | Go 1.25, standard `net/http` router, `pgx/v5` | Small, fast, explicit SQL and transactions; no framework magic |
| Database | PostgreSQL 16 (Supabase in production) | Row locks, `CHECK` constraints, partial indexes for FEFO |
| Frontend | HTML, Tailwind CSS (CDN), vanilla ES modules | No build step; deploys as static files |
| Notifications | Telegram Bot API | One HTTPS POST, free, rate-limited per bot (not per shared IP) |
| Tests | Go integration tests, Playwright (Chromium) | Real database and real browser, not mocks |
| CI/CD | GitHub Actions, Docker, Render, Vercel | Every push tested, including through a transaction pooler |

## Testing

- **Go integration tests** (`backend/`, against a real PostgreSQL, each in a throwaway database):
  validation (29 bad inputs return 400), a 25-buyer oversell race, concurrent duplicate submits,
  FEFO, expiry sweep, edit/delete returns, and the ledger invariant after every test.
- **Playwright end-to-end** (`e2e/`): health, FEFO via the UI, a real double-click on *Confirm
  Order*, UI and API validation, and admin delete with `+return`. Playwright starts the Go servers
  against a fresh database by itself.
- **CI** runs on every push: migrations + seed + schema smoke test; the Go suite **twice**,
  directly and through PgBouncer in transaction mode (the Supabase pooler setup); the production
  Docker build; and the Playwright suite (HTML report uploaded on failure).

## Run it locally

Requires Docker Desktop and Go 1.25+ (Node 20+ for the e2e tests).

```powershell
Copy-Item .env.example .env        # local defaults work as-is
docker compose up -d               # PostgreSQL 16 + migrations + sample data

cd backend
go run ./cmd/api                   # terminal 1: API on http://localhost:8080
go run ./cmd/web                   # terminal 2: frontend on http://localhost:5500
```

Open http://localhost:5500. Tests:

```powershell
cd backend; go test ./...                                       # Go unit + integration
cd e2e; npm install; npx playwright install chromium; npx playwright test   # browser e2e
```

To reset the local database: `docker compose down -v; docker compose up -d`.

## Deployment

Supabase (database) + Render (API, `render.yaml` + `backend/Dockerfile`) + Vercel (frontend,
`frontend/vercel.json`), all on free tiers. Step-by-step guide: **[DEPLOYMENT.md](DEPLOYMENT.md)**.

## API

| Method | Path | Purpose |
|---|---|---|
| GET | `/health` | `{"status":"ok","db":"connected"}`, or 500 if the database is unreachable |
| GET | `/api/products` | products with available (non-expired) stock and FEFO batch breakdown |
| POST | `/api/batches` | restock: `{product_id, quantity, expiry_date, arrival_date?}` |
| GET | `/api/ledger` | stock ledger, newest first; `?product_id=&order_id=&limit=` |
| POST | `/api/orders` | customer order: `{company_name, idempotency_key, items:[{product_id, quantity}]}` |
| GET | `/api/orders` | orders; default active + expired, `?status=deleted` or `?status=all` |
| POST | `/api/admin/orders` | manual order (same rules, no notification) |
| PUT | `/api/admin/orders/{id}` | edit `{company_name?, items?}` |
| DELETE | `/api/admin/orders/{id}` | mark deleted and return its stock |
| POST | `/api/admin/run-expiry` | run the expiry sweep now |
| GET | `/api/demo` | demo banner data: `{"enabled":false}`, or the reset interval and last/next reset times |
| POST | `/api/admin/demo/reset` | reset the demo data now (only with `DEMO_MODE=true`; `429` within a minute of the last reset) |

`201` created · `200` repeated `idempotency_key` (same order, no stock taken) · `400` invalid input
(`details` lists every bad field) · `404` unknown order · `409` insufficient stock (`details` shows
requested vs available). Quantities are JSON numbers with up to 3 decimals; dates are `YYYY-MM-DD`
(UTC calendar).

## Project structure

```
backend/
  cmd/api/              HTTP server (graceful shutdown, background expiry sweeper)
  cmd/web/              static file server for local frontend development
  internal/api/         routes, CORS, JSON in/out, error -> status mapping
  internal/inventory/   batches, FEFO allocation, stock ledger, exact decimal Qty type
  internal/orders/      create / edit / delete orders, RunExpirySweep
  internal/notify/      Telegram order alerts (sent after commit, token never logged)
  internal/demo/        public demo: scheduled reset to fresh sample data (DEMO_MODE)
  internal/db/          pgx pool (Supabase pooler aware), error helpers
  migrations/           versioned schema (NNNNNN_name.up/down.sql)
  Dockerfile            multi-stage build -> ~20 MB distroless image
frontend/               static site; config.js picks the API URL
e2e/                    Playwright tests and config
docs/ERD.md             schema diagram and stock-flow rules
.github/workflows/      CI
render.yaml             Render Blueprint for the API
DEPLOYMENT.md           production setup guide
```

## Known limitations

- The admin pages have **no authentication**: fine for a demo, required before real use.
  The public deployment runs with `DEMO_MODE=true`, so whatever visitors change is replaced with
  clean sample data every day at 00:00 UTC (or sooner from the banner's reset button).
- Expiry dates follow the **UTC** calendar.
- The vegetable catalogue is managed in SQL; stock and orders are managed in the app.
