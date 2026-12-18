// Package api is the HTTP layer: routing, middleware, request decoding and
// response encoding. Business rules live in the inventory and orders packages.
//
// Routes (Go 1.22+ net/http patterns):
//
//	GET    /health                   database ping
//	GET    /api/products             products with available stock and FEFO batch breakdown
//	POST   /api/batches              restock (adds a batch, '+restock' ledger row)
//	GET    /api/ledger               stock ledger, newest first (?product_id=&order_id=&limit=)
//	POST   /api/orders               customer order (idempotent, FEFO, Telegram alert after commit)
//	GET    /api/orders               orders (?status=active,expired,deleted|all; default active,expired)
//	POST   /api/admin/orders         manual order (same logic, no notification)
//	PUT    /api/admin/orders/{id}    edit company_name and/or items
//	DELETE /api/admin/orders/{id}    soft-delete, returning stock
//	POST   /api/admin/run-expiry     run the expiry sweep now
//	GET    /api/demo                 demo mode status for the banner ({"enabled":false} when off)
//	POST   /api/admin/demo/reset     reset the demo data now (404 unless DEMO_MODE is on)
package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/easyvege/backend/internal/apperr"
	"github.com/easyvege/backend/internal/demo"
	"github.com/easyvege/backend/internal/inventory"
	"github.com/easyvege/backend/internal/orders"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Notifier is told about each newly created customer order, after its
// transaction has committed. It must not block.
type Notifier interface {
	OrderPlaced(orders.Order)
}

type Server struct {
	pool      *pgxpool.Pool
	inventory *inventory.Store
	orders    *orders.Service
	notifier  Notifier
	demo      *demo.Resetter // nil unless DEMO_MODE is on
	log       *slog.Logger
}

// Option configures optional parts of the handler.
type Option func(*Server)

// WithDemo enables the demo endpoints. A nil resetter leaves demo mode off.
func WithDemo(r *demo.Resetter) Option {
	return func(s *Server) { s.demo = r }
}

// NewHandler builds the full HTTP handler. notifier may be nil.
func NewHandler(pool *pgxpool.Pool, notifier Notifier, allowedOrigins []string, log *slog.Logger, opts ...Option) http.Handler {
	s := &Server{
		pool:      pool,
		inventory: inventory.NewStore(pool),
		orders:    orders.NewService(pool),
		notifier:  notifier,
		log:       log,
	}
	for _, opt := range opts {
		opt(s)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /api/products", s.listProducts)
	mux.HandleFunc("POST /api/batches", s.restock)
	mux.HandleFunc("GET /api/ledger", s.listLedger)
	mux.HandleFunc("POST /api/orders", s.createCustomerOrder)
	mux.HandleFunc("GET /api/orders", s.listOrders)
	mux.HandleFunc("POST /api/admin/orders", s.createAdminOrder)
	mux.HandleFunc("PUT /api/admin/orders/{id}", s.updateOrder)
	mux.HandleFunc("DELETE /api/admin/orders/{id}", s.deleteOrder)
	mux.HandleFunc("POST /api/admin/run-expiry", s.runExpiry)
	mux.HandleFunc("GET /api/demo", s.demoStatus)
	mux.HandleFunc("POST /api/admin/demo/reset", s.demoReset)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, errorBody{Error: "no such endpoint: " + r.Method + " " + r.URL.Path})
	})

	return logRequests(log, cors(allowedOrigins, mux))
}

// sweep runs the expiry sweep before a read or stock change so responses
// never count expired stock or stale order holds. A failure is logged but does
// not fail the request: the background ticker will retry, and the FEFO query
// itself never allocates from expired batches.
func (s *Server) sweep(ctx context.Context) {
	if _, err := s.orders.RunExpirySweep(ctx); err != nil && ctx.Err() == nil {
		s.log.Error("expiry sweep before request failed", "err", err)
	}
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		s.log.Error("health check: database ping failed", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "db": "disconnected"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "db": "connected"})
}

func (s *Server) listProducts(w http.ResponseWriter, r *http.Request) {
	s.sweep(r.Context())
	products, err := s.inventory.ListProducts(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, products)
}

func (s *Server) restock(w http.ResponseWriter, r *http.Request) {
	var in inventory.RestockInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	batch, err := s.inventory.Restock(r.Context(), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, batch)
}

