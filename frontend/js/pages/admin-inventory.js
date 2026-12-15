// Admin Inventory dashboard: stock per vegetable, FEFO batch lists, restock
// form, manual expiry check and the stock ledger. Auto-refreshes.
import { api } from "../api.js";
import {
  $, html, render, renderNav, toast, autoRefresh, updatedLabel, errorBox,
  fmtQty, fmtDate, fmtDateTime, daysUntil, todayUTC, parseQuantity,
  reasonBadge, expiryBadge, stockBadge,
} from "../ui.js";

renderNav("inventory");

const LEDGER_LIMIT = 100;
let products = [];

const productName = (id) => products.find((p) => p.id === id)?.name ?? `Product #${id}`;
const productUnit = (id) => products.find((p) => p.id === id)?.unit ?? "";

// ---------------------------------------------------------------------------
// Loading
// ---------------------------------------------------------------------------

async function load() {
  try {
    const productId = $("#ledger-product").value;
    const [list, ledger] = await Promise.all([
      api.listProducts(),
      api.listLedger({ productId, limit: LEDGER_LIMIT }),
    ]);
    products = list;
    renderStock();
    renderBatches();
    renderProductSelects();
    renderLedger(ledger);
    render($("#load-error"), "");
    $("#updated").textContent = "· " + updatedLabel();
  } catch (err) {
    render($("#load-error"), errorBox(err));
  }
}

const refresh = autoRefresh(load);
$("#refresh").addEventListener("click", refresh);
$("#ledger-product").addEventListener("change", refresh);

// ---------------------------------------------------------------------------
// Stock cards and batch tables
// ---------------------------------------------------------------------------

function renderStock() {
  if (products.length === 0) {
    render($("#stock-cards"), html`<p class="text-sm text-slate-500">No vegetables in the catalogue yet.</p>`);
    return;
  }
  render($("#stock-cards"), products.map((p) => {
    const next = p.batches[0]; // batches come in FEFO order: soonest expiry first
    return html`
      <article class="card p-4">
        <div class="flex items-start justify-between gap-2">
          <h3 class="font-semibold text-slate-900">${p.name}</h3>
          ${stockBadge(p.available)}
        </div>
        <p class="mt-3 text-3xl font-bold tabular-nums ${Number(p.available) > 0 ? "text-slate-900" : "text-red-600"}">
          ${fmtQty(p.available)} <span class="text-base font-medium text-slate-500">${p.unit}</span>
        </p>
        <p class="mt-1 text-xs text-slate-500">
          ${p.batches.length} batch${p.batches.length === 1 ? "" : "es"}
          ${next ? html` · next expiry ${fmtDate(next.expiry_date)}` : ""}
        </p>
      </article>`;
  }));
}

function rowTone(expiryDate) {
  const d = daysUntil(expiryDate);
  if (d <= 0) return "bg-red-50/70";
  if (d <= 2) return "bg-amber-50/70";
  return "";
}

function renderBatches() {
  render($("#batch-lists"), products.map((p) => html`
    <section class="card overflow-hidden">
      <div class="flex items-center justify-between border-b border-slate-200 px-4 py-3">
        <h3 class="font-semibold text-slate-900">${p.name} batches</h3>
        <span class="text-xs text-slate-500">Used first → last (FEFO)</span>
      </div>
      ${p.batches.length === 0
        ? html`<p class="px-4 py-4 text-sm text-slate-500">No usable batches. Restock to sell ${p.name.toLowerCase()} again.</p>`
        : html`
          <div class="overflow-x-auto">
            <table class="table">
              <thead><tr>
                <th>Batch</th><th>Arrived</th><th>Expires</th><th class="num">Remaining</th><th>Status</th>
              </tr></thead>
              <tbody>
                ${p.batches.map((b) => html`
                  <tr class="${rowTone(b.expiry_date)}">
                    <td class="font-mono text-xs">#${b.id}</td>
                    <td>${fmtDate(b.arrival_date)}</td>
                    <td>${fmtDate(b.expiry_date)}</td>
                    <td class="num">
                      <span class="font-semibold">${fmtQty(b.quantity_remaining)}</span>
                      <span class="text-slate-400">/ ${fmtQty(b.quantity_initial)} ${p.unit}</span>
                    </td>
                    <td>${expiryBadge(b.expiry_date)}</td>
                  </tr>`)}
              </tbody>
            </table>
          </div>`}
    </section>`));
}

/**
 * Fills both vegetable selects, keeping whatever the user had chosen. Skipped
 * when the catalogue is unchanged, so auto-refresh never closes an open select.
 */
let selectsKey = "";
function renderProductSelects() {
  const key = products.map((p) => `${p.id}:${p.name}:${p.unit}`).join("|");
  if (key === selectsKey) return;
  selectsKey = key;
  const restock = $("#rs-product");
  const ledger = $("#ledger-product");
  const keepRestock = restock.value;
  const keepLedger = ledger.value;
  render(restock, html`<option value="">Choose a vegetable…</option>
    ${products.map((p) => html`<option value="${p.id}">${p.name} (${p.unit})</option>`)}`);
  render(ledger, html`<option value="">All</option>
    ${products.map((p) => html`<option value="${p.id}">${p.name}</option>`)}`);
  restock.value = keepRestock;
  ledger.value = keepLedger;
  $("#rs-unit").textContent = restock.value ? `(${productUnit(Number(restock.value))})` : "";
}

