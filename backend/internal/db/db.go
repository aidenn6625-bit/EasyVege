// Package db holds the PostgreSQL connection pool and small pgx helpers.
package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TransactionPoolerPort is the port of Supabase's transaction-mode pooler
// (Supavisor / PgBouncer). Session mode and direct connections use 5432.
const TransactionPoolerPort = 6543

// Connect opens a connection pool configured by PoolConfig and verifies it with a ping.
func Connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	cfg, err := PoolConfig(url)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// PoolConfig parses DB_URL into a pool config that works both with a direct
// PostgreSQL connection and behind a transaction-mode connection pooler.
//
// Why: pgx's default mode (QueryExecModeCacheStatement) creates named prepared
// statements and reuses them on the same connection. A transaction pooler hands
// each transaction a different server connection, so a statement prepared on one
// is missing (or already exists) on the next, failing with errors like
// `prepared statement "stmtcache_..." does not exist`. When DB_URL points at the
// transaction pooler port (6543), we therefore switch to the simple protocol:
// arguments are sent inline with each query and nothing is prepared.
//
// An explicit `default_query_exec_mode=...` in DB_URL always wins, e.g.
// `...?default_query_exec_mode=simple_protocol` for a pooler on another port.
func PoolConfig(url string) (*pgxpool.Config, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse DB_URL: %w", err)
	}
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second

	if !strings.Contains(url, "default_query_exec_mode") && cfg.ConnConfig.Port == TransactionPoolerPort {
		cfg.ConnConfig.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	}
	if cfg.ConnConfig.DefaultQueryExecMode == pgx.QueryExecModeSimpleProtocol {
		cfg.ConnConfig.StatementCacheCapacity = 0
		cfg.ConnConfig.DescriptionCacheCapacity = 0
	}

	cfg.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		for _, t := range defaultTypes() {
			conn.TypeMap().RegisterDefaultPgType(t.value, t.pgType)
		}
		return nil
	}
	return cfg, nil
}

// ---------------------------------------------------------------------------
// Default PostgreSQL types for custom Go types
// ---------------------------------------------------------------------------
//
// With prepared statements the server tells pgx each parameter's type. In the
// simple protocol pgx must infer it from the Go type, and a custom type such as
// inventory.Qty (an int64 counting thousandths) would be sent as an integer:
// 2.5 kg would arrive as 2500. Packages register such types here (from init),
// and every new connection maps them to the right PostgreSQL type.

type defaultType struct {
	value  any
	pgType string
}

var (
	typesMu sync.Mutex
	types   []defaultType
)

// RegisterDefaultType maps a Go type (given as an example value) to a
// PostgreSQL type name, e.g. RegisterDefaultType(Qty(0), "numeric").
func RegisterDefaultType(value any, pgType string) {
	typesMu.Lock()
	defer typesMu.Unlock()
	types = append(types, defaultType{value, pgType})
}

func defaultTypes() []defaultType {
	typesMu.Lock()
	defer typesMu.Unlock()
	return append([]defaultType(nil), types...)
}

// ---------------------------------------------------------------------------
// Errors
// ---------------------------------------------------------------------------

// PostgreSQL error codes the application reacts to.
const (
	CodeUniqueViolation = "23505"
	CodeCheckViolation  = "23514"
)

// IsCode reports whether err is a PostgreSQL error with the given SQLSTATE code.
func IsCode(err error, code string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == code
}