func (s *Server) listLedger(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var v apperr.Validation
	f := inventory.LedgerFilter{
		ProductID: positiveIntParam(&v, q.Get("product_id"), "product_id", 0, 1<<62),
		Limit:     int(positiveIntParam(&v, q.Get("limit"), "limit", 200, 1000)),
		OrderID:   q.Get("order_id"),
	}
	if f.OrderID != "" {
		if err := orders.ValidateID(f.OrderID); err != nil {
			v.Add("order_id", "must be an order UUID")
		}
	}
	if err := v.Err(); err != nil {
		writeError(w, r, err)
		return
	}
	s.sweep(r.Context())
	entries, err := s.inventory.ListLedger(r.Context(), f)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, entries)
}

// createCustomerOrder is POST /api/orders. 201 for a new order, 200 when the
// idempotency key was already used (same order returned, no stock deducted).
func (s *Server) createCustomerOrder(w http.ResponseWriter, r *http.Request) {
	s.createOrder(w, r, "customer order", true)
}

// createAdminOrder is POST /api/admin/orders: same rules, but the admin is
// the one creating it, so no notification is sent.
func (s *Server) createAdminOrder(w http.ResponseWriter, r *http.Request) {
	s.createOrder(w, r, "admin order", false)
}

func (s *Server) createOrder(w http.ResponseWriter, r *http.Request, note string, notify bool) {
	var in orders.CreateInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	s.sweep(r.Context()) // release expired holds first so their stock is available
	order, created, err := s.orders.Create(r.Context(), in, note)
	if err != nil {
		writeError(w, r, err)
		return
	}
	if !created {
		writeJSON(w, http.StatusOK, order)
		return
	}
	// Create has returned, so the transaction is committed. Notify without
	// waiting: OrderPlaced runs the HTTP call in the background.
	if notify && s.notifier != nil {
		s.notifier.OrderPlaced(order)
	}
	writeJSON(w, http.StatusCreated, order)
}

func (s *Server) listOrders(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var v apperr.Validation
	statuses := []string{orders.StatusActive, orders.StatusExpired}
	if raw := strings.TrimSpace(q.Get("status")); raw == "all" {
		statuses = []string{orders.StatusActive, orders.StatusExpired, orders.StatusDeleted}
	} else if raw != "" {
		statuses = nil
		for _, st := range strings.Split(raw, ",") {
			switch st = strings.TrimSpace(st); st {
			case orders.StatusActive, orders.StatusExpired, orders.StatusDeleted:
				statuses = append(statuses, st)
			default:
				v.Add("status", "must be a comma-separated list of active, expired, deleted, or all")
			}
		}
	}
	limit := int(positiveIntParam(&v, q.Get("limit"), "limit", 200, 1000))
	if err := v.Err(); err != nil {
		writeError(w, r, err)
		return
	}
	s.sweep(r.Context())
	list, err := s.orders.List(r.Context(), statuses, limit)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) updateOrder(w http.ResponseWriter, r *http.Request) {
	var in orders.UpdateInput
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, r, err)
		return
	}
	s.sweep(r.Context())
	order, err := s.orders.Update(r.Context(), r.PathValue("id"), in)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (s *Server) deleteOrder(w http.ResponseWriter, r *http.Request) {
	s.sweep(r.Context())
	order, err := s.orders.Delete(r.Context(), r.PathValue("id"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, order)
}

func (s *Server) runExpiry(w http.ResponseWriter, r *http.Request) {
	res, err := s.orders.RunExpirySweep(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// positiveIntParam parses an optional positive integer query parameter.
func positiveIntParam(v *apperr.Validation, raw, name string, def, max int64) int64 {
	if raw == "" {
		return def
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 || n > max {
		v.Add(name, "must be a positive integer up to "+strconv.FormatInt(max, 10))
		return def
	}
	return n
}

func (s *Server) demoStatus(w http.ResponseWriter, r *http.Request) {
	if s.demo == nil {
		writeJSON(w, http.StatusOK, demo.Status{Enabled: false})
		return
	}
	st, err := s.demo.Status(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) demoReset(w http.ResponseWriter, r *http.Request) {
	if s.demo == nil {
		writeJSON(w, http.StatusNotFound, errorBody{Error: "demo mode is off"})
		return
	}
	err := s.demo.ResetNow(r.Context())
	if errors.Is(err, demo.ErrTooSoon) {
		writeJSON(w, http.StatusTooManyRequests, errorBody{Error: err.Error()})
		return
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	s.log.Info("demo data reset", "when", "requested")
	s.demoStatus(w, r)
}