// ---------------------------------------------------------------------------
// Ledger
// ---------------------------------------------------------------------------

function renderLedger(entries) {
  if (entries.length === 0) {
    render($("#ledger-body"), html`<tr><td colspan="7" class="py-6 text-center text-slate-500">No stock movements yet.</td></tr>`);
    return;
  }
  render($("#ledger-body"), entries.map((e) => {
    const positive = Number(e.change_amount) > 0;
    return html`
      <tr>
        <td class="whitespace-nowrap text-slate-600">${fmtDateTime(e.created_at)}</td>
        <td class="font-medium">${e.product_name}</td>
        <td class="font-mono text-xs">#${e.batch_id}</td>
        <td>${reasonBadge(e.reason)}</td>
        <td class="num font-semibold ${positive ? "text-emerald-700" : "text-red-600"}">
          ${positive ? "+" : "−"}${fmtQty(Math.abs(e.change_amount))} <span class="font-normal text-slate-400">${productUnit(e.product_id)}</span>
        </td>
        <td class="font-mono text-xs text-slate-500" title="${e.order_id ?? ""}">${e.order_id ? e.order_id.slice(0, 8) : "—"}</td>
        <td class="text-slate-500">${e.note ?? ""}</td>
      </tr>`;
  }));
}

// ---------------------------------------------------------------------------
// Restock form
// ---------------------------------------------------------------------------

const today = todayUTC();
$("#rs-arrival").value = today;
$("#rs-arrival").max = today;
$("#rs-expiry").min = today;
$("#rs-product").addEventListener("change", (e) => {
  $("#rs-unit").textContent = e.target.value ? `(${productUnit(Number(e.target.value))})` : "";
});
$("#rs-arrival").addEventListener("change", (e) => {
  $("#rs-expiry").min = e.target.value > today ? e.target.value : today;
});

$("#restock-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const errorEl = $("#restock-error");
  const productId = Number($("#rs-product").value);
  const qty = parseQuantity($("#rs-quantity").value);
  const arrival = $("#rs-arrival").value;
  const expiry = $("#rs-expiry").value;

  // Same rules as the backend, checked here for instant feedback.
  const problems = [];
  if (!productId) problems.push("Choose a vegetable.");
  if (qty.error) problems.push(qty.error);
  if (!arrival) problems.push("Arrival date is required.");
  else if (arrival > today) problems.push("Arrival date cannot be in the future.");
  if (!expiry) problems.push("Expiry date is required.");
  else if (expiry < today) problems.push("Expiry date is in the past.");
  else if (arrival && expiry < arrival) problems.push("Expiry date must be on or after the arrival date.");
  if (problems.length) {
    render(errorEl, html`<div class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800" role="alert">
      <ul class="list-disc space-y-0.5 pl-5">${problems.map((p) => html`<li>${p}</li>`)}</ul></div>`);
    return;
  }

  const button = $("#rs-submit");
  button.disabled = true;
  render(errorEl, "");
  try {
    const batch = await api.restock({ product_id: productId, quantity: qty.value, arrival_date: arrival, expiry_date: expiry });
    toast(`Batch #${batch.id} added: ${fmtQty(batch.quantity_initial)} ${productUnit(productId)} of ${productName(productId)}`, "success");
    $("#rs-quantity").value = "";
    $("#rs-expiry").value = "";
    await refresh();
  } catch (err) {
    render(errorEl, errorBox(err, productName));
  } finally {
    button.disabled = false;
  }
});

// ---------------------------------------------------------------------------
// Manual expiry check
// ---------------------------------------------------------------------------

$("#run-expiry").addEventListener("click", async (e) => {
  const button = e.currentTarget;
  button.disabled = true;
  const out = $("#expiry-result");
  try {
    const res = await api.runExpiry();
    const spoiled = res.spoiled_batches;
    const expired = res.expired_orders;
    if (spoiled.length === 0 && expired.length === 0) {
      render(out, html`<div class="rounded-lg border border-slate-200 bg-white px-4 py-3 text-sm text-slate-600">
        <strong class="text-slate-900">Expiry check done:</strong> nothing to deduct. No expired batches with stock and no lapsed orders.
        <span class="text-slate-400">(${new Date().toLocaleTimeString()})</span></div>`);
    } else {
      render(out, html`<div class="rounded-lg border border-amber-200 bg-amber-50 px-4 py-3 text-sm text-amber-900">
        <p class="font-semibold">Expiry check deducted stock (${new Date().toLocaleTimeString()})</p>
        <ul class="mt-1 list-disc space-y-0.5 pl-5">
          ${spoiled.map((s) => html`<li>Batch #${s.batch_id} (${productName(s.product_id)}): −${fmtQty(s.quantity)} ${productUnit(s.product_id)} written off as spoilage</li>`)}
          ${expired.map((id) => html`<li>Order <span class="font-mono text-xs">${id.slice(0, 8)}</span> expired; its stock was returned</li>`)}
        </ul></div>`);
    }
    await refresh();
  } catch (err) {
    render(out, errorBox(err, productName));
  } finally {
    button.disabled = false;
  }
});
