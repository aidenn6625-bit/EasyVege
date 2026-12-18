// Shared UI helpers: safe HTML templating, formatting, badges, navigation bar,
// toasts, dialogs and auto-refresh. No dependencies.
import { api } from "./api.js";
import { config } from "../config.js";

// ---------------------------------------------------------------------------
// Safe HTML templating
// ---------------------------------------------------------------------------
// html`<p>${name}</p>` escapes every interpolated value, so text from the
// server (e.g. a company name like "<script>") is always shown as text.
// Nested html`` results are inserted as-is; use them for trusted markup.

class SafeHtml {
  constructor(s) { this.s = s; }
  toString() { return this.s; }
}

export function escapeHtml(v) {
  return String(v)
    .replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;")
    .replaceAll('"', "&quot;").replaceAll("'", "&#39;");
}

function renderValue(v) {
  if (v === null || v === undefined || v === false) return "";
  if (Array.isArray(v)) return v.map(renderValue).join("");
  if (v instanceof SafeHtml) return v.s;
  return escapeHtml(v);
}

export function html(strings, ...values) {
  let out = "";
  strings.forEach((s, i) => { out += s + (i < values.length ? renderValue(values[i]) : ""); });
  return new SafeHtml(out);
}

/**
 * Replaces an element's content with an html`` template, an array of them
 * (joined with nothing in between), or plain text (escaped).
 */
export function render(el, template) {
  el.innerHTML = renderValue(template);
}

export const $ = (sel, root = document) => root.querySelector(sel);

// ---------------------------------------------------------------------------
// Formatting
// ---------------------------------------------------------------------------

/** 2.5 -> "2.5", 1234 -> "1,234" (quantities have at most 3 decimals). */
export function fmtQty(q) {
  return Number(q).toLocaleString(undefined, { maximumFractionDigits: 3 });
}

/** ISO timestamp -> local date and time, e.g. "16 Dec 2026, 14:05". */
export function fmtDateTime(iso) {
  return new Date(iso).toLocaleString(undefined, {
    day: "numeric", month: "short", year: "numeric", hour: "2-digit", minute: "2-digit",
  });
}

/** "2026-12-19" -> "19 Dec 2026" (date-only values are calendar dates, shown without time zone shifts). */
export function fmtDate(ymd) {
  const [y, m, d] = ymd.split("-").map(Number);
  return new Date(Date.UTC(y, m - 1, d)).toLocaleDateString(undefined, {
    day: "numeric", month: "short", year: "numeric", timeZone: "UTC",
  });
}

/** "in 2d 5h" / "3h ago" relative to now. */
export function fmtRelative(iso) {
  const diff = new Date(iso).getTime() - Date.now();
  const abs = Math.abs(diff);
  const d = Math.floor(abs / 86_400_000);
  const h = Math.floor((abs % 86_400_000) / 3_600_000);
  const m = Math.floor((abs % 3_600_000) / 60_000);
  const span = d > 0 ? `${d}d ${h}h` : h > 0 ? `${h}h ${m}m` : `${m}m`;
  return diff >= 0 ? `in ${span}` : `${span} ago`;
}

/**
 * Today's date as YYYY-MM-DD in UTC. The backend decides expiry with the
 * database's CURRENT_DATE, which is UTC, so the UI uses the same calendar.
 */
export function todayUTC() {
  return new Date().toISOString().slice(0, 10);
}

/** Whole days from today (UTC) until a YYYY-MM-DD date; negative if past. */
export function daysUntil(ymd) {
  return Math.round((Date.parse(ymd + "T00:00:00Z") - Date.parse(todayUTC() + "T00:00:00Z")) / 86_400_000);
}

/**
 * Validates a quantity typed into a form, matching the backend rules:
 * a number > 0 with at most 3 decimal places. Returns {value} or {error}.
 */
export function parseQuantity(raw) {
  const s = String(raw ?? "").trim();
  if (s === "") return { error: "Quantity is required." };
  if (!/^\d+(\.\d{1,3})?$/.test(s)) return { error: "Quantity must be a positive number with at most 3 decimals." };
  const value = Number(s);
  if (!(value > 0)) return { error: "Quantity must be greater than 0." };
  if (value > 999_999_999.999) return { error: "Quantity is too large." };
  return { value };
}

