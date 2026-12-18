package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/easyvege/backend/internal/inventory"
	"github.com/easyvege/backend/internal/orders"
	"github.com/easyvege/backend/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

const testOrigin = "http://allowed.test"

// env is one test's server, database and recorded notifications.
type env struct {
	t        *testing.T
	pool     *pgxpool.Pool
	srv      *httptest.Server
	notifier *fakeNotifier
}

func newEnv(t *testing.T) *env {
	t.Helper()
	// Each test gets a fresh database: the expiry sweep is global, so sharing
	// one would let one test's expired data show up in another's ledger.
	pool := testdb.New(t, "api")
	n := &fakeNotifier{}
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(NewHandler(pool, n, []string{testOrigin}, quiet))
	t.Cleanup(srv.Close)
	return &env{t: t, pool: pool, srv: srv, notifier: n}
}

// fakeNotifier records OrderPlaced calls instead of calling Telegram.
type fakeNotifier struct {
	mu     sync.Mutex
	placed []orders.Order
}

func (f *fakeNotifier) OrderPlaced(o orders.Order) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.placed = append(f.placed, o)
}

func (f *fakeNotifier) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.placed)
}

// do sends a request; body may be nil, a string (sent raw) or a value (sent as JSON).
func (e *env) do(method, path string, body any) (int, []byte) {
	e.t.Helper()
	var r io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		r = strings.NewReader(b)
	default:
		buf, err := json.Marshal(b)
		if err != nil {
			e.t.Fatal(err)
		}
		r = bytes.NewReader(buf)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, r)
	if err != nil {
		e.t.Fatal(err)
	}
	if r != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

// decode unmarshals a response body, failing the test on error.
func decode[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("decode %T from %s: %v", v, b, err)
	}
	return v
}

// product creates a product and returns its id.
func (e *env) product(name, unit string) int64 {
	e.t.Helper()
	var id int64
	err := e.pool.QueryRow(context.Background(),
		`INSERT INTO products (name, unit) VALUES ($1, $2) RETURNING id`, name, unit).Scan(&id)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// batch inserts a batch directly (so tests can create already-expired stock,
// which the API refuses) with the matching restock ledger row. Offsets are
// days relative to today.
func (e *env) batch(productID int64, qty string, arrivalOffset, expiryOffset int) int64 {
	e.t.Helper()
	var id int64
	err := e.pool.QueryRow(context.Background(), `
		WITH b AS (
			INSERT INTO batches (product_id, quantity_initial, quantity_remaining, arrival_date, expiry_date)
			VALUES ($1, $2::numeric, $2::numeric, CURRENT_DATE + $3::int, CURRENT_DATE + $4::int)
			RETURNING id, product_id, quantity_initial
		)
		INSERT INTO stock_ledger (product_id, batch_id, change_amount, reason, note)
		SELECT product_id, id, quantity_initial, 'restock', 'test' FROM b
		RETURNING batch_id`, productID, qty, arrivalOffset, expiryOffset).Scan(&id)
	if err != nil {
		e.t.Fatal(err)
	}
	return id
}

// remaining returns a batch's quantity_remaining.
func (e *env) remaining(batchID int64) inventory.Qty {
	e.t.Helper()
	var q inventory.Qty
	if err := e.pool.QueryRow(context.Background(),
		`SELECT quantity_remaining FROM batches WHERE id = $1`, batchID).Scan(&q); err != nil {
		e.t.Fatal(err)
	}
	return q
}

func (e *env) count(query string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

// checkInvariants verifies the bookkeeping rules that must hold after any
// sequence of operations:
//  1. no batch has negative stock;
//  2. every batch's quantity_remaining equals the sum of its ledger rows;
//  3. stock held by orders (order_allocations) equals sales minus returns.
func (e *env) checkInvariants() {
	e.t.Helper()
	ctx := context.Background()
	if n := e.count(`SELECT count(*) FROM batches WHERE quantity_remaining < 0`); n != 0 {
		e.t.Errorf("%d batches have negative stock", n)
	}
	rows, err := e.pool.Query(ctx, `
		SELECT b.id, b.quantity_remaining::text, COALESCE(SUM(l.change_amount), 0)::text
		FROM batches b LEFT JOIN stock_ledger l ON l.batch_id = b.id
		GROUP BY b.id
		HAVING b.quantity_remaining <> COALESCE(SUM(l.change_amount), 0)`)
	if err != nil {
		e.t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		var rem, sum string
		rows.Scan(&id, &rem, &sum)
		e.t.Errorf("batch %d: quantity_remaining %s but ledger sums to %s", id, rem, sum)
	}
	rows.Close()

	var held, net inventory.Qty
	if err := e.pool.QueryRow(ctx, `
		SELECT (SELECT COALESCE(SUM(quantity), 0) FROM order_allocations),
		       (SELECT COALESCE(-SUM(change_amount), 0) FROM stock_ledger WHERE reason IN ('sale', 'return'))`,
	).Scan(&held, &net); err != nil {
		e.t.Fatal(err)
	}
	if held != net {
		e.t.Errorf("orders hold %s but sales minus returns is %s", held, net)
	}
}

// orderBody builds a POST /api/orders body for one product.
func orderBody(company, key string, productID int64, qty string) string {
	return fmt.Sprintf(`{"company_name":%q,"idempotency_key":%q,"items":[{"product_id":%d,"quantity":%s}]}`,
		company, key, productID, qty)
}

// testdbClosedPool returns a pool for a port where nothing listens, to
// simulate the database being down. pgxpool connects lazily, so creating it
// succeeds and the first Ping fails.
func testdbClosedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), "postgres://nobody:nothing@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}
