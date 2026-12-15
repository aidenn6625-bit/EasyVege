// Package testdb gives integration tests their own empty PostgreSQL database
// with the real migrations applied, inside the local easyvege-db container.
//
// It connects with DB_URL (from the environment or the repository's .env), or
// TEST_DB_URL if set, creates a fresh database named easyvege_test_<name>,
// applies backend/migrations/*.up.sql in order, and drops it when the test
// finishes. The development database and its seed data are never touched.
//
// Tests are skipped when neither DB_URL nor TEST_DB_URL is set; if one is set
// but the server is unreachable they fail, so a stopped container is noticed.
package testdb

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/easyvege/backend/internal/config"
	"github.com/easyvege/backend/internal/db"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// New returns a pool connected to a freshly migrated database. name must be
// unique per test package (packages run in parallel) and a valid identifier.
func New(t testing.TB, name string) *pgxpool.Pool {
	t.Helper()
	if _, err := config.LoadDotEnv(); err != nil {
		t.Fatalf("load .env: %v", err)
	}
	url := os.Getenv("TEST_DB_URL")
	if url == "" {
		url = os.Getenv("DB_URL")
	}
	if url == "" {
		t.Skip("DB_URL / TEST_DB_URL not set: skipping database tests")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect to %s failed (is `docker compose up -d` running?): %v", redact(url), err)
	}
	defer admin.Close(ctx)

	dbName := pgx.Identifier{"easyvege_test_" + name}.Sanitize()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)"); err != nil {
		t.Fatalf("drop old test database: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+dbName); err != nil {
		t.Fatalf("create test database: %v", err)
	}

	// Same pool settings as production (db.PoolConfig), so a TEST_DB_URL that
	// points at a transaction pooler exercises the simple-protocol path.
	cfg, err := db.PoolConfig(url)
	if err != nil {
		t.Fatalf("parse db url: %v", err)
	}
	cfg.ConnConfig.Database = "easyvege_test_" + name
	cfg.MaxConns = 40 // enough for the concurrency tests to really overlap
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect to test database: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if conn, err := pgx.Connect(ctx, url); err == nil {
			conn.Exec(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
			conn.Close(ctx)
		}
	})

	for _, file := range migrationFiles(t) {
		sql, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read migration: %v", err)
		}
		// No arguments, so pgx uses the simple protocol, which accepts a
		// multi-statement script with its own BEGIN/COMMIT.
		if _, err := pool.Exec(ctx, string(sql)); err != nil {
			t.Fatalf("apply %s: %v", filepath.Base(file), err)
		}
	}
	return pool
}

// migrationFiles finds backend/migrations/*.up.sql relative to this source file.
func migrationFiles(t testing.TB) []string {
	t.Helper()
	_, self, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(self), "..", "..", "migrations")
	files, err := filepath.Glob(filepath.Join(dir, "*.up.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations found in %s", dir)
	}
	sort.Strings(files)
	return files
}

// redact hides the password in a connection URL for error messages.
func redact(url string) string {
	cfg, err := pgx.ParseConfig(url)
	if err != nil {
		return "DB_URL"
	}
	return cfg.User + "@" + cfg.Host + "/" + cfg.Database
}
