// Customer Order page: live stock per vegetable and an order confirmation modal.
//
// Idempotency: the idempotency_key is generated when the modal OPENS, not when
// "Confirm Order" is clicked. Every click in the same modal sends the same key,
// so a double-click (or a retry after a network error) creates exactly one
// order: the server answers 201 the first time and 200 with the same order for
// any repeat, without taking stock again. Closing and reopening the modal starts
// a new order with a new key.
import { api } from "../api.js";
import {
  $, html, render, renderNav, autoRefresh, updatedLabel, errorBox, describeError,
  openDialog, fmtQty, fmtDateTime, fmtRelative, parseQuantity, stockBadge,
} from "../ui.js";

renderNav("customer");

const COMPANY_KEY = "easyvege.companyName"; // remembered between visits for convenience
let products = [];

// ---------------------------------------------------------------------------
// Product grid
// ---------------------------------------------------------------------------

async function load() {
  try {
    products = await api.listProducts();
    renderGrid();
    render($("#load-error"), "");
    $("#updated").textContent = "· " + updatedLabel();
  } catch (err) {
    render($("#load-error"), errorBox(err));
  }
}

const refresh = autoRefresh(load);
$("#refresh").addEventListener("click", refresh);

function renderGrid() {
  if (products.length === 0) {
    render($("#product-grid"), html`<p class="text-sm text-slate-500">No vegetables are listed yet.</p>`);
    return;
  }
  render($("#product-grid"), products.map((p) => {
    const inStock = Number(p.available) > 0;
    return html`
      <article class="card flex flex-col p-5 ${inStock ? "" : "bg-slate-50"}">
        <div class="flex items-start justify-between gap-2">
          <h2 class="text-lg font-semibold text-slate-900">${p.name}</h2>
          ${stockBadge(p.available)}
        </div>
        <p class="mt-4 text-sm text-slate-500">Available now</p>
        <p class="text-3xl font-bold tabular-nums ${inStock ? "text-slate-900" : "text-slate-400"}">
          ${fmtQty(p.available)} <span class="text-base font-medium text-slate-500">${p.unit}</span>
        </p>
        <button type="button" class="${inStock ? "btn-primary" : "btn-secondary"} mt-5" data-order="${p.id}" ${inStock ? "" : html`disabled`}>
          ${inStock ? "Order" : "Out of Stock"}
        </button>
      </article>`;
  }));
}

$("#product-grid").addEventListener("click", (e) => {
  const b = e.target.closest("[data-order]");
  if (b && !b.disabled) openOrder(Number(b.dataset.order));
});

// ---------------------------------------------------------------------------
// Order modal
// ---------------------------------------------------------------------------

const dialog = $("#order-dialog");
let current = null; // {product, idempotencyKey, requests, order}

function openOrder(productId) {
  const p = products.find((x) => x.id === productId);
  if (!p) return;

  // Fresh key per modal opening: this is what makes double-submits safe.
  current = { product: p, idempotencyKey: crypto.randomUUID(), requests: 0, order: null };

  $("#om-title").textContent = `Order ${p.name}`;
  $("#om-available").textContent = `${fmtQty(p.available)} ${p.unit} available`;
  $("#om-unit").textContent = `(${p.unit})`;
  $("#om-key").textContent = current.idempotencyKey;
  $("#om-company").value = localStorage.getItem(COMPANY_KEY) ?? "";
  $("#om-quantity").value = "";
  $("#om-quantity").max = p.available;
  $("#om-fields").classList.remove("hidden");
  $("#om-confirm").classList.remove("hidden");
  $("#om-cancel").textContent = "Cancel";
  render($("#om-error"), "");
  render($("#om-success"), "");
  render($("#om-responses"), html`<li data-placeholder class="px-3 py-2 text-slate-400">Nothing sent yet.</li>`);

  openDialog(dialog);
  ($("#om-company").value ? $("#om-quantity") : $("#om-company")).focus();
}

dialog.addEventListener("close", () => {
  current = null;
  refresh(); // show the stock after the order
});

