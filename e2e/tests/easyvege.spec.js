// End-to-end tests: real browser -> real frontend -> real Go API -> real PostgreSQL.
// Each test creates its own uniquely named vegetable, so tests are independent.
import {
  test, expect, API_URL, utcDate, createProduct, apiJson, getProduct,
  restockViaApi, restockViaUi, ledgerFor, ordersFor, cardFor,
} from "./helpers.js";

// ---------------------------------------------------------------------------
// 1. Health check
// ---------------------------------------------------------------------------

test("health check: GET /health reports the database as connected", async ({ request }) => {
  const res = await request.get(`${API_URL}/health`);
  expect(res.status()).toBe(200);
  expect(await res.json()).toEqual({ status: "ok", db: "connected" });
});

test("navigation bar links all four pages and shows the API as online", async ({ page }) => {
  await page.goto("/index.html");
  await expect(page.locator("#api-status")).toHaveText(/API online/);
  for (const [link, heading] of [
    ["Admin Inventory", "Inventory"],
    ["Admin Orders", "Orders"],
    ["Customer Order", "Order fresh vegetables"],
    ["Home", "Who is using EasyVege?"],
  ]) {
    await page.getByRole("navigation", { name: "Main" }).getByRole("link", { name: link }).click();
    await expect(page.getByRole("heading", { level: 1 })).toHaveText(heading);
  }
});

// ---------------------------------------------------------------------------
// 2. FEFO: the batch that expires first is sold first
// ---------------------------------------------------------------------------

test("FEFO: an order is taken from the earlier-expiring batch first and logged as -sale", async ({ page, request, db }) => {
  const kale = await createProduct(db, "Kale");

  // Admin restocks two batches. The LATER-expiring one is added first, so
  // FEFO (not arrival order / FIFO) is what makes the second one go first.
  await page.goto("/admin-inventory.html");
  await restockViaUi(page, kale, 10, utcDate(9));
  await restockViaUi(page, kale, 6, utcDate(3));
  await expect(cardFor(page, kale.name)).toContainText("16");

  const [soon, later] = (await getProduct(request, kale.id)).batches; // API lists FEFO order
  expect(soon.expiry_date).toBe(utcDate(3));
  expect(later.expiry_date).toBe(utcDate(9));

  // Customer orders 8 kg: 6 must come from the sooner batch, 2 from the later one.
  await page.goto("/customer.html");
  await cardFor(page, kale.name).getByRole("button", { name: "Order" }).click();
  const dialog = page.getByRole("dialog");
  await dialog.getByLabel("Company name").fill("FEFO Bistro");
  await dialog.getByLabel(/Quantity/).fill("8");
  await dialog.getByRole("button", { name: "Confirm Order" }).click();
  await expect(dialog).toContainText("Order confirmed for FEFO Bistro");

  const after = await getProduct(request, kale.id);
  expect(after.available).toBe(8);
  expect(after.batches.map((b) => [b.id, b.quantity_remaining])).toEqual([[later.id, 8]]); // sooner batch emptied

  const [order] = await ordersFor(request, "FEFO Bistro");
  expect(order.allocations.map((a) => [a.batch_id, a.quantity])).toEqual([[soon.id, 6], [later.id, 2]]);

  const sales = (await ledgerFor(request, kale.id)).filter((e) => e.reason === "sale");
  expect(sales.map((e) => [e.batch_id, e.change_amount, e.order_id]).sort())
    .toEqual([[soon.id, -6, order.id], [later.id, -2, order.id]].sort());

  // The dashboard shows the same: one batch left with 8 of 10, and two "- sale" ledger rows.
  await page.goto("/admin-inventory.html");
  const batchTable = page.locator("#batch-lists > section").filter({ has: page.getByRole("heading", { name: `${kale.name} batches` }) });
  await expect(batchTable.locator("tbody tr")).toHaveCount(1);
  await expect(batchTable.locator("tbody tr")).toContainText(`#${later.id}`);
  await expect(batchTable.locator("tbody tr")).toContainText("8 / 10 kg");

  await page.locator("#ledger-product").selectOption(String(kale.id));
  const saleRows = page.locator("#ledger-body tr").filter({ hasText: "− sale" });
  await expect(saleRows).toHaveCount(2);
  await expect(saleRows.filter({ hasText: `#${soon.id}` })).toContainText("−6");
  await expect(saleRows.filter({ hasText: `#${later.id}` })).toContainText("−2");
});

