// Shared fixtures and helpers for the EasyVege e2e tests.
import { test as base, expect } from "@playwright/test";
import pg from "pg";
import { e2eDbUrl } from "../scripts/db.js";

export const API_URL = process.env.E2E_API_URL ?? `http://localhost:${process.env.E2E_API_PORT ?? 18080}`;

/** UTC calendar date `days` from today, YYYY-MM-DD (the backend's expiry calendar is UTC). */
export function utcDate(days = 0) {
  return new Date(Date.now() + days * 86_400_000).toISOString().slice(0, 10);
}

/**
 * `test` with two additions:
 *  - every page is pointed at the e2e API before its scripts run
 *    (frontend/config.js reads window.EASYVEGE_API_BASE_URL);
 *  - `db`: a pg client on the e2e database, for creating products (the API
 *    has no endpoint for that) and checking rows directly.
 */
export const test = base.extend({
  page: async ({ page }, use) => {
    await page.addInitScript((url) => { window.EASYVEGE_API_BASE_URL = url; }, API_URL);
    await use(page);
  },
  db: async ({}, use) => {
    const client = new pg.Client({ connectionString: e2eDbUrl() });
    await client.connect();
    await use(client);
    await client.end();
  },
});
export { expect };

/**
 * Creates a vegetable with a unique name so every test (and every retry) has
 * its own product and stock. Returns {id, name, unit}.
 */
export async function createProduct(db, baseName, unit = "kg") {
  const name = `${baseName} ${Math.random().toString(36).slice(2, 6).toUpperCase()}`;
  const { rows } = await db.query(
    "INSERT INTO products (name, unit) VALUES ($1, $2) RETURNING id, name, unit", [name, unit]);
  // node-postgres returns BIGINT as a string; the API wants a JSON number.
  return { ...rows[0], id: Number(rows[0].id) };
}

// ---------------------------------------------------------------------------
// Direct API calls (setup and verification), via Playwright's request fixture
// ---------------------------------------------------------------------------

export async function apiJson(request, method, path, data) {
  const res = await request.fetch(API_URL + path, { method, data });
  const text = await res.text();
  return { status: res.status(), body: text ? JSON.parse(text) : null };
}

export async function getProduct(request, id) {
  const { body } = await apiJson(request, "GET", "/api/products");
  return body.find((p) => p.id === id);
}

export async function restockViaApi(request, productId, quantity, expiryDays) {
  const { status, body } = await apiJson(request, "POST", "/api/batches", {
    product_id: productId, quantity, expiry_date: utcDate(expiryDays),
  });
  expect(status, JSON.stringify(body)).toBe(201);
  return body;
}

export async function ledgerFor(request, productId) {
  const { body } = await apiJson(request, "GET", `/api/ledger?product_id=${productId}&limit=1000`);
  return body;
}

export async function ordersFor(request, companyName) {
  const { body } = await apiJson(request, "GET", "/api/orders?status=all");
  return body.filter((o) => o.company_name === companyName);
}

// ---------------------------------------------------------------------------
// Page helpers
// ---------------------------------------------------------------------------

/** The card (<article>) whose heading is exactly `name`. */
export function cardFor(page, name) {
  return page.locator("article").filter({ has: page.getByRole("heading", { name, exact: true }) });
}

/** Restocks through the Admin Inventory form and waits for the success toast. */
export async function restockViaUi(page, product, quantity, expiryDate) {
  await page.locator("#rs-product").selectOption(String(product.id));
  await page.locator("#rs-quantity").fill(String(quantity));
  await page.locator("#rs-expiry").fill(expiryDate);
  await page.getByRole("button", { name: "Add batch" }).click();
  await expect(page.locator("#toasts")).toContainText(`added: ${quantity} ${product.unit} of ${product.name}`);
}
