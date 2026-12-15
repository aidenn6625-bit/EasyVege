// Package inventory holds products, batches, FEFO allocation and the stock
// ledger. store.go has the reads and the restock write; stock.go has the
// transaction-level stock movements that orders build on.
package inventory

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/easyvege/backend/internal/apperr"
	"github.com/easyvege/backend/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store runs inventory queries against the pool.
type Store struct {
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Batch is one delivery of a product. Dates are YYYY-MM-DD.
type Batch struct {
	ID                int64     `json:"id"`
	ProductID         int64     `json:"product_id"`
	QuantityInitial   Qty       `json:"quantity_initial"`
	QuantityRemaining Qty       `json:"quantity_remaining"`
	ArrivalDate       string    `json:"arrival_date"`
	ExpiryDate        string    `json:"expiry_date"`
	CreatedAt         time.Time `json:"created_at"`
}

// Product is a vegetable with its sellable stock: Available is the sum of
// Batches, which lists only non-expired batches that still have stock, in the
// FEFO order orders will consume them.
type Product struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Unit      string  `json:"unit"`
	Available Qty     `json:"available"`
	Batches   []Batch `json:"batches"`
}

const batchColumns = `id, product_id, quantity_initial, quantity_remaining,
	to_char(arrival_date, 'YYYY-MM-DD'), to_char(expiry_date, 'YYYY-MM-DD'), created_at`

func scanBatch(r pgx.CollectableRow) (Batch, error) {
	var b Batch
	err := r.Scan(&b.ID, &b.ProductID, &b.QuantityInitial, &b.QuantityRemaining,
		&b.ArrivalDate, &b.ExpiryDate, &b.CreatedAt)
	return b, err
}

// ListProducts returns every product with its available stock and batch breakdown.
func (s *Store) ListProducts(ctx context.Context) ([]Product, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, name, unit FROM products ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list products: %w", err)
	}
	products, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Product, error) {
		p := Product{Batches: []Batch{}}
		err := r.Scan(&p.ID, &p.Name, &p.Unit)
		return p, err
	})
	if err != nil {
		return nil, fmt.Errorf("list products: %w", err)
	}

	rows, err = s.pool.Query(ctx, `SELECT `+batchColumns+`
		FROM batches
		WHERE quantity_remaining > 0 AND expiry_date >= CURRENT_DATE
		ORDER BY product_id, expiry_date, id`)
	if err != nil {
		return nil, fmt.Errorf("list batches: %w", err)
	}
	batches, err := pgx.CollectRows(rows, scanBatch)
	if err != nil {
		return nil, fmt.Errorf("list batches: %w", err)
	}

	index := make(map[int64]*Product, len(products))
	for i := range products {
		index[products[i].ID] = &products[i]
	}
	for _, b := range batches {
		if p := index[b.ProductID]; p != nil {
			p.Batches = append(p.Batches, b)
			p.Available += b.QuantityRemaining
		}
	}
	return products, nil
}

// RestockInput is the body of POST /api/batches. ArrivalDate is optional and
// defaults to today (UTC).
type RestockInput struct {
	ProductID   int64  `json:"product_id"`
	Quantity    Qty    `json:"quantity"`
	ArrivalDate string `json:"arrival_date"`
	ExpiryDate  string `json:"expiry_date"`
}

func (in *RestockInput) validate(today time.Time) error {
	var v apperr.Validation
	if in.ProductID <= 0 {
		v.Add("product_id", "is required and must be a positive integer")
	}
	ValidateQty(&v, "quantity", in.Quantity)

	arrival := today
	if s := strings.TrimSpace(in.ArrivalDate); s != "" {
		d, err := time.Parse(time.DateOnly, s)
		switch {
		case err != nil:
			v.Add("arrival_date", "must be a valid date in YYYY-MM-DD format")
		case d.After(today):
			v.Add("arrival_date", "cannot be in the future")
		default:
			arrival = d
		}
	}
	in.ArrivalDate = arrival.Format(time.DateOnly)

	if s := strings.TrimSpace(in.ExpiryDate); s == "" {
		v.Add("expiry_date", "is required (YYYY-MM-DD)")
	} else if d, err := time.Parse(time.DateOnly, s); err != nil {
		v.Add("expiry_date", "must be a valid date in YYYY-MM-DD format")
	} else if d.Before(today) {
		v.Add("expiry_date", "is in the past; expired stock cannot be restocked")
	} else if d.Before(arrival) {
		v.Add("expiry_date", "must be on or after arrival_date")
	} else {
		in.ExpiryDate = d.Format(time.DateOnly)
	}
	return v.Err()
}

