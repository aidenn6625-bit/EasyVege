# Deploying EasyVege

Everything below runs on free tiers: **Supabase** (PostgreSQL), **Render** (Go API in Docker),
**Vercel** (static frontend) and **ntfy.sh** (phone push notifications).

```mermaid
flowchart LR
    U[Browser] -->|HTML / JS| V[Vercel<br/>frontend/]
    U -->|JSON API + CORS| R[Render<br/>Go API, Docker]
    R -->|pgx, TLS, port 6543| S[(Supabase<br/>PostgreSQL via pooler)]
    R -->|POST after commit| N[ntfy.sh] -->|push| P[Admin phone]
```

Do the steps in this order: each one needs a value from the one before.

| Step | You get | Used in |
|---|---|---|
| 1. Supabase | `DB_URL` | Render |
| 2. Render | API URL, e.g. `https://easyvege-api.onrender.com` | `frontend/config.js` |
| 3. Vercel | Site URL, e.g. `https://easyvege.vercel.app` | Render `ALLOWED_ORIGINS` |
| 4. Verify | `/health`, a live order, a push on your phone | |
| 5. Keep it alive | An uptime monitor, a self-cleaning demo | Your LinkedIn / CV link |

You need the repository on GitHub (it is: `aidenn6625-bit/easyvege`) and accounts on the
three services. All three can sign in with GitHub.

---

## 1. Supabase: database

### 1.1 Create the project
1. Go to https://supabase.com/dashboard, **New project**.
2. Name `easyvege`, plan **Free**.
3. **Database password:** click *Generate a password* and save it in your password manager.
   You need it for `DB_URL`.
4. **Region:** *Southeast Asia (Singapore)*, the same region as the Render service in `render.yaml`.
   Close regions keep every query fast.
5. **Create new project** and wait about 2 minutes until it shows *Healthy*.

### 1.2 Apply the schema migration
1. Left sidebar, **SQL Editor**, **New query**.
2. Open `backend/migrations/000001_init_schema.up.sql` from this repo, copy **all** of it, paste, **Run**.
   Expected result: *Success. No rows returned.*
3. **Table Editor** now lists 6 tables: `products`, `batches`, `orders`, `order_items`,
   `order_allocations`, `stock_ledger`.

Apply future migrations (`000002_...up.sql` and so on) the same way, in number order. Never run
`backend/seeds/`: that is development sample data.

<details>
<summary>Alternative: apply migrations from your terminal with Docker</summary>

Use the **Session pooler** connection string (port 5432) from *Connect* (see 1.5):

```powershell
docker run --rm -v "${PWD}/backend/migrations:/m" postgres:16-alpine `
  psql "postgres://postgres.<ref>:<password>@aws-0-<region>.pooler.supabase.com:5432/postgres?sslmode=require" `
  -v ON_ERROR_STOP=1 -f /m/000001_init_schema.up.sql
```
</details>

### 1.3 Close the auto-generated REST API to these tables
Supabase exposes every table in the `public` schema through its Data API. EasyVege doesn't use
that API: the Go backend connects directly. Turn on Row Level Security with **no policies** so the
Data API returns nothing. The backend connects as the table owner (`postgres`), so it is not
affected. Run in the SQL Editor:

```sql
ALTER TABLE products          ENABLE ROW LEVEL SECURITY;
ALTER TABLE batches           ENABLE ROW LEVEL SECURITY;
ALTER TABLE orders            ENABLE ROW LEVEL SECURITY;
ALTER TABLE order_items       ENABLE ROW LEVEL SECURITY;
ALTER TABLE order_allocations ENABLE ROW LEVEL SECURITY;
ALTER TABLE stock_ledger      ENABLE ROW LEVEL SECURITY;
```

### 1.4 Add your vegetables
**Public demo (`DEMO_MODE=true`, the default in `render.yaml`): skip this step.** The demo reset
loads its own sample vegetables, batches and orders, and replaces anything you add here.

For a real shop (`DEMO_MODE=false`), the catalogue is managed in SQL (stock and orders are
managed in the app). Run, with your own list:

```sql
INSERT INTO products (name, unit) VALUES
  ('Tomato', 'kg'), ('Carrot', 'kg'), ('Spinach', 'bunch'), ('Cabbage', 'piece');
```

You'll add stock (batches) from the Admin Inventory page once the site is live.