// ---------------------------------------------------------------------------
// Badges
// ---------------------------------------------------------------------------

const badgeBase = "inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-semibold ring-1 ring-inset whitespace-nowrap";

const REASONS = {
  restock: { label: "+ restock", cls: "bg-emerald-50 text-emerald-700 ring-emerald-600/20" },
  sale: { label: "− sale", cls: "bg-blue-50 text-blue-700 ring-blue-600/20" },
  spoilage: { label: "− spoilage", cls: "bg-red-50 text-red-700 ring-red-600/20" },
  return: { label: "+ return", cls: "bg-amber-50 text-amber-800 ring-amber-600/30" },
};

export function reasonBadge(reason) {
  const r = REASONS[reason] ?? { label: reason, cls: "bg-slate-100 text-slate-700 ring-slate-500/20" };
  return html`<span class="${badgeBase} ${r.cls}">${r.label}</span>`;
}

const STATUSES = {
  active: { label: "Active", cls: "bg-emerald-50 text-emerald-700 ring-emerald-600/20" },
  expired: { label: "Expired", cls: "bg-amber-50 text-amber-800 ring-amber-600/30" },
  deleted: { label: "Deleted", cls: "bg-slate-100 text-slate-500 ring-slate-500/20" },
};

export function statusBadge(status) {
  const s = STATUSES[status] ?? { label: status, cls: "bg-slate-100 text-slate-700 ring-slate-500/20" };
  return html`<span class="${badgeBase} ${s.cls}">${s.label}</span>`;
}

/** Badge describing how close a batch is to its expiry date. */
export function expiryBadge(expiryDate) {
  const days = daysUntil(expiryDate);
  if (days < 0) return html`<span class="${badgeBase} bg-red-50 text-red-700 ring-red-600/20">Expired</span>`;
  if (days === 0) return html`<span class="${badgeBase} bg-red-50 text-red-700 ring-red-600/20">Expires today</span>`;
  if (days <= 2) return html`<span class="${badgeBase} bg-amber-50 text-amber-800 ring-amber-600/30">Expires in ${days} day${days === 1 ? "" : "s"}</span>`;
  return html`<span class="${badgeBase} bg-slate-50 text-slate-600 ring-slate-500/20">${days} days left</span>`;
}

export function stockBadge(available) {
  return Number(available) > 0
    ? html`<span class="${badgeBase} bg-emerald-50 text-emerald-700 ring-emerald-600/20">In stock</span>`
    : html`<span class="${badgeBase} bg-red-50 text-red-700 ring-red-600/20">Out of Stock</span>`;
}

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

/**
 * Turns an ApiError into readable markup. 400 lists each invalid field;
 * 409 shortage details are shown with product names when known.
 */
export function describeError(err, productName = (id) => `Product #${id}`) {
  const details = Array.isArray(err?.body?.details) ? err.body.details : [];
  const items = details.map((d) => {
    if (d.field) return html`<li><code class="font-mono text-xs">${d.field}</code> ${d.message}</li>`;
    if (d.product_id !== undefined) {
      return html`<li>${productName(d.product_id)}: requested ${fmtQty(d.requested)}, only ${fmtQty(d.available)} available</li>`;
    }
    return html`<li>${JSON.stringify(d)}</li>`;
  });
  const status = err?.status ? html`<span class="font-mono text-xs opacity-70">HTTP ${err.status}</span> ` : "";
  return html`<p class="font-medium">${status}${err?.message ?? String(err)}</p>
    ${items.length ? html`<ul class="mt-1 list-disc space-y-0.5 pl-5">${items}</ul>` : ""}`;
}

/** A red alert box for an error, or an empty string. */
export function errorBox(err, productName) {
  if (!err) return "";
  return html`<div class="rounded-lg border border-red-200 bg-red-50 px-4 py-3 text-sm text-red-800" role="alert">
    ${describeError(err, productName)}</div>`;
}

// ---------------------------------------------------------------------------
// Navigation bar
// ---------------------------------------------------------------------------

const NAV = [
  { key: "home", href: "index.html", label: "Home" },
  { key: "inventory", href: "admin-inventory.html", label: "Admin Inventory" },
  { key: "orders", href: "admin-orders.html", label: "Admin Orders" },
  { key: "customer", href: "customer.html", label: "Customer Order" },
];

