package orders

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/easyvege/backend/internal/inventory"
	"github.com/jackc/pgx/v5"
)

// SweepResult reports what one expiry sweep changed.
type SweepResult struct {
	ExpiredOrders  []string                 `json:"expired_orders"`
	SpoiledBatches []inventory.SpoiledBatch `json:"spoiled_batches"`
}

// RunExpirySweep keeps stock honest about time passing. In one transaction it:
//
//  1. Expires every 'active' order whose expires_at has passed: marks it
//     'expired' and returns its allocations to their batches ('+return').
//  2. Writes off every batch whose expiry_date is before today and still has
//     stock: quantity_remaining = 0 and a '-spoilage' ledger row.
//
// Step 1 runs first so that stock an expired order returns to an already
// expired batch is caught by step 2 in the same sweep: the ledger then shows
// "+return" followed by "-spoilage" for that batch.
//
// It is safe to call at any time and from many goroutines at once: orders that
// another transaction is editing are skipped (SKIP LOCKED) and picked up by the
// next sweep, and when there is nothing to do it only runs two indexed reads.
func (s *Service) RunExpirySweep(ctx context.Context) (SweepResult, error) {
	res := SweepResult{ExpiredOrders: []string{}, SpoiledBatches: []inventory.SpoiledBatch{}}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		res.ExpiredOrders = res.ExpiredOrders[:0]
		rows, err := tx.Query(ctx, `
			SELECT id::text FROM orders
			WHERE status = 'active' AND expires_at < now()
			ORDER BY id
			FOR UPDATE SKIP LOCKED`)
		if err != nil {
			return fmt.Errorf("find expired orders: %w", err)
		}
		expired, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return fmt.Errorf("find expired orders: %w", err)
		}

		// Lock every product this sweep will touch, in id order, before any batch.
		productIDs, err := inventory.ProductsWithExpiredStock(ctx, tx)
		if err != nil {
			return err
		}
		for _, id := range expired {
			ids, err := inventory.OrderProductIDs(ctx, tx, id)
			if err != nil {
				return err
			}
			productIDs = append(productIDs, ids...)
		}
		if len(productIDs) == 0 {
			return nil
		}
		slices.Sort(productIDs)
		productIDs = slices.Compact(productIDs)
		if _, err := inventory.LockProducts(ctx, tx, productIDs); err != nil {
			return err
		}

		for _, id := range expired {
			if err := inventory.ReleaseOrder(ctx, tx, id, "order expired"); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`UPDATE orders SET status = $2, updated_at = now() WHERE id = $1`, id, StatusExpired); err != nil {
				return fmt.Errorf("expire order %s: %w", id, err)
			}
		}
		res.ExpiredOrders = append(res.ExpiredOrders, expired...)

		spoiled, err := inventory.SpoilExpired(ctx, tx, productIDs)
		if err != nil {
			return err
		}
		res.SpoiledBatches = append(res.SpoiledBatches[:0], spoiled...)
		return nil
	})
	if err != nil {
		return SweepResult{}, fmt.Errorf("expiry sweep: %w", err)
	}
	return res, nil
}

// RunSweeper calls RunExpirySweep every interval until ctx is cancelled.
// Failures are logged and retried on the next tick.
func (s *Service) RunSweeper(ctx context.Context, interval time.Duration, log *slog.Logger) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			res, err := s.RunExpirySweep(ctx)
			switch {
			case err != nil && ctx.Err() == nil:
				log.Error("background expiry sweep failed", "err", err)
			case len(res.ExpiredOrders) > 0 || len(res.SpoiledBatches) > 0:
				log.Info("background expiry sweep",
					"expired_orders", len(res.ExpiredOrders), "spoiled_batches", len(res.SpoiledBatches))
			}
		}
	}
}
