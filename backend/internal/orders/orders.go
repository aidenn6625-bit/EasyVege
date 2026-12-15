// Package orders holds order creation, editing, deletion and expiry.
//
// Every operation that moves stock runs in one PostgreSQL transaction and uses
// the inventory package's primitives, so batches, order_allocations and
// stock_ledger always change together or not at all.
package orders

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/easyvege/backend/internal/apperr"
	"github.com/easyvege/backend/internal/inventory"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Qty = inventory.Qty

// Order statuses, as allowed by the orders.status CHECK constraint.
const (
	StatusActive  = "active"
	StatusExpired = "expired"
	StatusDeleted = "deleted"
)

// HoldPeriod is how long an active order holds its stock before the expiry
// sweep releases it.
const HoldPeriod = "3 days"

// Limits on free-text input.
const (
	maxCompanyName    = 200
	maxIdempotencyKey = 255
	maxItems          = 50
)

// Order is an order with what was asked for (Items) and which batches the
// stock is currently held from (Allocations; empty once expired or deleted).
type Order struct {
	ID             string           `json:"id"`
	CompanyName    string           `json:"company_name"`
	Status         string           `json:"status"`
	IdempotencyKey string           `json:"idempotency_key"`
	TotalQuantity  Qty              `json:"total_quantity"`
	ExpiresAt      time.Time        `json:"expires_at"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
	Items          []Item           `json:"items"`
	Allocations    []AllocationView `json:"allocations"`
}

type Item struct {
	ProductID   int64  `json:"product_id"`
	ProductName string `json:"product_name"`
	Unit        string `json:"unit"`
	Quantity    Qty    `json:"quantity"`
}

type AllocationView struct {
	BatchID    int64  `json:"batch_id"`
	ProductID  int64  `json:"product_id"`
	Quantity   Qty    `json:"quantity"`
	ExpiryDate string `json:"expiry_date"`
}

// ItemInput is one requested line of an order.
type ItemInput struct {
	ProductID int64 `json:"product_id"`
	Quantity  Qty   `json:"quantity"`
}

// CreateInput is the body of POST /api/orders and POST /api/admin/orders.
type CreateInput struct {
	CompanyName    string      `json:"company_name"`
	IdempotencyKey string      `json:"idempotency_key"`
	Items          []ItemInput `json:"items"`
}

// UpdateInput is the body of PUT /api/admin/orders/{id}. Omitted fields are
// left unchanged; Items, when given, replaces the order's items entirely.
type UpdateInput struct {
	CompanyName *string      `json:"company_name"`
	Items       *[]ItemInput `json:"items"`
}

// Service runs order operations against the pool.
type Service struct {
	pool *pgxpool.Pool
}

func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// ---------------------------------------------------------------------------
// Validation
// ---------------------------------------------------------------------------

func validateCompanyName(v *apperr.Validation, name string) string {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		v.Add("company_name", "is required")
	case len(name) > maxCompanyName:
		v.Add("company_name", fmt.Sprintf("must be at most %d characters", maxCompanyName))
	}
	return name
}

func validateItems(v *apperr.Validation, items []ItemInput) {
	if len(items) == 0 {
		v.Add("items", "must contain at least one item")
		return
	}
	if len(items) > maxItems {
		v.Add("items", fmt.Sprintf("must contain at most %d items", maxItems))
		return
	}
	seen := make(map[int64]bool, len(items))
	for i, it := range items {
		field := fmt.Sprintf("items[%d]", i)
		if it.ProductID <= 0 {
			v.Add(field+".product_id", "is required and must be a positive integer")
		} else if seen[it.ProductID] {
			v.Add(field+".product_id", "is listed more than once; combine the quantities into one item")
		}
		seen[it.ProductID] = true
		inventory.ValidateQty(v, field+".quantity", it.Quantity)
	}
}

func (in *CreateInput) validate() error {
	var v apperr.Validation
	in.CompanyName = validateCompanyName(&v, in.CompanyName)
	in.IdempotencyKey = strings.TrimSpace(in.IdempotencyKey)
	switch {
	case in.IdempotencyKey == "":
		v.Add("idempotency_key", "is required (generate one per order form submission, e.g. a UUID)")
	case len(in.IdempotencyKey) > maxIdempotencyKey:
		v.Add("idempotency_key", fmt.Sprintf("must be at most %d characters", maxIdempotencyKey))
	}
	validateItems(&v, in.Items)
	return v.Err()
}

func (in *UpdateInput) validate() error {
	var v apperr.Validation
	if in.CompanyName == nil && in.Items == nil {
		v.Add("body", "must set company_name and/or items")
	}
	if in.CompanyName != nil {
		name := validateCompanyName(&v, *in.CompanyName)
		in.CompanyName = &name
	}
	if in.Items != nil {
		validateItems(&v, *in.Items)
	}
	return v.Err()
}

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// ValidateID checks that an order id from a URL is a UUID.
func ValidateID(id string) error {
	if !uuidRE.MatchString(id) {
		return apperr.Invalid("id", "must be an order UUID")
	}
	return nil
}

// ---------------------------------------------------------------------------
// Create
// ---------------------------------------------------------------------------

// Create places an order and reports whether it was newly created (false
// means the idempotency key was already used and the existing order is
// returned untouched, with no stock deducted).
//
// Steps, all in one transaction:
//  1. Claim the idempotency key by inserting the order row with
//     ON CONFLICT DO NOTHING. This is the race-safe form of "check whether the
//     key exists": if a concurrent request with the same key is still in
//     flight, PostgreSQL makes this insert wait for it, so exactly one wins.
//  2. Lock the requested products, then their non-expired batches
//     (SELECT ... FOR UPDATE ORDER BY expiry_date, id).
//  3. If any product is short, return 409 and roll back (the key is released).
//  4. Deduct across batches in FEFO order, writing order_items,
//     order_allocations and '-sale' ledger rows.
//  5. Commit.
func (s *Service) Create(ctx context.Context, in CreateInput, note string) (Order, bool, error) {
	if err := in.validate(); err != nil {
		return Order{}, false, err
	}

	var orderID string
	created := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `
			INSERT INTO orders (company_name, idempotency_key, expires_at)
			VALUES ($1, $2, now() + INTERVAL '`+HoldPeriod+`')
			ON CONFLICT (idempotency_key) DO NOTHING
			RETURNING id::text`, in.CompanyName, in.IdempotencyKey).Scan(&orderID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // key already used: nothing to do, the existing order is loaded below
		}
		if err != nil {
			return fmt.Errorf("insert order: %w", err)
		}
		created = true
		return s.allocateItems(ctx, tx, orderID, in.Items, note)
	})
	if err != nil {
		return Order{}, false, err
	}

	if !created {
		o, err := s.getBy(ctx, `o.idempotency_key = $1`, in.IdempotencyKey)
		return o, false, err
	}
	o, err := s.Get(ctx, orderID)
	return o, true, err
}

// allocateItems locks the items' products, checks they exist, records
// order_items, allocates stock FEFO and sets the order's total.
func (s *Service) allocateItems(ctx context.Context, tx pgx.Tx, orderID string, items []ItemInput, note string) error {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ProductID
	}
	exists, err := inventory.LockProducts(ctx, tx, ids)
	if err != nil {
		return err
	}
	return s.insertItemsAndAllocate(ctx, tx, orderID, items, exists, note)
}

func (s *Service) insertItemsAndAllocate(ctx context.Context, tx pgx.Tx, orderID string, items []ItemInput, exists map[int64]bool, note string) error {
	var v apperr.Validation
	for i, it := range items {
		if !exists[it.ProductID] {
			v.Add(fmt.Sprintf("items[%d].product_id", i), fmt.Sprintf("product %d does not exist", it.ProductID))
		}
	}
	if err := v.Err(); err != nil {
		return err
	}

	reqs := make([]inventory.Request, len(items))
	var total Qty
	for i, it := range items {
		reqs[i] = inventory.Request{ProductID: it.ProductID, Quantity: it.Quantity}
		total += it.Quantity
		if _, err := tx.Exec(ctx,
			`INSERT INTO order_items (order_id, product_id, quantity) VALUES ($1, $2, $3)`,
			orderID, it.ProductID, it.Quantity); err != nil {
			return fmt.Errorf("insert order item: %w", err)
		}
	}
	if _, err := inventory.AllocateFEFO(ctx, tx, orderID, reqs, note); err != nil {
		return err
	}
	_, err := tx.Exec(ctx,
		`UPDATE orders SET total_quantity = $2, updated_at = now() WHERE id = $1`, orderID, total)
	if err != nil {
		return fmt.Errorf("update order total: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Update and delete
// ---------------------------------------------------------------------------

type lockedOrder struct {
	status    string
	expiresAt time.Time
}

// lockOrder locks one order row (always the first lock an edit takes).
func lockOrder(ctx context.Context, tx pgx.Tx, id string) (lockedOrder, error) {
	var o lockedOrder
	err := tx.QueryRow(ctx,
		`SELECT status, expires_at FROM orders WHERE id = $1 FOR UPDATE`, id).Scan(&o.status, &o.expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return o, apperr.ErrNotFound
	}
	if err != nil {
		return o, fmt.Errorf("lock order: %w", err)
	}
	return o, nil
}

// Update changes an active order's company name and/or items. Changing items
// returns all currently held stock ('+return' rows) and allocates the new
// quantities FEFO ('-sale' rows), in one transaction; if the new quantities
// are not available, nothing changes and a 409 is returned. The hold period
// (expires_at) is not extended.
func (s *Service) Update(ctx context.Context, id string, in UpdateInput) (Order, error) {
	if err := ValidateID(id); err != nil {
		return Order{}, err
	}
	if err := in.validate(); err != nil {
		return Order{}, err
	}

	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o, err := lockOrder(ctx, tx, id)
		if err != nil {
			return err
		}
		if o.status != StatusActive || !o.expiresAt.After(time.Now()) {
			status := o.status
			if status == StatusActive {
				status = StatusExpired
			}
			return &apperr.Conflict{Message: fmt.Sprintf("order is %s and can no longer be edited", status)}
		}

		if in.CompanyName != nil {
			if _, err := tx.Exec(ctx,
				`UPDATE orders SET company_name = $2, updated_at = now() WHERE id = $1`,
				id, *in.CompanyName); err != nil {
				return fmt.Errorf("update company name: %w", err)
			}
		}
		if in.Items == nil {
			return nil
		}

		oldIDs, err := inventory.OrderProductIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		newIDs := make([]int64, 0, len(*in.Items))
		for _, it := range *in.Items {
			newIDs = append(newIDs, it.ProductID)
		}
		exists, err := inventory.LockProducts(ctx, tx, slices.Concat(oldIDs, newIDs))
		if err != nil {
			return err
		}

		if err := inventory.ReleaseOrder(ctx, tx, id, "order edited"); err != nil {
			return err
		}
		if _, err := inventory.SpoilExpired(ctx, tx, oldIDs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM order_items WHERE order_id = $1`, id); err != nil {
			return fmt.Errorf("clear order items: %w", err)
		}
		return s.insertItemsAndAllocate(ctx, tx, id, *in.Items, exists, "order edited")
	})
	if err != nil {
		return Order{}, err
	}
	return s.Get(ctx, id)
}

