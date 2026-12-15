// Admin Orders: list orders by status, add (POST /api/admin/orders), edit
// (PUT /api/admin/orders/{id}) and delete (DELETE /api/admin/orders/{id}).
// A side panel shows stock and the latest ledger rows so every change is
// visible right away.
import { api } from "../api.js";
import {
  $, html, render, renderNav, toast, autoRefresh, updatedLabel, errorBox,
  openDialog, confirmDialog, fmtQty, fmtDateTime, fmtDate, fmtRelative,
  parseQuantity, statusBadge, reasonBadge,
} from "../ui.js";

renderNav("orders");

let orders = [];
let products = [];
let filter = "all";

const product = (id) => products.find((p) => p.id === id);
const productName = (id) => product(id)?.name ?? `Product #${id}`;

// ---------------------------------------------------------------------------
// Loading and rendering
// ---------------------------------------------------------------------------

async function load() {
  try {
    const [o, p, moves] = await Promise.all([
      api.listOrders("all"),
      api.listProducts(),
      api.listLedger({ limit: 8 }),
    ]);
    orders = o;
    products = p;
    renderTabs();
    renderOrders();
    renderStock();
    renderMoves(moves);
    render($("#load-error"), "");
    $("#updated").textContent = "· " + updatedLabel();
  } catch (err) {
    render($("#load-error"), errorBox(err));
  }
}

const refresh = autoRefresh(load);
$("#refresh").addEventListener("click", refresh);

function renderTabs() {
  const count = (s) => (s === "all" ? orders.length : orders.filter((o) => o.status === s).length);
  const tabs = [["all", "All"], ["active", "Active"], ["expired", "Expired"], ["deleted", "Deleted"]];
  render($("#status-tabs"), tabs.map(([key, label]) => html`
    <button type="button" role="tab" data-filter="${key}" aria-selected="${key === filter}"
      class="flex-1 rounded-lg px-3 py-1.5 font-medium ${key === filter ? "bg-white text-slate-900 shadow-sm" : "text-slate-600 hover:text-slate-900"}">
      ${label} <span class="ml-1 rounded-full bg-slate-200/70 px-1.5 text-xs tabular-nums">${count(key)}</span>
    </button>`));
}

$("#status-tabs").addEventListener("click", (e) => {
  const b = e.target.closest("[data-filter]");
  if (!b) return;
  filter = b.dataset.filter;
  renderTabs();
  renderOrders();
});

function holdLine(o) {
  if (o.status === "active") {
    return html`<span class="text-emerald-700">Holds stock until <strong>${fmtDateTime(o.expires_at)}</strong> (${fmtRelative(o.expires_at)})</span>`;
  }
  if (o.status === "expired") {
    return html`<span class="text-amber-800">Hold ended ${fmtDateTime(o.expires_at)}; stock returned</span>`;
  }
  return html`<span class="text-slate-500">Deleted ${fmtDateTime(o.updated_at)}; stock returned</span>`;
}

function renderOrders() {
  const list = filter === "all" ? orders : orders.filter((o) => o.status === filter);
  if (list.length === 0) {
    render($("#order-list"), html`<div class="card px-6 py-10 text-center text-sm text-slate-500">
      No ${filter === "all" ? "" : filter + " "}orders yet.</div>`);
    return;
  }
  render($("#order-list"), list.map((o) => html`
    <article class="card p-4 ${o.status === "deleted" ? "opacity-70" : ""}">
      <div class="flex flex-wrap items-start justify-between gap-3">
        <div class="min-w-0">
          <div class="flex flex-wrap items-center gap-2">
            <h3 class="truncate font-semibold text-slate-900">${o.company_name}</h3>
            ${statusBadge(o.status)}
          </div>
          <p class="mt-0.5 text-xs text-slate-500">
            <span class="font-mono" title="${o.id}">${o.id.slice(0, 8)}</span> · placed ${fmtDateTime(o.created_at)}
          </p>
        </div>
        <div class="flex gap-1">
          ${o.status === "active" ? html`<button type="button" class="btn-ghost" data-edit="${o.id}">Edit</button>` : ""}
          ${o.status !== "deleted" ? html`<button type="button" class="btn-ghost text-red-600 hover:bg-red-50 hover:text-red-700" data-delete="${o.id}">Delete</button>` : ""}
        </div>
      </div>

      <ul class="mt-3 flex flex-wrap gap-2">
        ${o.items.map((it) => html`
          <li class="rounded-lg bg-slate-100 px-2.5 py-1 text-sm">
            <span class="font-medium">${it.product_name}</span> ${fmtQty(it.quantity)} ${it.unit}
          </li>`)}
      </ul>

      <p class="mt-3 text-sm">${holdLine(o)}</p>

      ${o.allocations.length ? html`
        <details class="mt-2 text-xs text-slate-500">
          <summary class="cursor-pointer">Taken from ${o.allocations.length} batch${o.allocations.length === 1 ? "" : "es"}</summary>
          <ul class="mt-1 space-y-0.5 pl-4">
            ${o.allocations.map((a) => html`<li>Batch #${a.batch_id} · ${productName(a.product_id)} · ${fmtQty(a.quantity)} (expires ${fmtDate(a.expiry_date)})</li>`)}
          </ul>
        </details>` : ""}
    </article>`));
}

