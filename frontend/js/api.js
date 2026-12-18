// Thin client for the EasyVege Go backend. Every function mirrors one endpoint
// and sends/receives exactly the JSON the backend defines (see README "API").
import { config } from "../config.js";

/** Error from the API. status 0 means the server could not be reached. */
export class ApiError extends Error {
  constructor(status, body, message) {
    super(message);
    this.status = status;
    this.body = body; // {error, details?} from the backend, or null
  }
}

const base = () => config.apiBaseUrl.replace(/\/+$/, "");

/** Sends a request and resolves to {status, data}; non-2xx responses throw ApiError. */
async function request(method, path, body) {
  const init = { method, headers: {} };
  if (body !== undefined) {
    init.headers["Content-Type"] = "application/json";
    init.body = JSON.stringify(body);
  }

  let res;
  try {
    res = await fetch(base() + path, init);
  } catch {
    throw new ApiError(0, null,
      `Cannot reach the API at ${config.apiBaseUrl}. Is the Go backend running?`);
  }

  const text = await res.text();
  let data = null;
  try { data = text ? JSON.parse(text) : null; } catch { /* non-JSON body */ }

  if (!res.ok) {
    throw new ApiError(res.status, data, data?.error || `Request failed (HTTP ${res.status})`);
  }
  return { status: res.status, data };
}

const query = (params) => {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== null && v !== "") q.set(k, v);
  const s = q.toString();
  return s ? "?" + s : "";
};

export const api = {
  /** GET /health -> {status:"ok", db:"connected"} (throws ApiError 500 if the DB is down) */
  health: () => request("GET", "/health").then((r) => r.data),

  /** GET /api/products -> [{id, name, unit, available, batches:[{id, quantity_initial, quantity_remaining, arrival_date, expiry_date, ...}]}] */
  listProducts: () => request("GET", "/api/products").then((r) => r.data),

  /** POST /api/batches {product_id, quantity, arrival_date?, expiry_date} -> batch */
  restock: (batch) => request("POST", "/api/batches", batch).then((r) => r.data),

  /** POST /api/admin/run-expiry -> {expired_orders:[id], spoiled_batches:[{batch_id, product_id, quantity}]} */
  runExpiry: () => request("POST", "/api/admin/run-expiry").then((r) => r.data),

  /** GET /api/ledger?product_id=&order_id=&limit= -> [{id, product_id, product_name, batch_id, order_id, change_amount, reason, note, created_at}] */
  listLedger: ({ productId, orderId, limit } = {}) =>
    request("GET", "/api/ledger" + query({ product_id: productId, order_id: orderId, limit })).then((r) => r.data),

  /** GET /api/orders?status=active,expired,deleted|all -> [order] */
  listOrders: (status = "all") => request("GET", "/api/orders" + query({ status })).then((r) => r.data),

  /**
   * POST /api/orders {company_name, idempotency_key, items:[{product_id, quantity}]}
   * Resolves to {status, data}: status 201 = new order, 200 = same key seen before (existing order).
   */
  createOrder: (body) => request("POST", "/api/orders", body),

  /** POST /api/admin/orders - same body and responses as createOrder, but no admin notification. */
  createAdminOrder: (body) => request("POST", "/api/admin/orders", body),

  /** PUT /api/admin/orders/{id} {company_name?, items?} -> order */
  updateOrder: (id, body) =>
    request("PUT", `/api/admin/orders/${encodeURIComponent(id)}`, body).then((r) => r.data),

  /** GET /api/demo -> {enabled:false} or {enabled:true, reset_interval, last_reset_at, next_reset_at} */
  demoStatus: () => request("GET", "/api/demo").then((r) => r.data),

  /** POST /api/admin/demo/reset -> demo status (429 if the last reset was under a minute ago) */
  resetDemo: () => request("POST", "/api/admin/demo/reset").then((r) => r.data),

  /** DELETE /api/admin/orders/{id} -> order (status "deleted") */
  deleteOrder: (id) => request("DELETE", `/api/admin/orders/${encodeURIComponent(id)}`).then((r) => r.data),
};
