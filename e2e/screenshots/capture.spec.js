// Seeds demo data and captures the README screenshots (see playwright.screenshots.config.js).
import path from "node:path";
import { fileURLToPath } from "node:url";
import { test, expect, API_URL, apiJson, cardFor, utcDate } from "../tests/helpers.js";

const OUT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..", "..", "docs", "screenshots");

// Runs top to bottom in one browser page: later shots depend on earlier data.
test.describe.configure({ mode: "serial" });

/** Waits until the page is fully rendered and settled, then saves a PNG. */
async function capture(page, name, { fullPage = false } = {}) {
  await expect(page.locator("#api-status")).toHaveText(/API online/);
  await page.evaluate(() => document.fonts.ready);
  await page.evaluate(() => document.getElementById("toasts")?.remove()); // no stray toasts
  await page.mouse.move(0, 0); // no hover states
  await page.waitForTimeout(300);
  await page.screenshot({ path: path.join(OUT, `${name}.png`), fullPage, animations: "disabled", caret: "hide" });
}

test("seed demo data and capture all pages", async ({ page, request, db }) => {
  test.setTimeout(120_000);

  // ---------------------------------------------------------------- data
  const ids = {};
  for (const [name, unit] of [["Tomato", "kg"], ["Carrot", "kg"], ["Spinach", "bunch"], ["Cabbage", "piece"], ["Okra", "kg"]]) {
    const { rows } = await db.query("INSERT INTO products (name, unit) VALUES ($1, $2) RETURNING id", [name, unit]);
    ids[name] = Number(rows[0].id);
  }

  // Deliveries: [product, qty, arrived days ago, expires in days]. Okra gets none (out of stock).
  const deliveries = [
    ["Tomato", 40, 4, 6], ["Tomato", 25, 1, 0],        // one expires today
    ["Carrot", 60, 6, 20], ["Carrot", 30, 2, 9], ["Carrot", 50, 0, 28],
    ["Spinach", 30, 1, 4], ["Spinach", 12, 3, 1],      // one expires tomorrow
    ["Cabbage", 48, 2, 12],
  ];
  for (const [p, qty, arrived, expires] of deliveries) {
    const res = await apiJson(request, "POST", "/api/batches", {
      product_id: ids[p], quantity: qty, arrival_date: utcDate(-arrived), expiry_date: utcDate(expires),
    });
    expect(res.status, JSON.stringify(res.body)).toBe(201);
  }
  // An old Tomato batch that expired yesterday with stock left: the sweep writes it off (-spoilage).
  await db.query(`
    WITH b AS (
      INSERT INTO batches (product_id, quantity_initial, quantity_remaining, arrival_date, expiry_date)
      VALUES ($1, 8, 8, CURRENT_DATE - 7, CURRENT_DATE - 1) RETURNING id, product_id
    ) INSERT INTO stock_ledger (product_id, batch_id, change_amount, reason, note)
      SELECT product_id, id, 8, 'restock', NULL FROM b`, [ids.Tomato]);
  // Show restocks at their delivery time, not "just now".
  await db.query(`
    UPDATE stock_ledger l SET created_at = b.arrival_date + TIME '07:30'
    FROM batches b WHERE l.batch_id = b.id AND l.reason = 'restock'`);

  const order = async (company, key, items) => {
    const res = await apiJson(request, "POST", "/api/orders", {
      company_name: company, idempotency_key: key,
      items: items.map(([p, q]) => ({ product_id: ids[p], quantity: q })),
    });
    expect(res.status, JSON.stringify(res.body)).toBe(201);
    return res.body;
  };
  await order("Green Leaf Cafe", "demo-1", [["Tomato", 12], ["Spinach", 6]]);
  await order("Hotel Sentral KL", "demo-2", [["Carrot", 35], ["Cabbage", 10]]);
  await order("Kopi Corner", "demo-3", [["Spinach", 4]]);
  const expiring = await order("Nasi Lemak House", "demo-4", [["Carrot", 8]]);
  const cancelled = await order("Bistro Bangsar", "demo-5", [["Tomato", 5], ["Cabbage", 6]]);

  await apiJson(request, "DELETE", `/api/admin/orders/${cancelled.id}`);        // -> +return
  await db.query(`UPDATE orders SET created_at = now() - INTERVAL '4 days', expires_at = now() - INTERVAL '2 hours'
                  WHERE id = $1`, [expiring.id]);
  const sweep = await apiJson(request, "POST", "/api/admin/run-expiry");          // -> +return, -spoilage
  expect(sweep.body.expired_orders).toEqual([expiring.id]);
  // The expired Tomato batch was already written off by the sweep that runs before each order.
  const { rows: spoiled } = await db.query("SELECT count(*)::int AS n FROM stock_ledger WHERE reason = 'spoilage'");
  expect(spoiled[0].n).toBe(1);

  // --------------------------------------------------------------- pages
  await page.goto("/index.html");
  await page.locator("#admin-phone").fill("+60 12-345 6789");
  await page.locator("#ntfy-topic").fill("easyvege-orders-7f3c9a1e5b2d4c60");
  await page.locator("#ntfy-topic").evaluate((el) => { el.blur(); el.scrollLeft = 0; }); // no focus ring
  await capture(page, "home");

  await page.goto("/admin-inventory.html");
  await expect(page.locator("#stock-cards article")).toHaveCount(5);
  await expect(page.locator("#ledger-body tr").first()).not.toContainText("Loading");
  await capture(page, "admin-inventory", { fullPage: true });

  await page.goto("/admin-orders.html");
  await expect(page.locator("#order-list article")).toHaveCount(5);
  await capture(page, "admin-orders");

  await page.goto("/customer.html");
  await expect(cardFor(page, "Okra")).toContainText("Out of Stock");
  await capture(page, "customer-order");

  // The confirmation modal after a real double-click (with network latency, as in the e2e test).
  // Latency grows per request so the two clicks reach the server in click order: request 1
  // creates the order and request 2 is the ignored duplicate, which reads naturally.
  let sent = 0;
  await page.route(`${API_URL}/api/orders`, async (route) => {
    if (route.request().method() === "POST") await new Promise((r) => setTimeout(r, 400 + 200 * sent++));
    await route.continue();
  });
  await cardFor(page, "Carrot").getByRole("button", { name: "Order" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Company name").fill("Green Leaf Cafe");
  await dialog.getByLabel(/Quantity/).fill("15");
  await dialog.getByRole("button", { name: "Confirm Order" }).dblclick();
  await expect(dialog.locator("#om-responses")).toContainText("duplicate ignored");
  await capture(page, "customer-order-confirmed");
});
