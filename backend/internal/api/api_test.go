package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/easyvege/backend/internal/inventory"
	"github.com/easyvege/backend/internal/orders"
)

type errResp struct {
	Error   string `json:"error"`
	Details []struct {
		Field   string `json:"field"`
		Message string `json:"message"`
	} `json:"details"`
}

// ---------------------------------------------------------------------------
// Validation: bad input is rejected with 400 and a field-level message
// ---------------------------------------------------------------------------

func TestValidationErrorsReturn400(t *testing.T) {
	e := newEnv(t)
	tomato := e.product("Tomato", "kg")
	e.batch(tomato, "50", -1, 5)
	today := time.Now().UTC()
	date := func(days int) string { return today.AddDate(0, 0, days).Format(time.DateOnly) }

	cases := []struct {
		name, method, path string
		body               string
		wantField          string // a field the details must mention
	}{
		{"zero quantity", "POST", "/api/orders", orderBody("Cafe", "k1", tomato, "0"), "items[0].quantity"},
		{"negative quantity", "POST", "/api/orders", orderBody("Cafe", "k2", tomato, "-3"), "items[0].quantity"},
		{"quantity with 4 decimals", "POST", "/api/orders", orderBody("Cafe", "k3", tomato, "1.2345"), "body"},
		{"quantity as string", "POST", "/api/orders",
			fmt.Sprintf(`{"company_name":"Cafe","idempotency_key":"k4","items":[{"product_id":%d,"quantity":"5"}]}`, tomato), "body"},
		{"empty company_name", "POST", "/api/orders", orderBody("", "k5", tomato, "1"), "company_name"},
		{"blank company_name", "POST", "/api/orders", orderBody("   ", "k6", tomato, "1"), "company_name"},
		{"missing idempotency_key", "POST", "/api/orders",
			fmt.Sprintf(`{"company_name":"Cafe","items":[{"product_id":%d,"quantity":1}]}`, tomato), "idempotency_key"},
		{"no items", "POST", "/api/orders", `{"company_name":"Cafe","idempotency_key":"k7","items":[]}`, "items"},
		{"duplicate product in items", "POST", "/api/orders",
			fmt.Sprintf(`{"company_name":"Cafe","idempotency_key":"k8","items":[{"product_id":%d,"quantity":1},{"product_id":%d,"quantity":2}]}`, tomato, tomato),
			"items[1].product_id"},
		{"unknown product", "POST", "/api/orders", orderBody("Cafe", "k9", 999999, "1"), "items[0].product_id"},
		{"unknown field", "POST", "/api/orders", `{"company_name":"Cafe","idempotency_key":"k10","items":[],"qty":1}`, "body"},
		{"malformed JSON", "POST", "/api/orders", `{"company_name":`, "body"},
		{"empty body", "POST", "/api/orders", ``, "body"},
		{"admin order zero quantity", "POST", "/api/admin/orders", orderBody("Cafe", "k11", tomato, "0"), "items[0].quantity"},

		{"restock zero quantity", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":0,"expiry_date":%q}`, tomato, date(5)), "quantity"},
		{"restock invalid expiry date", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":5,"expiry_date":"2026-13-45"}`, tomato), "expiry_date"},
		{"restock missing expiry date", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":5}`, tomato), "expiry_date"},
		{"restock expiry in the past", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":5,"expiry_date":%q}`, tomato, date(-1)), "expiry_date"},
		{"restock expiry before arrival", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":5,"arrival_date":%q,"expiry_date":%q}`, tomato, date(-1), date(-2)), "expiry_date"},
		{"restock invalid arrival date", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":5,"arrival_date":"16/12/2026","expiry_date":%q}`, tomato, date(3)), "arrival_date"},
		{"restock arrival in the future", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":%d,"quantity":5,"arrival_date":%q,"expiry_date":%q}`, tomato, date(2), date(9)), "arrival_date"},
		{"restock unknown product", "POST", "/api/batches",
			fmt.Sprintf(`{"product_id":999999,"quantity":5,"expiry_date":%q}`, date(3)), "product_id"},

		{"edit with non-UUID id", "PUT", "/api/admin/orders/123", `{"company_name":"X"}`, "id"},
		{"edit with empty body object", "PUT", "/api/admin/orders/00000000-0000-0000-0000-000000000000", `{}`, "body"},
		{"edit with zero quantity", "PUT", "/api/admin/orders/00000000-0000-0000-0000-000000000000",
			fmt.Sprintf(`{"items":[{"product_id":%d,"quantity":0}]}`, tomato), "items[0].quantity"},
		{"edit with empty company_name", "PUT", "/api/admin/orders/00000000-0000-0000-0000-000000000000",
			`{"company_name":""}`, "company_name"},
		{"delete with non-UUID id", "DELETE", "/api/admin/orders/abc", "", "id"},
		{"ledger bad limit", "GET", "/api/ledger?limit=abc", "", "limit"},
		{"orders bad status", "GET", "/api/orders?status=shipped", "", "status"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body any
			if tc.body != "" || tc.method == "POST" {
				body = tc.body
			}
			status, out := e.do(tc.method, tc.path, body)
			if status != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body: %s", status, out)
			}
			resp := decode[errResp](t, out)
			if resp.Error == "" || len(resp.Details) == 0 {
				t.Fatalf("error body lacks a message or details: %s", out)
			}
			found := false
			for _, d := range resp.Details {
				found = found || (d.Field == tc.wantField && d.Message != "")
			}
			if !found {
				t.Errorf("details do not mention field %q: %s", tc.wantField, out)
			}
		})
	}

	// None of the rejected requests may have changed anything.
	if n := e.count(`SELECT count(*) FROM orders`); n != 0 {
		t.Errorf("%d orders were created by invalid requests", n)
	}
	if n := e.count(`SELECT count(*) FROM batches`); n != 1 {
		t.Errorf("invalid restocks created batches: %d batches, want 1", n)
	}
	e.checkInvariants()
}

// ---------------------------------------------------------------------------
// Concurrency: the last units of stock are never oversold
// ---------------------------------------------------------------------------

func TestConcurrentOrdersForLastStockNeverOversell(t *testing.T) {
	e := newEnv(t)
	carrot := e.product("Carrot", "kg")
	b1 := e.batch(carrot, "6", -2, 4) // FEFO: used first
	b2 := e.batch(carrot, "4", -1, 9)

	// 25 customers race for 10 kg, 1 kg each: exactly 10 may succeed.
	const buyers = 25
	statuses := raceOrders(t, e, buyers, func(i int) string {
		return orderBody(fmt.Sprintf("Buyer %d", i), fmt.Sprintf("race-1kg-%d", i), carrot, "1")
	})
	if got := statuses[http.StatusCreated]; got != 10 {
		t.Errorf("%d orders succeeded, want exactly 10 (statuses %v)", got, statuses)
	}
	if got := statuses[http.StatusConflict]; got != buyers-10 {
		t.Errorf("%d orders got 409, want %d (statuses %v)", got, buyers-10, statuses)
	}
	if r1, r2 := e.remaining(b1), e.remaining(b2); r1 != 0 || r2 != 0 {
		t.Errorf("remaining = %s and %s, want 0 and 0", r1, r2)
	}

	// Larger orders that do not divide the stock evenly: 3 kg each from 10 kg.
	b3 := e.batch(carrot, "10", 0, 7)
	statuses = raceOrders(t, e, 12, func(i int) string {
		return orderBody(fmt.Sprintf("Bulk %d", i), fmt.Sprintf("race-3kg-%d", i), carrot, "3")
	})
	if statuses[http.StatusCreated] != 3 || statuses[http.StatusConflict] != 9 {
		t.Errorf("3 kg orders: statuses %v, want 3x201 and 9x409", statuses)
	}
	if r := e.remaining(b3); r != 1000 { // 1 kg
		t.Errorf("remaining = %s, want 1", r)
	}

	// The 409 body says what is short.
	status, out := e.do("POST", "/api/orders", orderBody("Late", "race-late", carrot, "2"))
	if status != http.StatusConflict {
		t.Fatalf("status %d, want 409: %s", status, out)
	}
	var conflict struct {
		Error   string               `json:"error"`
		Details []inventory.Shortage `json:"details"`
	}
	if err := json.Unmarshal(out, &conflict); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(conflict.Error, "insufficient stock") || len(conflict.Details) != 1 ||
		conflict.Details[0].Available != 1000 || conflict.Details[0].Requested != 2000 {
		t.Errorf("unexpected 409 body: %s", out)
	}

	if n := e.count(`SELECT count(*) FROM orders`); n != 13 {
		t.Errorf("%d orders stored, want 13 (failed orders must roll back completely)", n)
	}
	e.checkInvariants()
}

// raceOrders fires n POST /api/orders at once and counts the status codes.
func raceOrders(t *testing.T, e *env, n int, body func(i int) string) map[int]int {
	t.Helper()
	start := make(chan struct{})
	results := make(chan int, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start // release every goroutine at the same moment
			req, _ := http.NewRequest("POST", e.srv.URL+"/api/orders", strings.NewReader(body(i)))
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			results <- resp.StatusCode
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for s := range results {
		counts[s]++
	}
	return counts
}

// ---------------------------------------------------------------------------
// Idempotency: a repeated key creates one order and deducts stock once
// ---------------------------------------------------------------------------

func TestDuplicateIdempotencyKeyCreatesOneOrder(t *testing.T) {
	e := newEnv(t)
	spinach := e.product("Spinach", "bunch")
	b := e.batch(spinach, "100", 0, 5)

	// Sequential retry (e.g. the customer double-clicks).
	body := orderBody("Green Leaf Cafe", "double-click-1", spinach, "4")
	status, out := e.do("POST", "/api/orders", body)
	if status != http.StatusCreated {
		t.Fatalf("first submit: status %d, want 201: %s", status, out)
	}
	first := decode[orders.Order](t, out)

	status, out = e.do("POST", "/api/orders", body)
	if status != http.StatusOK {
		t.Fatalf("second submit: status %d, want 200: %s", status, out)
	}
	if again := decode[orders.Order](t, out); again.ID != first.ID {
		t.Errorf("second submit returned order %s, want %s", again.ID, first.ID)
	}
	if r := e.remaining(b); r != 96000 {
		t.Errorf("remaining = %s, want 96 (stock deducted once)", r)
	}

	// Concurrent retries: 20 identical requests in flight at once.
	statuses := raceOrders(t, e, 20, func(int) string {
		return orderBody("Green Leaf Cafe", "network-retry-2", spinach, "10")
	})
	if statuses[http.StatusCreated] != 1 || statuses[http.StatusOK] != 19 {
		t.Errorf("concurrent duplicates: statuses %v, want 1x201 and 19x200", statuses)
	}
	if n := e.count(`SELECT count(*) FROM orders WHERE idempotency_key = 'network-retry-2'`); n != 1 {
		t.Errorf("%d orders with the key, want 1", n)
	}
	if n := e.count(`SELECT count(*) FROM orders`); n != 2 {
		t.Errorf("%d orders in total, want 2", n)
	}
	if r := e.remaining(b); r != 86000 {
		t.Errorf("remaining = %s, want 86 (each key deducted once)", r)
	}
	// Only the two real creations notify the admin.
	if n := e.notifier.count(); n != 2 {
		t.Errorf("notifier called %d times, want 2", n)
	}
	e.checkInvariants()
}

// ---------------------------------------------------------------------------
// FEFO allocation, expiry sweep, edit and delete
// ---------------------------------------------------------------------------

func TestOrderAllocatesFEFOAndSkipsExpiredStock(t *testing.T) {
	e := newEnv(t)
	tomato := e.product("Tomato", "kg")
	expired := e.batch(tomato, "5", -8, -1) // expired yesterday, still has stock
	later := e.batch(tomato, "40", -4, 6)   // older delivery, later expiry
	sooner := e.batch(tomato, "25", -1, 3)  // newer delivery, sooner expiry

	status, out := e.do("POST", "/api/orders", orderBody("Bistro", "fefo-1", tomato, "30"))
	if status != http.StatusCreated {
		t.Fatalf("status %d: %s", status, out)
	}
	o := decode[orders.Order](t, out)
	want := []orders.AllocationView{
		{BatchID: sooner, ProductID: tomato, Quantity: 25000},
		{BatchID: later, ProductID: tomato, Quantity: 5000},
	}
	if len(o.Allocations) != 2 || o.Allocations[0].BatchID != want[0].BatchID || o.Allocations[0].Quantity != want[0].Quantity ||
		o.Allocations[1].BatchID != want[1].BatchID || o.Allocations[1].Quantity != want[1].Quantity {
		t.Errorf("allocations = %+v, want sooner-expiring batch first: %+v", o.Allocations, want)
	}
	if o.Status != "active" || o.ExpiresAt.Sub(o.CreatedAt).Round(time.Hour) != 72*time.Hour {
		t.Errorf("order status %s, hold %v; want active, 72h", o.Status, o.ExpiresAt.Sub(o.CreatedAt))
	}
	// The sweep that runs before the order wrote off the expired batch.
	if r := e.remaining(expired); r != 0 {
		t.Errorf("expired batch still has %s", r)
	}
	if n := e.count(`SELECT count(*) FROM stock_ledger WHERE batch_id = $1 AND reason = 'spoilage' AND change_amount = -5`, expired); n != 1 {
		t.Errorf("expected one -5 spoilage row for the expired batch, got %d", n)
	}

	// GET /api/products counts only usable stock and lists batches in FEFO order.
	status, out = e.do("GET", "/api/products", nil)
	if status != http.StatusOK {
		t.Fatalf("products: status %d", status)
	}
	products := decode[[]inventory.Product](t, out)
	if len(products) != 1 || products[0].Available != 35000 || len(products[0].Batches) != 1 || products[0].Batches[0].ID != later {
		t.Errorf("products = %s", out)
	}
	e.checkInvariants()
}

func TestExpirySweep(t *testing.T) {
	e := newEnv(t)
	carrot := e.product("Carrot", "kg")
	spinach := e.product("Spinach", "bunch")
	keep := e.batch(carrot, "20", -1, 10)
	soon := e.batch(spinach, "8", -2, 2)

	_, out := e.do("POST", "/api/orders", orderBody("A", "sweep-a", carrot, "5"))
	orderA := decode[orders.Order](t, out)
	_, out = e.do("POST", "/api/orders", orderBody("B", "sweep-b", spinach, "3"))
	orderB := decode[orders.Order](t, out)

	// Time travel: both orders' holds ran out, and the spinach batch B's stock
	// came from has expired since.
	ctx := context.Background()
	if _, err := e.pool.Exec(ctx, `UPDATE orders SET created_at = now() - INTERVAL '4 days', expires_at = now() - INTERVAL '1 day'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE batches SET arrival_date = CURRENT_DATE - 5, expiry_date = CURRENT_DATE - 1 WHERE id = $1`, soon); err != nil {
		t.Fatal(err)
	}

	status, out := e.do("POST", "/api/admin/run-expiry", nil)
	if status != http.StatusOK {
		t.Fatalf("run-expiry: status %d: %s", status, out)
	}
	res := decode[orders.SweepResult](t, out)
	slices.Sort(res.ExpiredOrders)
	wantExpired := []string{orderA.ID, orderB.ID}
	slices.Sort(wantExpired)
	if !slices.Equal(res.ExpiredOrders, wantExpired) {
		t.Errorf("expired orders = %v, want %v", res.ExpiredOrders, wantExpired)
	}
	if len(res.SpoiledBatches) != 1 || res.SpoiledBatches[0].BatchID != soon || res.SpoiledBatches[0].Quantity != 8000 {
		t.Errorf("spoiled = %+v, want batch %d with 8 (5 left + 3 returned)", res.SpoiledBatches, soon)
	}

	// Carrot: stock returned to the still-good batch.
	if r := e.remaining(keep); r != 20000 {
		t.Errorf("carrot batch remaining %s, want 20", r)
	}
	// Spinach: returned (+3) and then written off with the rest (-8).
	if r := e.remaining(soon); r != 0 {
		t.Errorf("spinach batch remaining %s, want 0", r)
	}
	reasons := ledgerReasons(t, e, soon)
	if !slices.Equal(reasons, []string{"restock:8", "sale:-3", "return:3", "spoilage:-8"}) {
		t.Errorf("spinach ledger = %v", reasons)
	}
	if n := e.count(`SELECT count(*) FROM orders WHERE status = 'expired'`); n != 2 {
		t.Errorf("%d expired orders, want 2", n)
	}
	if n := e.count(`SELECT count(*) FROM order_allocations`); n != 0 {
		t.Errorf("expired orders still hold %d allocations", n)
	}

	// A second sweep finds nothing; expired orders are listed by default.
	_, out = e.do("POST", "/api/admin/run-expiry", nil)
	if res := decode[orders.SweepResult](t, out); len(res.ExpiredOrders)+len(res.SpoiledBatches) != 0 {
		t.Errorf("second sweep changed something: %s", out)
	}
	_, out = e.do("GET", "/api/orders", nil)
	if list := decode[[]orders.Order](t, out); len(list) != 2 || list[0].Status != "expired" {
		t.Errorf("GET /api/orders = %s", out)
	}
	e.checkInvariants()
}

func ledgerReasons(t *testing.T, e *env, batchID int64) []string {
	t.Helper()
	rows, err := e.pool.Query(context.Background(),
		`SELECT reason || ':' || trim_scale(change_amount)::text FROM stock_ledger WHERE batch_id = $1 ORDER BY id`, batchID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func TestEditAndDeleteOrder(t *testing.T) {
	e := newEnv(t)
	tomato := e.product("Tomato", "kg")
	carrot := e.product("Carrot", "kg")
	t1 := e.batch(tomato, "10", -1, 3)
	t2 := e.batch(tomato, "10", -1, 6)
	c1 := e.batch(carrot, "5", 0, 8)

	status, out := e.do("POST", "/api/admin/orders", orderBody("Hotel", "edit-1", tomato, "8"))
	if status != http.StatusCreated {
		t.Fatalf("admin order: %d %s", status, out)
	}
	o := decode[orders.Order](t, out)
	if e.notifier.count() != 0 {
		t.Error("admin-created orders must not notify")
	}
	path := "/api/admin/orders/" + o.ID

	// Rename only: no stock movement.
	before := e.count(`SELECT count(*) FROM stock_ledger`)
	status, out = e.do("PUT", path, `{"company_name":"Grand Hotel"}`)
	if status != http.StatusOK || decode[orders.Order](t, out).CompanyName != "Grand Hotel" {
		t.Fatalf("rename: %d %s", status, out)
	}
	if after := e.count(`SELECT count(*) FROM stock_ledger`); after != before {
		t.Errorf("rename wrote %d ledger rows", after-before)
	}

	// Increase tomato to 15 (spans both batches) and add 2 carrot.
	status, out = e.do("PUT", path, fmt.Sprintf(`{"items":[{"product_id":%d,"quantity":15},{"product_id":%d,"quantity":2}]}`, tomato, carrot))
	if status != http.StatusOK {
		t.Fatalf("edit: %d %s", status, out)
	}
	if got := decode[orders.Order](t, out); got.TotalQuantity != 17000 || len(got.Items) != 2 {
		t.Errorf("edited order = %s", out)
	}
	if e.remaining(t1) != 0 || e.remaining(t2) != 5000 || e.remaining(c1) != 3000 {
		t.Errorf("after edit: remaining %s, %s, %s; want 0, 5, 3", e.remaining(t1), e.remaining(t2), e.remaining(c1))
	}

	// Asking for more than exists fails with 409 and changes nothing.
	status, out = e.do("PUT", path, fmt.Sprintf(`{"items":[{"product_id":%d,"quantity":25}]}`, tomato))
	if status != http.StatusConflict {
		t.Fatalf("over-edit: status %d, want 409: %s", status, out)
	}
	if e.remaining(t1) != 0 || e.remaining(t2) != 5000 || e.remaining(c1) != 3000 {
		t.Error("failed edit changed stock")
	}

	// Delete returns everything.
	status, out = e.do("DELETE", path, nil)
	if status != http.StatusOK || decode[orders.Order](t, out).Status != "deleted" {
		t.Fatalf("delete: %d %s", status, out)
	}
	if e.remaining(t1) != 10000 || e.remaining(t2) != 10000 || e.remaining(c1) != 5000 {
		t.Errorf("after delete: remaining %s, %s, %s; want 10, 10, 5", e.remaining(t1), e.remaining(t2), e.remaining(c1))
	}
	if n := e.count(`SELECT count(*) FROM stock_ledger WHERE order_id = $1 AND reason = 'return' AND note = 'order deleted'`, o.ID); n != 3 {
		t.Errorf("%d return rows from delete, want 3 (one per allocation)", n)
	}

	// Deleted orders cannot be edited; deleting again is a no-op; unknown ids are 404.
	if status, _ := e.do("PUT", path, `{"company_name":"X"}`); status != http.StatusConflict {
		t.Errorf("edit deleted order: status %d, want 409", status)
	}
	if status, _ := e.do("DELETE", path, nil); status != http.StatusOK {
		t.Errorf("second delete: status %d, want 200", status)
	}
	if status, _ := e.do("DELETE", "/api/admin/orders/00000000-0000-0000-0000-000000000000", nil); status != http.StatusNotFound {
		t.Errorf("delete unknown order: status %d, want 404", status)
	}
	// Deleted orders are hidden by default and shown with ?status=deleted.
	_, out = e.do("GET", "/api/orders", nil)
	if list := decode[[]orders.Order](t, out); len(list) != 0 {
		t.Errorf("default order list includes deleted orders: %s", out)
	}
	_, out = e.do("GET", "/api/orders?status=deleted", nil)
	if list := decode[[]orders.Order](t, out); len(list) != 1 {
		t.Errorf("?status=deleted = %s", out)
	}
	e.checkInvariants()
}

func TestRestockAndLedger(t *testing.T) {
	e := newEnv(t)
	carrot := e.product("Carrot", "kg")
	expiry := time.Now().UTC().AddDate(0, 0, 10).Format(time.DateOnly)

	status, out := e.do("POST", "/api/batches", fmt.Sprintf(`{"product_id":%d,"quantity":12.5,"expiry_date":%q}`, carrot, expiry))
	if status != http.StatusCreated {
		t.Fatalf("restock: %d %s", status, out)
	}
	b := decode[inventory.Batch](t, out)
	if b.QuantityRemaining != 12500 || b.ExpiryDate != expiry || b.ArrivalDate != time.Now().UTC().Format(time.DateOnly) {
		t.Errorf("batch = %s", out)
	}

	status, out = e.do("GET", fmt.Sprintf("/api/ledger?product_id=%d", carrot), nil)
	if status != http.StatusOK {
		t.Fatalf("ledger: %d", status)
	}
	entries := decode[[]inventory.LedgerEntry](t, out)
	if len(entries) != 1 || entries[0].Reason != "restock" || entries[0].ChangeAmount != 12500 || entries[0].BatchID != b.ID {
		t.Errorf("ledger = %s", out)
	}
	if !strings.Contains(string(out), `"change_amount":12.5`) {
		t.Errorf("quantities should be JSON numbers like 12.5: %s", out)
	}
	e.checkInvariants()
}

// ---------------------------------------------------------------------------
// Health and CORS
// ---------------------------------------------------------------------------

func TestHealth(t *testing.T) {
	e := newEnv(t)
	status, out := e.do("GET", "/health", nil)
	if status != http.StatusOK || strings.TrimSpace(string(out)) != `{"db":"connected","status":"ok"}` {
		t.Errorf("health = %d %s", status, out)
	}

	// With the database unreachable, /health reports 500.
	closed := testdbClosedPool(t)
	srv := httptest.NewServer(NewHandler(closed, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil))))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(string(body), `"disconnected"`) {
		t.Errorf("health with DB down = %d %s", resp.StatusCode, body)
	}
}

func TestCORS(t *testing.T) {
	e := newEnv(t)
	preflight := func(origin string) *http.Response {
		req, _ := http.NewRequest("OPTIONS", e.srv.URL+"/api/orders", nil)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "content-type")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	resp := preflight(testOrigin)
	if resp.StatusCode != http.StatusNoContent || resp.Header.Get("Access-Control-Allow-Origin") != testOrigin ||
		!strings.Contains(resp.Header.Get("Access-Control-Allow-Methods"), "POST") {
		t.Errorf("allowed preflight: %d %v", resp.StatusCode, resp.Header)
	}
	resp = preflight("http://evil.test")
	if resp.StatusCode != http.StatusForbidden || resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Errorf("disallowed preflight: %d %v", resp.StatusCode, resp.Header)
	}

	req, _ := http.NewRequest("GET", e.srv.URL+"/api/products", nil)
	req.Header.Set("Origin", testOrigin)
	got, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	got.Body.Close()
	if got.Header.Get("Access-Control-Allow-Origin") != testOrigin {
		t.Errorf("simple request missing CORS header: %v", got.Header)
	}
}
