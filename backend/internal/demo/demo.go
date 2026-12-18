// Package demo keeps the public portfolio demo clean: when DEMO_MODE is on,
// every table is wiped and refilled with fresh sample data on a fixed
// schedule (by default once a day at 00:00 UTC), and visitors can trigger the
// same reset from the demo banner.
//
// The schedule is stored in the database (table demo_state, migration 000002),
// not in memory, so it survives restarts and free-tier sleep: the first server
// process to run after a reset time has passed performs the reset, once, even
// if it was asleep at that moment. The server checks on startup, before it
// accepts requests, and then every minute.
//
// Sample dates are relative to the day of the reset, so the data never goes
// stale however long the demo runs.
package demo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/easyvege/backend/internal/inventory"
	"github.com/easyvege/backend/internal/orders"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Cooldown is the minimum time between two resets requested by visitors, so
// the reset button cannot be used to keep the database permanently busy.
const Cooldown = time.Minute

// ErrTooSoon is returned by ResetNow within Cooldown of the previous reset.
var ErrTooSoon = errors.New("demo data was reset less than a minute ago")

// Resetter performs scheduled and on-demand demo resets.
type Resetter struct {
	pool     *pgxpool.Pool
	orders   *orders.Service
	interval time.Duration
	now      func() time.Time
}

// New returns a Resetter that resets every interval, aligned to UTC midnight
// (24h: daily at 00:00 UTC; 6h: 00:00, 06:00, 12:00 and 18:00 UTC).
func New(pool *pgxpool.Pool, interval time.Duration) *Resetter {
	return &Resetter{pool: pool, orders: orders.NewService(pool), interval: interval, now: time.Now}
}

// Status is what the frontend's demo banner shows.
type Status struct {
	Enabled       bool       `json:"enabled"`
	ResetInterval string     `json:"reset_interval,omitempty"` // e.g. "24h0m0s"
	LastResetAt   *time.Time `json:"last_reset_at,omitempty"`
	NextResetAt   *time.Time `json:"next_reset_at,omitempty"`
}

// lastScheduled is the most recent scheduled reset time at or before t.
// time.Truncate counts from the zero time, which is a UTC midnight, so a 24h
// interval lands on 00:00 UTC every day.
func (r *Resetter) lastScheduled(t time.Time) time.Time {
	return t.UTC().Truncate(r.interval)
}

// Status reports when the data was last reset and when the next scheduled
// reset is due.
func (r *Resetter) Status(ctx context.Context) (Status, error) {
	var last time.Time
	if err := r.pool.QueryRow(ctx, `SELECT last_reset_at FROM demo_state WHERE id = 1`).Scan(&last); err != nil {
		return Status{}, fmt.Errorf("read demo state: %w", err)
	}
	next := r.lastScheduled(r.now()).Add(r.interval)
	last = last.UTC()
	return Status{Enabled: true, ResetInterval: r.interval.String(), LastResetAt: &last, NextResetAt: &next}, nil
}

// ResetIfDue resets the demo data if a scheduled reset time has passed since
// the last reset. It reports whether it reset. Safe to call from many
// processes at once: the demo_state row lock lets exactly one of them reset.
func (r *Resetter) ResetIfDue(ctx context.Context) (bool, error) {
	return r.reset(ctx, func(last time.Time) (bool, error) {
		return last.Before(r.lastScheduled(r.now())), nil
	})
}

// ResetNow resets the demo data immediately (the banner's button), unless the
// last reset was less than Cooldown ago.
func (r *Resetter) ResetNow(ctx context.Context) error {
	_, err := r.reset(ctx, func(last time.Time) (bool, error) {
		if r.now().Sub(last) < Cooldown {
			return false, ErrTooSoon
		}
		return true, nil
	})
	return err
}

func (r *Resetter) reset(ctx context.Context, decide func(last time.Time) (bool, error)) (bool, error) {
	did := false
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var last time.Time
		// The row lock serialises concurrent resets; whoever waits sees the
		// new last_reset_at afterwards and decides not to reset again.
		if err := tx.QueryRow(ctx, `SELECT last_reset_at FROM demo_state WHERE id = 1 FOR UPDATE`).Scan(&last); err != nil {
			return fmt.Errorf("lock demo state (is migration 000002 applied?): %w", err)
		}
		ok, err := decide(last)
		if err != nil || !ok {
			return err
		}
		// No arguments, so pgx sends this as one simple-protocol query, which
		// accepts several statements (also through a transaction pooler).
		if _, err := tx.Exec(ctx, resetSQL); err != nil {
			return fmt.Errorf("reload demo data: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE demo_state SET last_reset_at = now() WHERE id = 1`); err != nil {
			return fmt.Errorf("record demo reset: %w", err)
		}
		did = true
		return nil
	})
	if err != nil || !did {
		return false, err
	}
	// Orders go through the real order service (FEFO allocation, ledger rows),
	// exactly as if a customer had placed them, so the sample data always obeys
	// the same rules as live data.
	if err := r.placeSampleOrders(ctx); err != nil {
		return true, fmt.Errorf("demo data reset, but sample orders failed: %w", err)
	}
	return true, nil
}