### 1.5 Copy the connection string (`DB_URL`)
1. Click **Connect** at the top of the project page.
2. Under **Connection String**, choose **Transaction pooler** (port **6543**), type *URI*.
3. Copy it, replace `[YOUR-PASSWORD]` with the database password, and add `?sslmode=require`:

```
postgres://postgres.<project-ref>:<password>@aws-0-ap-southeast-1.pooler.supabase.com:6543/postgres?sslmode=require
```

Why these choices:
- **Pooler host, not `db.<ref>.supabase.co`:** the direct host is IPv6-only on the free plan,
  and Render can't connect to IPv6 addresses.
- **Port 6543 (transaction pooling):** each transaction may run on a different server connection,
  which breaks pgx's default cached prepared statements (`prepared statement "stmtcache_..." already exists`).
  The API detects port 6543 and switches to the simple protocol automatically
  (`backend/internal/db/db.go`); CI runs the whole Go test suite through PgBouncer in transaction
  mode to keep it that way. You don't need to add anything to the URL.
- If the password contains `@`, `#`, `/` or `%`, URL-encode it (`@` → `%40`, `#` → `%23`,
  `/` → `%2F`, `%` → `%25`), or generate one without them.

---

## 2. Render: Go API

### 2.1 Create the service from the Blueprint
1. Go to https://dashboard.render.com, **New**, **Blueprint**.
2. Connect GitHub if asked and pick the **easyvege** repository. Render reads `render.yaml`
   (Docker build of `backend/Dockerfile`, free plan, Singapore, health check `/health`).
3. Render asks for the three secret values:

   | Key | Value |
   |---|---|
   | `DB_URL` | the Supabase URI from step 1.5 |
   | `ALLOWED_ORIGINS` | `https://easyvege.vercel.app` for now; you'll correct it in step 3.4 |
   | `NTFY_TOPIC` | a long random topic, e.g. `easyvege-orders-7f3c9a1e5b2d4c60` (keep it private) |
   | `NTFY_TOKEN` | optional for now: your ntfy.sh access token, see step 4.3 (leave empty to start) |

   `EXPIRY_SWEEP_INTERVAL` is preset to `1m`, and Render sets `PORT` itself.
4. **Apply**. The first build takes 2-4 minutes. In the service's **Logs** you should see:

   ```
   msg="connected to database" host=aws-0-ap-southeast-1.pooler.supabase.com port=6543 query_exec_mode="simple protocol"
   msg="EasyVege API listening" addr=:10000 ...
   ```

5. Copy the service URL from the top of the page, e.g. `https://easyvege-api.onrender.com`.
   If the name was taken, Render adds a suffix; use whatever it shows.

### 2.2 Check it
```powershell
Invoke-RestMethod https://easyvege-api.onrender.com/health
# status db
# ------ --
# ok     connected
```
(or `curl https://easyvege-api.onrender.com/health` returns `{"db":"connected","status":"ok"}`)

### Good to know
- **Deploys:** `autoDeployTrigger: checksPass` deploys each new commit on `main` that touches
  `backend/` only after GitHub CI is green. If Render rejects that field, replace it with
  `autoDeploy: true`.
- **Free-tier sleep:** the service sleeps after about 15 minutes without traffic. The next request
  wakes it in about a minute, so the site may show "API offline" briefly. Expiry stays correct:
  the sweep runs on startup and before every read, not only on the timer.
- **Without the Blueprint:** New, **Web Service**, pick the repo, Language **Docker**,
  Dockerfile path `backend/Dockerfile`, Docker build context `backend`, instance type **Free**,
  Health Check Path `/health`, then add the same environment variables.

---

## 3. Vercel: frontend

### 3.1 Point the frontend at the API
Edit `frontend/config.js` and set your Render URL (no trailing slash):

```js
const PRODUCTION_API_URL = "https://easyvege-api.onrender.com";
```

When the page is opened from `localhost` it still uses `http://localhost:8080`, so local
development is unchanged. Commit and push.

### 3.2 Import the project
1. Go to https://vercel.com/new and import the **easyvege** repository.
2. **Root Directory:** click *Edit* and choose `frontend`. This matters: it is what makes
   `frontend/vercel.json` apply.
3. **Framework Preset:** *Other*. Leave **Build Command** empty and **Output Directory** as the
   default: there is nothing to build.
4. **Deploy**.

### 3.3 Note the URL
The production URL is shown on the project page, e.g. `https://easyvege.vercel.app`
(Vercel may add a suffix such as `easyvege-abc.vercel.app`). `vercel.json` gives clean URLs
(`/admin-inventory` as well as `/admin-inventory.html`) and basic security headers.