// Delete marks an order 'deleted' and returns any stock it still holds to the
// batches it came from ('+return' rows; stock going back to a batch that has
// expired since is then written off as '-spoilage'). Deleting an order that is
// already deleted changes nothing and returns it.
func (s *Service) Delete(ctx context.Context, id string) (Order, error) {
	if err := ValidateID(id); err != nil {
		return Order{}, err
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		o, err := lockOrder(ctx, tx, id)
		if err != nil {
			return err
		}
		if o.status == StatusDeleted {
			return nil
		}
		if err := releaseAndSpoil(ctx, tx, id, "order deleted"); err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`UPDATE orders SET status = $2, updated_at = now() WHERE id = $1`, id, StatusDeleted)
		return err
	})
	if err != nil {
		return Order{}, err
	}
	return s.Get(ctx, id)
}

// releaseAndSpoil returns an (already locked) order's stock and writes off
// any of it that landed in an expired batch.
func releaseAndSpoil(ctx context.Context, tx pgx.Tx, orderID, note string) error {
	productIDs, err := inventory.OrderProductIDs(ctx, tx, orderID)
	if err != nil {
		return err
	}
	if _, err := inventory.LockProducts(ctx, tx, productIDs); err != nil {
		return err
	}
	if err := inventory.ReleaseOrder(ctx, tx, orderID, note); err != nil {
		return err
	}
	_, err = inventory.SpoilExpired(ctx, tx, productIDs)
	return err
}