function renderStock() {
  render($("#stock-list"), products.map((p) => html`
    <li class="flex items-center justify-between px-4 py-2.5">
      <span>${p.name}</span>
      <span class="font-semibold tabular-nums ${Number(p.available) > 0 ? "text-slate-900" : "text-red-600"}">
        ${fmtQty(p.available)} <span class="font-normal text-slate-400">${p.unit}</span>
      </span>
    </li>`));
}

function renderMoves(moves) {
  if (moves.length === 0) {
    render($("#moves-list"), html`<li class="px-4 py-3 text-slate-500">No movements yet.</li>`);
    return;
  }
  render($("#moves-list"), moves.map((m) => {
    const positive = Number(m.change_amount) > 0;
    return html`
      <li class="flex items-center justify-between gap-2 px-4 py-2">
        <div class="min-w-0">
          <div class="flex items-center gap-2">${reasonBadge(m.reason)} <span class="truncate">${m.product_name}</span></div>
          <p class="mt-0.5 text-xs text-slate-400">${fmtDateTime(m.created_at)} · batch #${m.batch_id}</p>
        </div>
        <span class="whitespace-nowrap font-semibold tabular-nums ${positive ? "text-emerald-700" : "text-red-600"}">
          ${positive ? "+" : "−"}${fmtQty(Math.abs(m.change_amount))}
        </span>
      </li>`;
  }));
}

// ---------------------------------------------------------------------------
// Add / edit modal
// ---------------------------------------------------------------------------

const dialog = $("#order-dialog");
const itemsEl = $("#od-items");

// What the modal is doing: {mode: "add", idempotencyKey} or {mode: "edit", order}.
let editing = null;
// Rows in the modal: [{product_id: number|"", quantity: string}]
let draft = [];

/** Stock usable by this order for a product: free stock plus what it already holds. */
function usableFor(productId) {
  const p = product(productId);
  if (!p) return null;
  const held = editing?.mode === "edit"
    ? editing.order.items.filter((i) => i.product_id === productId).reduce((s, i) => s + Number(i.quantity), 0)
    : 0;
  return Number(p.available) + held;
}

function renderDraft() {
  const chosen = new Set(draft.map((d) => d.product_id));
  render(itemsEl, draft.map((row, i) => {
    const usable = row.product_id ? usableFor(row.product_id) : null;
    const unit = row.product_id ? product(row.product_id)?.unit ?? "" : "";
    return html`
      <div class="rounded-lg border border-slate-200 p-3" data-row="${i}">
        <div class="flex gap-2">
          <select class="input flex-1" data-field="product_id" aria-label="Vegetable ${i + 1}">
            <option value="">Choose a vegetable…</option>
            ${products.map((p) => html`
              <option value="${p.id}" ${p.id === row.product_id ? html`selected` : ""}
                ${chosen.has(p.id) && p.id !== row.product_id ? html`disabled` : ""}>${p.name}</option>`)}
          </select>
          <input class="input w-28" data-field="quantity" type="number" inputmode="decimal" min="0.001" step="any"
            placeholder="Qty" value="${row.quantity}" aria-label="Quantity ${i + 1}">
          <button type="button" class="btn-ghost" data-remove="${i}" aria-label="Remove item ${i + 1}"
            ${draft.length === 1 ? html`disabled` : ""}>✕</button>
        </div>
        ${usable !== null ? html`<p class="hint">${fmtQty(usable)} ${unit} available${editing?.mode === "edit" ? " (incl. what this order holds)" : ""}</p>` : ""}
      </div>`;
  }));
}

itemsEl.addEventListener("input", (e) => {
  const row = e.target.closest("[data-row]");
  if (!row) return;
  const i = Number(row.dataset.row);
  if (e.target.dataset.field === "quantity") draft[i].quantity = e.target.value;
});
itemsEl.addEventListener("change", (e) => {
  const row = e.target.closest("[data-row]");
  if (!row || e.target.dataset.field !== "product_id") return;
  draft[Number(row.dataset.row)].product_id = e.target.value ? Number(e.target.value) : "";
  renderDraft();
});
itemsEl.addEventListener("click", (e) => {
  const b = e.target.closest("[data-remove]");
  if (!b) return;
  draft.splice(Number(b.dataset.remove), 1);
  renderDraft();
});
$("#od-add-item").addEventListener("click", () => {
  draft.push({ product_id: "", quantity: "" });
  renderDraft();
});