### 3.4 Allow the site to call the API (CORS)
In Render, open the service, **Environment**, and set `ALLOWED_ORIGINS` to the exact Vercel URL:
scheme + host, no path, no trailing slash. Add more with commas (e.g. a custom domain).

```
https://easyvege.vercel.app
```

**Save Changes**; Render restarts the service. Preview deployments (`easyvege-git-...vercel.app`)
are blocked unless you add them too.

---

## 4. Verify the live system

### 4.1 Health endpoint
Open `https://<your-render-url>/health` in a browser:

```json
{"db":"connected","status":"ok"}
```

A `500` with `"db":"disconnected"` means the API runs but cannot reach Supabase (see Troubleshooting).

### 4.2 The site
1. Open your Vercel URL. The top-right pill should turn green: **API online** (allow up to a
   minute if Render was asleep).
2. **Admin Inventory**, **Restock Batch**: add stock for a vegetable with an expiry date a few
   days ahead. The stock card and the ledger (`+ restock`) update.

### 4.3 Live push notification on your phone
1. Install **ntfy** on your phone: Google Play / F-Droid (Android) or the App Store (iPhone).
   Allow notifications.
2. In the app tap **+** (*Subscribe to topic*), enter exactly the `NTFY_TOPIC` you set on Render,
   leave the server as `ntfy.sh`, and subscribe.
3. Optional check: on the site's **Home** page enter the same topic and press
   **Send test notification**. It should arrive within seconds.
4. Open **Customer Order** on the live site, order a vegetable with any company name, and
   confirm. Within a few seconds the phone shows:

   ```
   New order: Green Leaf Cafe
   Tomato: 5 kg
   Order 6f1c... - hold expires 2026-12-19 10:04 UTC
   ```

   The push is sent only after the order's database transaction has committed, and only for new
   customer orders (not for a repeated submit, and not for orders the admin creates).

#### 4.3.1 Recommended: authenticate with an ntfy access token
ntfy.sh limits anonymous messages **per IP address**, and Render's free tier sends outgoing
traffic from IP addresses shared with many other apps. When those apps use up the allowance,
your pushes fail and Render's logs show
`ntfy notification failed ... authenticated=false err="ntfy returned 429 Too Many Requests"`.
With a token, ntfy.sh counts the limit per account instead.

1. Sign up (free) at https://ntfy.sh, top right **Sign up**.
2. **Account**, **Access tokens**, **Create access token**. Copy it (it starts with `tk_`).
   It is a secret: don't commit it or paste it anywhere public.
3. Render, your service, **Environment**: add `NTFY_TOKEN` = the token. **Save, rebuild, and
   deploy**. The logs then show `ntfy notifications enabled (authenticated with NTFY_TOKEN)`.
4. Place another customer order (step 4.3, item 4) and check that the push arrives.

Optional: under **Account**, **Reserved topics**, reserve your `NTFY_TOPIC` so nobody else can
read or post to it. Then log in to the same account in the phone app (Settings, **Manage users**,
server `https://ntfy.sh`) so the app can still read the topic. The Home page's
**Send test notification** button posts without a token, so it stops working for a reserved topic
unless you allow everyone to write to it; test with an order instead.

---

## 5. Keep the public demo alive (for a year or more)

Goal: someone opens your link from LinkedIn months from now, on any evening, and gets a working
site with clean sample data. Three free-tier behaviours work against that, and each has a fix.

| Problem | What a visitor would see | Fix |
|---|---|---|
| Earlier visitors changed or deleted data (no logins) | A messy or empty demo | `DEMO_MODE` resets everything daily (5.1) |
| Render sleeps after ~15 idle minutes | 30-60 s blank wait on the first click | Uptime monitor pings it (5.2) |
| Supabase pauses a project after 7 days of no activity | **API up, database down** | The same pings keep the database busy (5.2) |

### 5.1 Turn on the daily demo reset
1. **Supabase, SQL Editor:** run `backend/migrations/000002_demo_state.up.sql` (as in step 1.2).
   *Table Editor* now also lists `demo_state`, with RLS enabled.
2. **Render, Environment:** check that `DEMO_MODE` is `true` and `DEMO_RESET_INTERVAL` is `24h`.
   They come from `render.yaml`; add them by hand if your service was not created from the
   Blueprint. **Save, rebuild, and deploy**.