// resetSQL empties every table and loads the sample catalogue and batches.
// Dates are relative to CURRENT_DATE (UTC on Supabase and in docker compose).
//
// FEFO showcases built in:
//   - Tomato has an EXPIRED batch with stock: orders skip it, and the expiry
//     sweep writes it off (a '-spoilage' row appears in the ledger).
//   - Tomato and Carrot each have a batch that arrived LATER but expires
//     SOONER: FEFO sells it first (FIFO would not).
//   - Spinach has a small batch expiring tomorrow, so an order spans two batches.
//   - Cabbage is out of stock, Broccoli is low.
const resetSQL = `
TRUNCATE stock_ledger, order_allocations, order_items, orders, batches, products RESTART IDENTITY;

INSERT INTO products (name, unit) VALUES
    ('Tomato',   'kg'),
    ('Carrot',   'kg'),
    ('Spinach',  'bunch'),
    ('Potato',   'kg'),
    ('Broccoli', 'kg'),
    ('Cabbage',  'piece');

INSERT INTO batches (product_id, quantity_initial, quantity_remaining, arrival_date, expiry_date)
SELECT p.id, b.qty, b.qty, CURRENT_DATE + b.arrived, CURRENT_DATE + b.expires
FROM (VALUES
    -- #  product      qty      arrived  expires
    (1, 'Tomato',      5.000,   -8,      -1),   -- expired with stock: skipped, then spoiled
    (2, 'Tomato',     40.000,   -4,       6),   -- older delivery, later expiry
    (3, 'Tomato',     25.000,   -1,       3),   -- newer delivery, sooner expiry: sold first
    (4, 'Carrot',     60.000,   -6,      20),
    (5, 'Carrot',     30.000,   -2,       9),   -- newer, sooner expiry: sold first
    (6, 'Spinach',     8.000,   -3,       1),   -- small, expires tomorrow
    (7, 'Spinach',    30.000,   -1,       4),
    (8, 'Potato',    120.000,   -5,      45),
    (9, 'Broccoli',    6.500,   -2,       2)    -- low stock, expiring soon
) AS b(ord, product_name, qty, arrived, expires)
JOIN products p ON p.name = b.product_name
ORDER BY b.ord;  -- batch ids follow this list

INSERT INTO stock_ledger (product_id, batch_id, change_amount, reason, note)
SELECT product_id, id, quantity_initial, 'restock', 'demo data'
FROM batches
ORDER BY id;
`

type sampleOrder struct {
	company string
	items   [][2]string // {product name, quantity}
	delete  bool        // delete it afterwards, to show a 'deleted' order and '+return' rows
}

var sampleOrders = []sampleOrder{
	{company: "Green Leaf Cafe", items: [][2]string{{"Tomato", "12"}, {"Spinach", "10"}}}, // spinach spans two batches
	{company: "Harbour Bistro", items: [][2]string{{"Carrot", "15.5"}, {"Potato", "20"}}},
	{company: "Sunrise Bakery", items: [][2]string{{"Broccoli", "2"}}, delete: true},
}

func (r *Resetter) placeSampleOrders(ctx context.Context) error {
	ids := map[string]int64{}
	rows, err := r.pool.Query(ctx, `SELECT name, id FROM products`)
	if err != nil {
		return err
	}
	var name string
	var id int64
	if _, err := pgx.ForEachRow(rows, []any{&name, &id}, func() error { ids[name] = id; return nil }); err != nil {
		return err
	}

	stamp := r.now().UTC().Format("20060102T150405.000")
	for i, s := range sampleOrders {
		in := orders.CreateInput{
			CompanyName:    s.company,
			IdempotencyKey: fmt.Sprintf("demo-%s-%d", stamp, i),
		}
		for _, it := range s.items {
			q, err := inventory.ParseQty(it[1])
			if err != nil {
				return err
			}
			in.Items = append(in.Items, orders.ItemInput{ProductID: ids[it[0]], Quantity: q})
		}
		o, _, err := r.orders.Create(ctx, in, "demo data")
		if err != nil {
			return fmt.Errorf("sample order for %s: %w", s.company, err)
		}
		if s.delete {
			if _, err := r.orders.Delete(ctx, o.ID); err != nil {
				return fmt.Errorf("delete sample order for %s: %w", s.company, err)
			}
		}
	}
	return nil
}

// Run checks every interval whether a scheduled reset is due, until ctx is
// cancelled. Failures are logged and retried on the next tick.
func (r *Resetter) Run(ctx context.Context, every time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			r.check(ctx, log, "scheduled")
		}
	}
}

// CheckNow runs one scheduled-reset check and logs the outcome. Used on startup.
func (r *Resetter) CheckNow(ctx context.Context, log *slog.Logger) {
	r.check(ctx, log, "startup")
}

func (r *Resetter) check(ctx context.Context, log *slog.Logger, when string) {
	did, err := r.ResetIfDue(ctx)
	switch {
	case err != nil && ctx.Err() == nil:
		log.Error("demo reset failed", "when", when, "err", err)
	case did:
		log.Info("demo data reset", "when", when)
	}
}