$("#add-order").addEventListener("click", () => {
  // The idempotency key is created when the modal opens, so a double-clicked
  // Save sends the same key twice and the server creates only one order.
  editing = { mode: "add", idempotencyKey: crypto.randomUUID() };
  draft = [{ product_id: "", quantity: "" }];
  $("#od-title").textContent = "Add order";
  $("#od-subtitle").textContent = "Manual order placed by the admin. No phone notification is sent.";
  $("#od-company").value = "";
  $("#od-submit").textContent = "Create order";
  render($("#od-error"), "");
  renderDraft();
  openDialog(dialog);
  $("#od-company").focus();
});

function openEdit(order) {
  editing = { mode: "edit", order };
  draft = order.items.map((i) => ({ product_id: i.product_id, quantity: String(i.quantity) }));
  $("#od-title").textContent = "Edit order";
  $("#od-subtitle").textContent = `${order.id.slice(0, 8)} · changing items returns the held stock and re-allocates it.`;
  $("#od-company").value = order.company_name;
  $("#od-submit").textContent = "Save changes";
  render($("#od-error"), "");
  renderDraft();
  openDialog(dialog);
}

/** Validates the modal's rows; returns {items} or {errors}. */
function readItems() {
  const errors = [];
  const items = [];
  draft.forEach((row, i) => {
    if (!row.product_id) { errors.push(`Item ${i + 1}: choose a vegetable.`); return; }
    const q = parseQuantity(row.quantity);
    if (q.error) { errors.push(`Item ${i + 1} (${productName(row.product_id)}): ${q.error}`); return; }
    items.push({ product_id: row.product_id, quantity: q.value });
  });
  if (draft.length === 0) errors.push("Add at least one item.");
  return errors.length ? { errors } : { items };
}

const sameItems = (a, b) => {
  const key = (list) => list.map((i) => `${i.product_id}:${Number(i.quantity)}`).sort().join("|");
  return key(a) === key(b);
};

let submitting = false;
$("#order-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  if (submitting) return;
  const errorEl = $("#od-error");
  const company = $("#od-company").value.trim();
  const { items, errors = [] } = readItems();
  if (!company) errors.unshift("Company name is required.");
  if (errors.length) {
    render(errorEl, html`<div class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800" role="alert">
      <ul class="list-disc space-y-0.5 pl-5">${errors.map((m) => html`<li>${m}</li>`)}</ul></div>`);
    return;
  }

  submitting = true;
  $("#od-submit").disabled = true;
  render(errorEl, "");
  try {
    if (editing.mode === "add") {
      const { status, data } = await api.createAdminOrder({
        company_name: company,
        idempotency_key: editing.idempotencyKey,
        items,
      });
      toast(status === 201 ? `Order for ${data.company_name} created` : "That order was already created", "success");
    } else {
      // Send only what changed: a rename moves no stock.
      const body = {};
      if (company !== editing.order.company_name) body.company_name = company;
      if (!sameItems(items, editing.order.items)) body.items = items;
      if (Object.keys(body).length === 0) {
        dialog.close();
        toast("No changes to save");
        return;
      }
      const updated = await api.updateOrder(editing.order.id, body);
      toast(`Order for ${updated.company_name} updated`, "success");
    }
    dialog.close();
    await refresh();
  } catch (err) {
    render(errorEl, errorBox(err, productName));
    if (err.status === 409 || err.status === 404) refresh(); // stock or status changed underneath us
  } finally {
    submitting = false;
    $("#od-submit").disabled = false;
  }
});

// ---------------------------------------------------------------------------
// Edit / delete buttons
// ---------------------------------------------------------------------------

$("#order-list").addEventListener("click", async (e) => {
  const editBtn = e.target.closest("[data-edit]");
  if (editBtn) {
    const order = orders.find((o) => o.id === editBtn.dataset.edit);
    if (order) openEdit(order);
    return;
  }
  const delBtn = e.target.closest("[data-delete]");
  if (!delBtn) return;
  const order = orders.find((o) => o.id === delBtn.dataset.delete);
  if (!order) return;

  const ok = await confirmDialog({
    title: `Delete order for ${order.company_name}?`,
    message: order.status === "active"
      ? html`The order is marked <strong>deleted</strong> and its stock
          (${order.items.map((i, n) => html`${n ? ", " : ""}${fmtQty(i.quantity)} ${i.unit} ${i.product_name}`)})
          goes back to its batches. This is recorded in the ledger and cannot be undone.`
      : html`The order is marked <strong>deleted</strong>. Its stock was already returned when it expired.`,
    confirmLabel: "Delete order",
    danger: true,
  });
  if (!ok) return;

  delBtn.disabled = true;
  try {
    await api.deleteOrder(order.id);
    toast(`Order for ${order.company_name} deleted; stock returned`, "success");
  } catch (err) {
    toast(err.message, "error");
  }
  await refresh();
});