// ---------------------------------------------------------------------------
// Reads
// ---------------------------------------------------------------------------

// Get returns one order by id.
func (s *Service) Get(ctx context.Context, id string) (Order, error) {
	if err := ValidateID(id); err != nil {
		return Order{}, err
	}
	return s.getBy(ctx, `o.id = $1`, id)
}

func (s *Service) getBy(ctx context.Context, where string, arg any) (Order, error) {
	list, err := s.query(ctx, where, 1, arg)
	if err != nil {
		return Order{}, err
	}
	if len(list) == 0 {
		return Order{}, apperr.ErrNotFound
	}
	return list[0], nil
}

// List returns orders with the given statuses, newest first.
func (s *Service) List(ctx context.Context, statuses []string, limit int) ([]Order, error) {
	if limit <= 0 {
		limit = 200
	}
	return s.query(ctx, `o.status = ANY($1)`, limit, statuses)
}

// query loads orders matching where (which uses $1 = arg) with their items
// and allocations, in three round trips regardless of the number of orders.
func (s *Service) query(ctx context.Context, where string, limit int, arg any) ([]Order, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT o.id::text, o.company_name, o.status, o.idempotency_key, o.total_quantity,
		       o.expires_at, o.created_at, o.updated_at
		FROM orders o
		WHERE `+where+`
		ORDER BY o.created_at DESC, o.id
		LIMIT $2`, arg, limit)
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Order, error) {
		o := Order{Items: []Item{}, Allocations: []AllocationView{}}
		err := r.Scan(&o.ID, &o.CompanyName, &o.Status, &o.IdempotencyKey, &o.TotalQuantity,
			&o.ExpiresAt, &o.CreatedAt, &o.UpdatedAt)
		return o, err
	})
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}
	if len(list) == 0 {
		return []Order{}, nil
	}

	ids := make([]string, len(list))
	index := make(map[string]*Order, len(list))
	for i := range list {
		ids[i] = list[i].ID
		index[list[i].ID] = &list[i]
	}

	rows, err = s.pool.Query(ctx, `
		SELECT i.order_id::text, i.product_id, p.name, p.unit, i.quantity
		FROM order_items i JOIN products p ON p.id = i.product_id
		WHERE i.order_id = ANY($1::uuid[])
		ORDER BY p.name`, ids)
	if err != nil {
		return nil, fmt.Errorf("list order items: %w", err)
	}
	var orderID string
	var it Item
	if _, err := pgx.ForEachRow(rows, []any{&orderID, &it.ProductID, &it.ProductName, &it.Unit, &it.Quantity}, func() error {
		index[orderID].Items = append(index[orderID].Items, it)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list order items: %w", err)
	}

	rows, err = s.pool.Query(ctx, `
		SELECT a.order_id::text, a.batch_id, b.product_id, a.quantity, to_char(b.expiry_date, 'YYYY-MM-DD')
		FROM order_allocations a JOIN batches b ON b.id = a.batch_id
		WHERE a.order_id = ANY($1::uuid[])
		ORDER BY b.product_id, b.expiry_date, b.id`, ids)
	if err != nil {
		return nil, fmt.Errorf("list allocations: %w", err)
	}
	var a AllocationView
	if _, err := pgx.ForEachRow(rows, []any{&orderID, &a.BatchID, &a.ProductID, &a.Quantity, &a.ExpiryDate}, func() error {
		index[orderID].Allocations = append(index[orderID].Allocations, a)
		return nil
	}); err != nil {
		return nil, fmt.Errorf("list allocations: %w", err)
	}
	return list, nil
}