// ---------------------------------------------------------------------------
// 3. Double-click idempotency
// ---------------------------------------------------------------------------

test("double-clicking Confirm Order sends the same idempotency_key twice and creates one order", async ({ page, request, db }) => {
  const leek = await createProduct(db, "Leek", "bunch");
  await restockViaApi(request, leek.id, 20, 5);
  const company = `Double Click ${leek.id} Ltd`;

  // Record every POST /api/orders the page sends, with the server's status.
  const sent = [];
  page.on("request", (req) => {
    if (req.method() === "POST" && req.url() === `${API_URL}/api/orders`) sent.push(req.postDataJSON());
  });
  const statuses = [];
  page.on("response", (res) => {
    if (res.request().method() === "POST" && res.url() === `${API_URL}/api/orders`) statuses.push(res.status());
  });

  // Simulate real network latency. Locally the API answers in a few ms, so the
  // first request would finish (and the modal switch to "confirmed") before
  // the second click lands. With latency, both clicks happen while the first
  // request is still in flight, which is the case idempotency must handle.
  await page.route(`${API_URL}/api/orders`, async (route) => {
    if (route.request().method() === "POST") await new Promise((r) => setTimeout(r, 400));
    await route.continue();
  });

  await page.goto("/customer.html");
  await cardFor(page, leek.name).getByRole("button", { name: "Order" }).click();
  const dialog = page.getByRole("dialog");
  const keyShown = await dialog.locator("#om-key").textContent(); // generated when the modal opened
  await dialog.getByLabel("Company name").fill(company);
  await dialog.getByLabel(/Quantity/).fill("5");
  await dialog.getByRole("button", { name: "Confirm Order" }).dblclick();

  await expect(dialog.locator("#om-responses li")).toHaveCount(2);
  await expect.poll(() => statuses.length).toBe(2);

  expect(sent).toHaveLength(2);
  expect(sent[0].idempotency_key).toBe(keyShown);
  expect(sent[1].idempotency_key).toBe(keyShown);
  expect(statuses.sort()).toEqual([200, 201]); // one created, one recognised as a duplicate
  await expect(dialog.locator("#om-responses")).toContainText("order created");
  await expect(dialog.locator("#om-responses")).toContainText("duplicate ignored");

  // Exactly one order, and stock deducted once.
  expect(await ordersFor(request, company)).toHaveLength(1);
  expect((await getProduct(request, leek.id)).available).toBe(15);
  expect((await ledgerFor(request, leek.id)).filter((e) => e.reason === "sale")).toHaveLength(1);

  // Admin Orders shows a single card for the company.
  await page.goto("/admin-orders.html");
  await expect(page.locator("#order-list article").filter({ hasText: company })).toHaveCount(1);
  await expect(page.locator("#stock-list")).toContainText(new RegExp(`${leek.name}\\s*15`));
});

// ---------------------------------------------------------------------------
// 4. Validation and out-of-stock
// ---------------------------------------------------------------------------

