package demo

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/easyvege/backend/internal/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
)

func count(t *testing.T, pool *pgxpool.Pool, sql string) int {
	t.Helper()
	var n int
	if err := pool.QueryRow(context.Background(), sql).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func setLastReset(t *testing.T, pool *pgxpool.Pool, at time.Time) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `UPDATE demo_state SET last_reset_at = $1`, at); err != nil {
		t.Fatal(err)
	}
}

// assertCleanSample checks the sample data and that stock is consistent:
// every batch's remaining quantity equals the sum of its ledger rows.
func assertCleanSample(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	if n := count(t, pool, `SELECT count(*) FROM products`); n != 6 {
		t.Errorf("products = %d, want 6", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM orders WHERE status = 'active'`); n != 2 {
		t.Errorf("active orders = %d, want 2", n)
	}
	if n := count(t, pool, `SELECT count(*) FROM orders WHERE status = 'deleted'`); n != 1 {
		t.Errorf("deleted orders = %d, want 1", n)
	}
	if n := count(t, pool, `
		SELECT count(*) FROM batches b
		WHERE b.quantity_remaining <> (SELECT coalesce(sum(change_amount), 0) FROM stock_ledger l WHERE l.batch_id = b.id)`); n != 0 {
		t.Errorf("%d batches disagree with their ledger", n)
	}
	// FEFO: Green Leaf's 10 spinach spans the batch expiring tomorrow (8) and the next one (2).
	if n := count(t, pool, `
		SELECT count(*) FROM order_allocations a
		JOIN orders o ON o.id = a.order_id JOIN batches b ON b.id = a.batch_id JOIN products p ON p.id = b.product_id
		WHERE o.company_name = 'Green Leaf Cafe' AND p.name = 'Spinach'`); n != 2 {
		t.Errorf("spinach allocations = %d, want 2 (FEFO across batches)", n)
	}
	// The expired tomato batch is never sold from.
	if n := count(t, pool, `
		SELECT count(*) FROM order_allocations a JOIN batches b ON b.id = a.batch_id
		WHERE b.expiry_date < CURRENT_DATE`); n != 0 {
		t.Errorf("%d allocations from expired batches", n)
	}
}

func TestScheduledReset(t *testing.T) {
	pool := testdb.New(t, "demo")
	ctx := context.Background()
	r := New(pool, 24*time.Hour)
	now := time.Date(2026, 12, 19, 15, 30, 0, 0, time.UTC)
	r.now = func() time.Time { return now }

	// A fresh database has never been reset: the reset is due.
	did, err := r.ResetIfDue(ctx)
	if err != nil || !did {
		t.Fatalf("first ResetIfDue = %v, %v; want true", did, err)
	}
	assertCleanSample(t, pool)

	// Pretend the reset ran at 00:05 today: nothing is due until tomorrow 00:00.
	setLastReset(t, pool, time.Date(2026, 12, 19, 0, 5, 0, 0, time.UTC))
	if did, err := r.ResetIfDue(ctx); err != nil || did {
		t.Fatalf("same-day ResetIfDue = %v, %v; want false", did, err)
	}

	// A visitor makes a mess.
	if _, err := pool.Exec(ctx, `INSERT INTO products (name, unit) VALUES ('Mess', 'kg')`); err != nil {
		t.Fatal(err)
	}

	// Two months later, the server wakes up in the evening: the reset is overdue.
	now = time.Date(2027, 2, 19, 19, 0, 0, 0, time.UTC)
	if did, err := r.ResetIfDue(ctx); err != nil || !did {
		t.Fatalf("overdue ResetIfDue = %v, %v; want true", did, err)
	}
	assertCleanSample(t, pool)
	if n := count(t, pool, `SELECT count(*) FROM products WHERE name = 'Mess'`); n != 0 {
		t.Error("visitor data survived the reset")
	}

	st, err := r.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2027, 2, 20, 0, 0, 0, 0, time.UTC); !st.NextResetAt.Equal(want) {
		t.Errorf("next reset = %v, want %v", st.NextResetAt, want)
	}
}

func TestConcurrentResetsHappenOnce(t *testing.T) {
	pool := testdb.New(t, "demo_concurrent")
	r := New(pool, 24*time.Hour)

	var wg sync.WaitGroup
	results := make(chan bool, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			did, err := r.ResetIfDue(context.Background())
			if err != nil {
				t.Error(err)
			}
			results <- did
		}()
	}
	wg.Wait()
	close(results)
	resets := 0
	for did := range results {
		if did {
			resets++
		}
	}
	if resets != 1 {
		t.Fatalf("%d resets, want exactly 1", resets)
	}
	assertCleanSample(t, pool)
}

func TestResetNowCooldown(t *testing.T) {
	pool := testdb.New(t, "demo_now")
	ctx := context.Background()
	r := New(pool, 24*time.Hour)

	if err := r.ResetNow(ctx); err != nil {
		t.Fatalf("first ResetNow: %v", err)
	}
	assertCleanSample(t, pool)
	if err := r.ResetNow(ctx); !errors.Is(err, ErrTooSoon) {
		t.Fatalf("second ResetNow = %v, want ErrTooSoon", err)
	}
	setLastReset(t, pool, time.Now().Add(-2*time.Minute))
	if err := r.ResetNow(ctx); err != nil {
		t.Fatalf("ResetNow after cooldown: %v", err)
	}
	assertCleanSample(t, pool)
}