3. **Render, Logs** should show:

   ```
   level=WARN msg="DEMO_MODE is on: all data is replaced with sample data on schedule" reset_interval=24h0m0s
   level=INFO msg="demo data reset" when=startup
   ```

   `demo reset failed ... is migration 000002 applied?` means step 1 was skipped. The site keeps
   working without the banner; apply the migration and redeploy.
4. Open the site: an amber **Live demo** banner shows the next reset time. Click
   **Reset demo data now** once to check it.

How it works: the time of the last reset is stored in the database. On every start, and every
minute while running, the API checks whether a scheduled reset (00:00 UTC) has passed since then;
if so, it wipes all tables and reloads sample data with dates relative to today, so the data never
goes stale. Because the check runs on start-up before the API accepts requests, a service that
slept through midnight still serves clean data to its first visitor.

### 5.2 Add a free uptime monitor
1. Sign up at https://uptimerobot.com (free plan).
2. **New monitor**: type **HTTP(s)**, URL `https://<your-render-url>/health`, interval **5 minutes**.
3. Alert contact: your email. You'll hear about outages before a recruiter does.

Every ping wakes Render if needed and the API then queries the database every minute (expiry
sweep, demo check), which keeps Supabase active. One always-on service uses about 730 of Render's
750 free instance-hours a month: **don't run a second free Render service on the same account**.
Check after the first week that Supabase still shows the project as *Healthy*, not *Paused*.

Avoid GitHub Actions cron for this: GitHub turns off scheduled workflows in repositories with no
commits for 60 days.

### 5.3 Upkeep checklist

| When | Check |
|---|---|
| Once after setup | UptimeRobot shows *Up*; the banner shows; Supabase is *Healthy* after 7 days |
| Monthly (2 minutes) | Open the site; read UptimeRobot's emails if any; Render dashboard has no warnings |
| Before an interview | Open `/health` a minute early, place one order, check the push arrives |
| Any email from Render, Supabase, Vercel, ntfy or UptimeRobot | Read it: free-plan changes are announced by email |
| When you no longer need it | Pause the UptimeRobot monitor; Render and Supabase then sleep and pause on their own |

---

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Render logs: `prepared statement "stmtcache_..." already exists` | `DB_URL` uses a transaction pooler on a port other than 6543. Use the 6543 URI, or add `&default_query_exec_mode=simple_protocol`. |
| `password authentication failed` | With the pooler the user is `postgres.<project-ref>`, not `postgres`. Check the password and URL-encode special characters. |
| Timeout / `network is unreachable` on `db.<ref>.supabase.co` | That host is IPv6-only; use the pooler host from step 1.5. |
| `/health` returns 500 after a quiet week | Free Supabase projects pause after 7 days without activity. Open the dashboard and **Restore**, then set up step 5.2 so it does not happen again. |
| Site says **API offline**, browser console shows *blocked by CORS policy* | `ALLOWED_ORIGINS` on Render must exactly match the site's origin (https, no trailing slash). |
| Site says **API offline**, no CORS error | Render is waking up (wait a minute), or `PRODUCTION_API_URL` in `frontend/config.js` is wrong. |
| No push on the phone | Topic in the app must equal `NTFY_TOPIC` exactly. Render logs show `ntfy notification failed` if sending failed; the order itself is still saved. |
| No **Live demo** banner | `DEMO_MODE` is not `true` on Render, or migration 000002 is missing (Render logs say `demo reset failed`). |
| Render logs: `ntfy returned 429 Too Many Requests` | ntfy.sh's per-IP limit, shared with other Render apps. Set `NTFY_TOKEN` (step 4.3.1). |
| Render logs: `ntfy returned 401` or `403` | `NTFY_TOKEN` is wrong or revoked, or the topic is reserved by another account. Create a new token, or pick another topic. |

## Before sharing the link widely
- **The admin pages and `/api/admin/*` endpoints have no login.** Anyone with the URL can restock,
  edit or delete orders. That's fine for a portfolio demo with sample data. Before real use, add
  authentication (e.g. a shared admin token checked by middleware, or Supabase Auth).
- **ntfy.sh topics are public by name.** Keep `NTFY_TOPIC` long and random, and don't commit it,
  or reserve it with an account (step 4.3.1). Never commit `NTFY_TOKEN` either.
- **Dates are UTC.** Batch expiry and "today" follow the database's UTC calendar.