test("validation: the UI blocks an empty company name and over-stock quantities, and the API returns 400 for invalid input", async ({ page, request, db }) => {
  const cabbage = await createProduct(db, "Cabbage");
  const okra = await createProduct(db, "Okra"); // never restocked: stock 0
  await restockViaApi(request, cabbage.id, 4, 5);

  let posts = 0;
  page.on("request", (req) => {
    if (req.method() === "POST" && req.url() === `${API_URL}/api/orders`) posts++;
  });

  await page.goto("/customer.html");

  // Out of stock: badge shown, ordering disabled.
  const okraCard = cardFor(page, okra.name);
  await expect(okraCard).toContainText("Out of Stock");
  await expect(okraCard.getByRole("button")).toBeDisabled();

  await cardFor(page, cabbage.name).getByRole("button", { name: "Order" }).click();
  const dialog = page.getByRole("dialog");
  const confirm = dialog.getByRole("button", { name: "Confirm Order" });

  // Empty company name.
  await dialog.getByLabel("Company name").fill("");
  await dialog.getByLabel(/Quantity/).fill("2");
  await confirm.click();
  await expect(dialog.locator("#om-error")).toContainText("Company name is required");

  // More than is available.
  await dialog.getByLabel("Company name").fill("Too Hungry Co");
  await dialog.getByLabel(/Quantity/).fill("10");
  await confirm.click();
  await expect(dialog.locator("#om-error")).toContainText("Only 4 kg available");

  // Zero.
  await dialog.getByLabel(/Quantity/).fill("0");
  await confirm.click();
  await expect(dialog.locator("#om-error")).toContainText("greater than 0");

  expect(posts).toBe(0); // nothing invalid ever reached the server
  await dialog.getByRole("button", { name: "Cancel" }).click();

  // The API rejects the same input on its own (e.g. a client that skips the UI).
  const item = (quantity) => [{ product_id: cabbage.id, quantity }];
  const cases = [
    [{ company_name: "", idempotency_key: "v-1", items: item(1) }, "company_name"],
    [{ company_name: "   ", idempotency_key: "v-2", items: item(1) }, "company_name"],
    [{ company_name: "X", idempotency_key: "v-3", items: item(0) }, "items[0].quantity"],
    [{ company_name: "X", idempotency_key: "v-4", items: item(-2) }, "items[0].quantity"],
    [{ company_name: "X", items: item(1) }, "idempotency_key"],
    [{ company_name: "X", idempotency_key: "v-5", items: [] }, "items"],
  ];
  for (const [body, field] of cases) {
    const res = await apiJson(request, "POST", "/api/orders", body);
    expect(res.status, JSON.stringify(body)).toBe(400);
    expect(res.body.details.map((d) => d.field)).toContain(field);
  }
  const malformed = await request.fetch(`${API_URL}/api/orders`, {
    method: "POST", headers: { "Content-Type": "application/json" }, data: "{not json",
  });
  expect(malformed.status()).toBe(400);

  // Over-stock through the API is a 409, not a partial order.
  const tooMuch = await apiJson(request, "POST", "/api/orders",
    { company_name: "Too Hungry Co", idempotency_key: `v-6-${cabbage.id}`, items: item(10) });
  expect(tooMuch.status).toBe(409);
  expect(tooMuch.body.details[0]).toMatchObject({ product_id: cabbage.id, requested: 10, available: 4 });

  // None of it changed anything.
  expect((await getProduct(request, cabbage.id)).available).toBe(4);
  expect(await ordersFor(request, "Too Hungry Co")).toHaveLength(0);
});

// ---------------------------------------------------------------------------
// 5. Admin delete returns stock (+return)
// ---------------------------------------------------------------------------

test("admin delete: the order is marked deleted and +return restores stock in the dashboard and ledger", async ({ page, request, db }) => {
  const pumpkin = await createProduct(db, "Pumpkin");
  await restockViaApi(request, pumpkin.id, 12, 6);
  const company = `Delete Me ${pumpkin.id} Co`;
  const created = await apiJson(request, "POST", "/api/orders", {
    company_name: company, idempotency_key: `del-${pumpkin.id}`, items: [{ product_id: pumpkin.id, quantity: 5 }],
  });
  expect(created.status).toBe(201);
  expect((await getProduct(request, pumpkin.id)).available).toBe(7);

  await page.goto("/admin-orders.html");
  const card = page.locator("#order-list article").filter({ hasText: company });
  await expect(card).toContainText("Active");
  await expect(card).toContainText("Holds stock until");

  await card.getByRole("button", { name: "Delete" }).click();
  const confirm = page.getByRole("dialog");
  await expect(confirm).toContainText(`Delete order for ${company}?`);
  await confirm.getByRole("button", { name: "Delete order" }).click();

  await expect(card).toContainText("Deleted");
  await expect(card.getByRole("button", { name: "Delete" })).toHaveCount(0);
  await expect(page.locator("#toasts")).toContainText("stock returned");
  await expect(page.locator("#moves-list")).toContainText("+ return");

  // Backend state.
  const [order] = await ordersFor(request, company);
  expect(order.status).toBe("deleted");
  expect(order.allocations).toEqual([]);
  expect((await getProduct(request, pumpkin.id)).available).toBe(12);
  const returns = (await ledgerFor(request, pumpkin.id)).filter((e) => e.reason === "return");
  expect(returns.map((e) => [e.change_amount, e.order_id, e.note])).toEqual([[5, order.id, "order deleted"]]);

  // Inventory dashboard: stock back to 12 and a "+ return" ledger row.
  await page.goto("/admin-inventory.html");
  await expect(cardFor(page, pumpkin.name)).toContainText("12");
  await page.locator("#ledger-product").selectOption(String(pumpkin.id));
  const returnRow = page.locator("#ledger-body tr").filter({ hasText: "+ return" });
  await expect(returnRow).toHaveCount(1);
  await expect(returnRow).toContainText("+5");
  await expect(returnRow).toContainText("order deleted");
});