// The button is deliberately NOT disabled while a request is in flight: a fast
// double-click really sends two requests, and both carry the same key.
$("#order-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (!current || current.order) return; // already confirmed in this modal
  const ctx = current;
  const errorEl = $("#om-error");

  const company = $("#om-company").value.trim();
  const qty = parseQuantity($("#om-quantity").value);
  const problems = [];
  if (!company) problems.push("Company name is required.");
  if (qty.error) problems.push(qty.error);
  else if (qty.value > Number(ctx.product.available)) {
    problems.push(`Only ${fmtQty(ctx.product.available)} ${ctx.product.unit} available.`);
  }
  if (problems.length) {
    render(errorEl, html`<div class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800" role="alert">
      <ul class="list-disc space-y-0.5 pl-5">${problems.map((m) => html`<li>${m}</li>`)}</ul></div>`);
    return;
  }
  render(errorEl, "");
  localStorage.setItem(COMPANY_KEY, company);

  const n = ++ctx.requests;
  const line = addResponseLine(n);
  setConfirmBusy(true);
  try {
    const { status, data } = await api.createOrder({
      company_name: company,
      idempotency_key: ctx.idempotencyKey,
      items: [{ product_id: ctx.product.id, quantity: qty.value }],
    });
    if (current !== ctx) return; // modal was closed meanwhile
    showResponse(line, n, status, data);
    if (!ctx.order) {
      ctx.order = data;
      showSuccess(data);
    }
  } catch (err) {
    if (current !== ctx) return;
    // 400 / 409 / network errors leave nothing behind on the server (the
    // transaction rolled back), so the customer can fix the form and retry;
    // the retry reuses the same key, which is still unused.
    showResponse(line, n, err.status, null, err);
    if (!ctx.order) render(errorEl, errorBox(err, () => ctx.product.name));
    if (err.status === 409) refreshAvailable(ctx);
  } finally {
    if (current === ctx) setConfirmBusy(false);
  }
});

function setConfirmBusy(busy) {
  const b = $("#om-confirm");
  render(b, busy ? html`<span class="spinner"></span> Placing order…` : "Confirm Order");
}

function addResponseLine(n) {
  $("#om-responses [data-placeholder]")?.remove();
  const li = document.createElement("li");
  li.className = "flex items-start gap-2 rounded-lg bg-slate-50 px-3 py-2 text-slate-500";
  render(li, html`<span class="spinner mt-0.5 shrink-0"></span><span>Request ${n} sent…</span>`);
  $("#om-responses").append(li);
  return li;
}

function showResponse(li, n, status, order, err) {
  if (status === 201) {
    li.className = "flex items-start gap-2 rounded-lg bg-emerald-50 px-3 py-2 text-emerald-800";
    render(li, html`<span class="font-mono text-xs font-bold">201</span>
      <span>Request ${n}: <strong>order created</strong> (${order.id.slice(0, 8)})</span>`);
  } else if (status === 200) {
    li.className = "flex items-start gap-2 rounded-lg bg-blue-50 px-3 py-2 text-blue-800";
    render(li, html`<span class="font-mono text-xs font-bold">200</span>
      <span>Request ${n}: <strong>duplicate ignored</strong>. Same order ${order.id.slice(0, 8)} returned, no extra stock taken.</span>`);
  } else {
    li.className = "flex items-start gap-2 rounded-lg bg-red-50 px-3 py-2 text-red-800";
    render(li, html`<span class="font-mono text-xs font-bold">${status || "ERR"}</span>
      <div>Request ${n}: ${describeError(err, () => current?.product.name ?? "")}</div>`);
  }
}

function showSuccess(order) {
  $("#om-fields").classList.add("hidden");
  $("#om-confirm").classList.add("hidden");
  $("#om-cancel").textContent = "Done";
  render($("#om-success"), html`
    <div class="rounded-xl border border-emerald-200 bg-emerald-50 p-4 text-sm text-emerald-900">
      <p class="text-base font-semibold">Order confirmed for ${order.company_name}</p>
      <ul class="mt-2 space-y-0.5">
        ${order.items.map((i) => html`<li>${i.product_name}: <strong>${fmtQty(i.quantity)} ${i.unit}</strong></li>`)}
      </ul>
      <p class="mt-2">Held for you until <strong>${fmtDateTime(order.expires_at)}</strong> (${fmtRelative(order.expires_at)}).</p>
      <p class="mt-1 text-xs text-emerald-700">Order ID <span class="font-mono">${order.id}</span></p>
    </div>`);
}

/** After a 409, show the real available stock in the modal. */
async function refreshAvailable(ctx) {
  await refresh();
  const p = products.find((x) => x.id === ctx.product.id);
  if (p && current === ctx) {
    ctx.product = p;
    $("#om-available").textContent = `${fmtQty(p.available)} ${p.unit} available`;
    $("#om-quantity").max = p.available;
  }
}
