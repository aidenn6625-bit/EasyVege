package inventory

// Stock movement primitives. Every function here runs inside a caller's
// transaction (pgx.Tx) and writes the matching stock_ledger row for each change
// to batches.quantity_remaining, so that for every batch:
//
//	quantity_remaining == SUM(stock_ledger.change_amount)
//
// Locking rule (prevents deadlocks): a transaction that changes stock first
// locks any order row it touches, then the affected products in ascending id
// order (LockProducts), and only then batch rows. Because every writer takes
// the product locks first, two transactions can never hold batch locks of the
// same product in opposite orders.

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/easyvege/backend/internal/apperr"
	"github.com/jackc/pgx/v5"
)

// LockProducts locks the given products (FOR NO KEY UPDATE, so foreign-key
// checks from other inserts are not blocked) in ascending id order and returns
// the ids that exist. The caller decides whether a missing id is an error.
func LockProducts(ctx context.Context, tx pgx.Tx, ids []int64) (map[int64]bool, error) {
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	rows, err := tx.Query(ctx,
		`SELECT id FROM products WHERE id = ANY($1) ORDER BY id FOR NO KEY UPDATE`, sorted)
	if err != nil {
		return nil, fmt.Errorf("lock products: %w", err)
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("lock products: %w", err)
	}
	exists := make(map[int64]bool, len(found))
	for _, id := range found {
		exists[id] = true
	}
	return exists, nil
}

// Request is "this much of this product" for allocation.
type Request struct {
	ProductID int64
	Quantity  Qty
}

// Shortage describes one product that cannot be supplied; it is returned to
// the client inside the 409 response.
type Shortage struct {
	ProductID int64 `json:"product_id"`
	Requested Qty   `json:"requested"`
	Available Qty   `json:"available"`
}

// Allocation is the stock an order took from one batch.
type Allocation struct {
	BatchID   int64 `json:"batch_id"`
	ProductID int64 `json:"product_id"`
	Quantity  Qty   `json:"quantity"`
}

type fefoBatch struct {
	id        int64
	remaining Qty
}

// lockAvailableBatches locks a product's usable batches in FEFO order: still
// has stock, not expired (usable up to and including its expiry date), soonest
// expiry first, ties broken by id. Served by the partial index batches_fefo_idx.
func lockAvailableBatches(ctx context.Context, tx pgx.Tx, productID int64) ([]fefoBatch, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, quantity_remaining
		FROM batches
		WHERE product_id = $1
		  AND quantity_remaining > 0
		  AND expiry_date >= CURRENT_DATE
		ORDER BY expiry_date ASC, id ASC
		FOR UPDATE`, productID)
	if err != nil {
		return nil, fmt.Errorf("lock batches for product %d: %w", productID, err)
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (fefoBatch, error) {
		var b fefoBatch
		err := r.Scan(&b.id, &b.remaining)
		return b, err
	})
}

// AllocateFEFO takes stock for an order. The products must already be locked
// with LockProducts. It first checks every request, and if any product is short
// it returns an *apperr.Conflict listing all shortages without changing
// anything (the caller rolls back). Otherwise it deducts from batches in FEFO
// order and writes one order_allocations row and one 'sale' ledger row per
// batch used.
func AllocateFEFO(ctx context.Context, tx pgx.Tx, orderID string, reqs []Request, note string) ([]Allocation, error) {
	batchesByProduct := make(map[int64][]fefoBatch, len(reqs))
	var shortages []Shortage
	for _, req := range reqs {
		batches, err := lockAvailableBatches(ctx, tx, req.ProductID)
		if err != nil {
			return nil, err
		}
		var available Qty
		for _, b := range batches {
			available += b.remaining
		}
		if available < req.Quantity {
			shortages = append(shortages, Shortage{ProductID: req.ProductID, Requested: req.Quantity, Available: available})
		}
		batchesByProduct[req.ProductID] = batches
	}
	if len(shortages) > 0 {
		return nil, &apperr.Conflict{Message: "out of stock / insufficient stock", Details: shortages}
	}

	var allocs []Allocation
	for _, req := range reqs {
		need := req.Quantity
		for _, b := range batchesByProduct[req.ProductID] {
			if need == 0 {
				break
			}
			take := min(need, b.remaining)
			need -= take

			if _, err := tx.Exec(ctx,
				`UPDATE batches SET quantity_remaining = quantity_remaining - $2 WHERE id = $1`,
				b.id, take); err != nil {
				return nil, fmt.Errorf("deduct batch %d: %w", b.id, err)
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO order_allocations (order_id, batch_id, quantity) VALUES ($1, $2, $3)`,
				orderID, b.id, take); err != nil {
				return nil, fmt.Errorf("record allocation: %w", err)
			}
			if err := insertLedger(ctx, tx, req.ProductID, b.id, &orderID, -take, "sale", note); err != nil {
				return nil, err
			}
			allocs = append(allocs, Allocation{BatchID: b.id, ProductID: req.ProductID, Quantity: take})
		}
	}
	return allocs, nil
}