// ValidateQty applies the rules every incoming quantity must meet.
func ValidateQty(v *apperr.Validation, field string, q Qty) {
	switch {
	case q <= 0:
		v.Add(field, "must be greater than 0")
	case q > MaxQty:
		v.Add(field, "is too large")
	}
}

// Restock adds a new batch and records a '+restock' ledger row, atomically.
func (s *Store) Restock(ctx context.Context, in RestockInput) (Batch, error) {
	if err := in.validate(time.Now().UTC().Truncate(24 * time.Hour)); err != nil {
		return Batch{}, err
	}

	var batch Batch
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		exists, err := LockProducts(ctx, tx, []int64{in.ProductID})
		if err != nil {
			return err
		}
		if !exists[in.ProductID] {
			return apperr.Invalid("product_id", fmt.Sprintf("product %d does not exist", in.ProductID))
		}
		rows, err := tx.Query(ctx, `
			INSERT INTO batches (product_id, quantity_initial, quantity_remaining, arrival_date, expiry_date)
			VALUES ($1, $2, $2, $3, $4)
			RETURNING `+batchColumns,
			in.ProductID, in.Quantity, in.ArrivalDate, in.ExpiryDate)
		if err != nil {
			return fmt.Errorf("insert batch: %w", err)
		}
		if batch, err = pgx.CollectExactlyOneRow(rows, scanBatch); err != nil {
			return fmt.Errorf("insert batch: %w", err)
		}
		return insertLedger(ctx, tx, in.ProductID, batch.ID, nil, in.Quantity, "restock", "")
	})
	if db.IsCode(err, db.CodeCheckViolation) {
		// Backstop: the database rejected something validate() let through.
		return Batch{}, apperr.Invalid("batch", "rejected by database constraint: "+err.Error())
	}
	return batch, err
}

// LedgerEntry is one immutable stock movement.
type LedgerEntry struct {
	ID           int64     `json:"id"`
	ProductID    int64     `json:"product_id"`
	ProductName  string    `json:"product_name"`
	BatchID      int64     `json:"batch_id"`
	OrderID      *string   `json:"order_id"`
	ChangeAmount Qty       `json:"change_amount"`
	Reason       string    `json:"reason"`
	Note         *string   `json:"note"`
	CreatedAt    time.Time `json:"created_at"`
}

// LedgerFilter narrows GET /api/ledger. Zero values mean "no filter".
type LedgerFilter struct {
	ProductID int64
	OrderID   string
	Limit     int
}

// ListLedger returns ledger rows newest first.
func (s *Store) ListLedger(ctx context.Context, f LedgerFilter) ([]LedgerEntry, error) {
	if f.Limit <= 0 {
		f.Limit = 200
	}
	rows, err := s.pool.Query(ctx, `
		SELECT l.id, l.product_id, p.name, l.batch_id, l.order_id::text, l.change_amount,
		       l.reason, l.note, l.created_at
		FROM stock_ledger l
		JOIN products p ON p.id = l.product_id
		WHERE ($1 = 0 OR l.product_id = $1)
		  AND ($2 = '' OR l.order_id = NULLIF($2, '')::uuid)
		ORDER BY l.id DESC
		LIMIT $3`, f.ProductID, f.OrderID, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("list ledger: %w", err)
	}
	entries, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (LedgerEntry, error) {
		var e LedgerEntry
		err := r.Scan(&e.ID, &e.ProductID, &e.ProductName, &e.BatchID, &e.OrderID,
			&e.ChangeAmount, &e.Reason, &e.Note, &e.CreatedAt)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("list ledger: %w", err)
	}
	if entries == nil {
		entries = []LedgerEntry{}
	}
	return entries, nil
}