/** Renders the top navigation into <header id="nav"> and keeps an API status pill updated. */
export function renderNav(activeKey) {
  const el = document.getElementById("nav");
  render(el, html`
    <div class="border-b border-slate-200 bg-white/90 backdrop-blur">
      <div class="mx-auto flex max-w-6xl flex-wrap items-center gap-x-6 gap-y-2 px-4 py-3">
        <a href="index.html" class="flex items-center gap-2 text-lg font-bold text-emerald-700">
          <svg viewBox="0 0 24 24" class="h-6 w-6" fill="currentColor" aria-hidden="true">
            <path d="M17 8C8 10 5.9 16.2 3.8 21.3l1.9.7.9-2.3c.5.2 1 .3 1.4.3C19 20 22 3 22 3c-1 2-8 2.3-13 3.3S2 11.5 2 13.5s1.8 3.8 1.8 3.8C7 8 17 8 17 8z"/>
          </svg>
          EasyVege
        </a>
        <nav class="order-3 flex w-full gap-1 overflow-x-auto text-sm sm:order-none sm:w-auto" aria-label="Main">
          ${NAV.map((n) => html`
            <a href="${n.href}" ${n.key === activeKey ? html`aria-current="page"` : ""}
               class="whitespace-nowrap rounded-lg px-3 py-1.5 font-medium ${n.key === activeKey
                 ? "bg-emerald-50 text-emerald-700"
                 : "text-slate-600 hover:bg-slate-100 hover:text-slate-900"}">${n.label}</a>`)}
        </nav>
        <span id="api-status" class="ml-auto inline-flex items-center gap-1.5 text-xs text-slate-500" title="${config.apiBaseUrl}">
          <span class="h-2 w-2 rounded-full bg-slate-300"></span> Checking API…
        </span>
      </div>
    </div>
    <div id="demo-banner"></div>`);

  const pill = document.getElementById("api-status");
  let demoShown = false;
  const check = async () => {
    try {
      await api.health();
      render(pill, html`<span class="h-2 w-2 rounded-full bg-emerald-500"></span> API online`);
      // The free-tier API may still be waking up on the first check, so the
      // banner is loaded on the first successful health check, not on page load.
      if (!demoShown) demoShown = await renderDemoBanner();
    } catch (e) {
      const label = e.status === 500 ? "API up, database down" : "API offline";
      render(pill, html`<span class="h-2 w-2 rounded-full bg-red-500"></span> ${label}`);
    }
  };
  check();
  setInterval(() => { if (!document.hidden) check(); }, 15_000);
}

// ---------------------------------------------------------------------------
// Demo banner (shown only when the backend runs with DEMO_MODE=true)
// ---------------------------------------------------------------------------

/** Next reset as local time plus a countdown, e.g. "8:00 AM (in 5h 12m)". */
function fmtNextReset(iso) {
  const time = new Date(iso).toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
  return `${time} your time (${fmtRelative(iso)})`;
}

function demoScheduleText(status) {
  const daily = status.reset_interval === "24h0m0s";
  return daily ? "every day" : `every ${status.reset_interval.replace(/0m0s$/, "")}`;
}

/** Fetches the demo status and renders the banner. Resolves true once settled (shown or not needed). */
async function renderDemoBanner() {
  const el = document.getElementById("demo-banner");
  let status;
  try {
    status = await api.demoStatus();
  } catch {
    return false; // try again on the next health check
  }
  if (!status?.enabled) return true;

  render(el, html`
    <div class="border-b border-amber-200 bg-amber-50 text-amber-900" role="region" aria-label="Demo information">
      <div class="mx-auto flex max-w-6xl flex-wrap items-center gap-x-4 gap-y-2 px-4 py-2 text-sm">
        <span class="inline-flex items-center rounded-full bg-amber-200/70 px-2 py-0.5 text-xs font-bold uppercase tracking-wide">Live demo</span>
        <p class="flex-1 min-w-60">
          Try everything: place customer orders, restock, edit or delete orders. There are no logins in this demo.
          All data resets to a clean sample ${demoScheduleText(status)}, next at
          <strong class="font-semibold">${fmtNextReset(status.next_reset_at)}</strong>.
        </p>
        <button type="button" id="demo-reset" class="btn-ghost text-amber-900 hover:bg-amber-100">Reset demo data now</button>
      </div>
    </div>`);

  const button = $("#demo-reset", el);
  button.addEventListener("click", async () => {
    const ok = await confirmDialog({
      title: "Reset the demo data?",
      message: "Every order, batch and ledger entry is replaced with fresh sample data. Other visitors will see the reset too.",
      confirmLabel: "Reset demo data",
      danger: true,
    });
    if (!ok) return;
    button.disabled = true;
    try {
      await api.resetDemo();
      toast("Demo data reset. Reloading…", "success");
      setTimeout(() => location.reload(), 800);
    } catch (err) {
      toast(err.status === 429 ? "The demo was just reset. Try again in a minute." : err.message, "error");
      button.disabled = false;
    }
  });
  return true;
}

// ---------------------------------------------------------------------------
// Toasts
// ---------------------------------------------------------------------------

/** Shows a short message in the corner. kind: "success" | "error" | "info". */
export function toast(message, kind = "info") {
  let box = document.getElementById("toasts");
  if (!box) {
    box = document.createElement("div");
    box.id = "toasts";
    box.className = "pointer-events-none fixed bottom-4 right-4 z-50 flex w-80 max-w-[calc(100vw-2rem)] flex-col gap-2";
    box.setAttribute("aria-live", "polite");
    document.body.append(box);
  }
  const colors = {
    success: "border-emerald-200 bg-emerald-50 text-emerald-800",
    error: "border-red-200 bg-red-50 text-red-800",
    info: "border-slate-200 bg-white text-slate-700",
  };
  const el = document.createElement("div");
  el.className = `pointer-events-auto rounded-lg border px-4 py-3 text-sm shadow-lg ${colors[kind] ?? colors.info}`;
  el.textContent = message;
  box.append(el);
  setTimeout(() => el.remove(), 4500);
}

// ---------------------------------------------------------------------------
// Dialogs
// ---------------------------------------------------------------------------

/** Opens a <dialog> as a modal; clicking the backdrop closes it. */
export function openDialog(dialog) {
  if (!dialog.dataset.wired) {
    dialog.addEventListener("click", (e) => { if (e.target === dialog) dialog.close(); });
    dialog.querySelectorAll("[data-close]").forEach((b) => b.addEventListener("click", () => dialog.close()));
    dialog.dataset.wired = "1";
  }
  dialog.showModal();
}

/** A styled replacement for window.confirm(). Resolves true if confirmed. */
export function confirmDialog({ title, message, confirmLabel = "Confirm", danger = false }) {
  return new Promise((resolve) => {
    const d = document.createElement("dialog");
    d.className = "modal";
    render(d, html`
      <div class="p-6">
        <h2 class="text-lg font-semibold text-slate-900">${title}</h2>
        <div class="mt-2 text-sm text-slate-600">${message}</div>
        <div class="mt-6 flex justify-end gap-2">
          <button type="button" data-answer="no" class="btn-secondary">Cancel</button>
          <button type="button" data-answer="yes" class="${danger ? "btn-danger" : "btn-primary"}">${confirmLabel}</button>
        </div>
      </div>`);
    let answer = false;
    d.addEventListener("click", (e) => {
      const b = e.target.closest("[data-answer]");
      if (b) { answer = b.dataset.answer === "yes"; d.close(); }
      else if (e.target === d) d.close();
    });
    d.addEventListener("close", () => { d.remove(); resolve(answer); });
    document.body.append(d);
    d.showModal();
  });
}

// ---------------------------------------------------------------------------
// Auto refresh
// ---------------------------------------------------------------------------

/**
 * Calls load() now and every config.refreshIntervalMs while the tab is
 * visible (and right away when it becomes visible again). Overlapping calls
 * are skipped. Returns a function that refreshes immediately.
 */
export function autoRefresh(load, intervalMs = config.refreshIntervalMs) {
  let running = false;
  const tick = async () => {
    if (running) return;
    running = true;
    try { await load(); } finally { running = false; }
  };
  setInterval(() => { if (!document.hidden) tick(); }, intervalMs);
  document.addEventListener("visibilitychange", () => { if (!document.hidden) tick(); });
  tick();
  return tick;
}

/** "Updated 14:05:12" text for a refresh indicator. */
export function updatedLabel() {
  return `Updated ${new Date().toLocaleTimeString()}`;
}