// OrderProductIDs returns the products an order holds stock of or asked for,
// i.e. the products to lock before releasing or re-allocating it.
func OrderProductIDs(ctx context.Context, tx pgx.Tx, orderID string) ([]int64, error) {
	rows, err := tx.Query(ctx, `
		SELECT b.product_id FROM order_allocations a JOIN batches b ON b.id = a.batch_id WHERE a.order_id = $1
		UNION
		SELECT product_id FROM order_items WHERE order_id = $1`, orderID)
	if err != nil {
		return nil, fmt.Errorf("order products: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ReleaseOrder returns every allocation of an order to the batch it came from,
// writing a '+return' ledger row for each, and removes the allocations.
// The order's products must already be locked. Stock returned to a batch that
// has since expired is then written off by SpoilExpired, which the caller runs
// next, so the ledger shows "+return" followed by "-spoilage".
func ReleaseOrder(ctx context.Context, tx pgx.Tx, orderID, note string) error {
	rows, err := tx.Query(ctx, `
		DELETE FROM order_allocations a
		USING batches b
		WHERE a.order_id = $1 AND b.id = a.batch_id
		RETURNING a.batch_id, b.product_id, a.quantity`, orderID)
	if err != nil {
		return fmt.Errorf("remove allocations: %w", err)
	}
	released, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Allocation, error) {
		var a Allocation
		err := r.Scan(&a.BatchID, &a.ProductID, &a.Quantity)
		return a, err
	})
	if err != nil {
		return fmt.Errorf("remove allocations: %w", err)
	}
	// Return in batch id order so concurrent releases lock batches consistently.
	slices.SortFunc(released, func(a, b Allocation) int { return cmp.Compare(a.BatchID, b.BatchID) })
	for _, a := range released {
		if _, err := tx.Exec(ctx,
			`UPDATE batches SET quantity_remaining = quantity_remaining + $2 WHERE id = $1`,
			a.BatchID, a.Quantity); err != nil {
			return fmt.Errorf("return stock to batch %d: %w", a.BatchID, err)
		}
		if err := insertLedger(ctx, tx, a.ProductID, a.BatchID, &orderID, a.Quantity, "return", note); err != nil {
			return err
		}
	}
	return nil
}

// SpoiledBatch is a batch whose leftover stock was written off.
type SpoiledBatch struct {
	BatchID   int64 `json:"batch_id"`
	ProductID int64 `json:"product_id"`
	Quantity  Qty   `json:"quantity"`
}

// SpoilExpired writes off all remaining stock in expired batches of the given
// (already locked) products: quantity_remaining becomes 0 and a '-spoilage'
// ledger row records the loss. A batch is expired once CURRENT_DATE is past
// its expiry_date.
func SpoilExpired(ctx context.Context, tx pgx.Tx, productIDs []int64) ([]SpoiledBatch, error) {
	if len(productIDs) == 0 {
		return nil, nil
	}
	// The old remaining quantity is read from a locked subquery, because
	// RETURNING only sees the new value (0).
	rows, err := tx.Query(ctx, `
		WITH expired AS (
			SELECT id, product_id, quantity_remaining AS qty
			FROM batches
			WHERE product_id = ANY($1)
			  AND quantity_remaining > 0
			  AND expiry_date < CURRENT_DATE
			ORDER BY id
			FOR UPDATE
		)
		UPDATE batches b SET quantity_remaining = 0
		FROM expired e
		WHERE b.id = e.id
		RETURNING e.id, e.product_id, e.qty`, productIDs)
	if err != nil {
		return nil, fmt.Errorf("spoil expired batches: %w", err)
	}
	spoiled, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (SpoiledBatch, error) {
		var s SpoiledBatch
		err := r.Scan(&s.BatchID, &s.ProductID, &s.Quantity)
		return s, err
	})
	if err != nil {
		return nil, fmt.Errorf("spoil expired batches: %w", err)
	}
	for _, s := range spoiled {
		if err := insertLedger(ctx, tx, s.ProductID, s.BatchID, nil, -s.Quantity, "spoilage", "batch expired"); err != nil {
			return nil, err
		}
	}
	return spoiled, nil
}

// ProductsWithExpiredStock lists products that have expired batches still
// holding stock, i.e. the products SpoilExpired would touch.
func ProductsWithExpiredStock(ctx context.Context, tx pgx.Tx) ([]int64, error) {
	rows, err := tx.Query(ctx, `
		SELECT DISTINCT product_id FROM batches
		WHERE quantity_remaining > 0 AND expiry_date < CURRENT_DATE`)
	if err != nil {
		return nil, fmt.Errorf("find expired stock: %w", err)
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

func insertLedger(ctx context.Context, tx pgx.Tx, productID, batchID int64, orderID *string, change Qty, reason, note string) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO stock_ledger (product_id, batch_id, order_id, change_amount, reason, note)
		VALUES ($1, $2, $3, $4, $5, NULLIF($6, ''))`,
		productID, batchID, orderID, change, reason, note)
	if err != nil {
		return fmt.Errorf("write %s ledger row: %w", reason, err)
	}
	return nil
}
