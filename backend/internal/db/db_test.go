package db

import (
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestPoolConfigQueryExecMode(t *testing.T) {
	cases := []struct {
		name string
		url  string
		want pgx.QueryExecMode
	}{
		{"direct connection keeps prepared statements",
			"postgres://u:p@localhost:5432/db?sslmode=disable", pgx.QueryExecModeCacheStatement},
		{"Supabase session pooler (5432) keeps prepared statements",
			"postgres://postgres.ref:p@aws-0-ap-southeast-1.pooler.supabase.com:5432/postgres?sslmode=require", pgx.QueryExecModeCacheStatement},
		{"Supabase transaction pooler (6543) switches to simple protocol",
			"postgres://postgres.ref:p@aws-0-ap-southeast-1.pooler.supabase.com:6543/postgres?sslmode=require", pgx.QueryExecModeSimpleProtocol},
		{"explicit mode in the URL wins on 6543",
			"postgres://u:p@pooler:6543/db?default_query_exec_mode=exec", pgx.QueryExecModeExec},
		{"explicit simple protocol on another port",
			"postgres://u:p@pgbouncer:6432/db?default_query_exec_mode=simple_protocol", pgx.QueryExecModeSimpleProtocol},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg, err := PoolConfig(c.url)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.ConnConfig.DefaultQueryExecMode; got != c.want {
				t.Errorf("mode = %v, want %v", got, c.want)
			}
			if c.want == pgx.QueryExecModeSimpleProtocol && cfg.ConnConfig.StatementCacheCapacity != 0 {
				t.Error("statement cache should be disabled with the simple protocol")
			}
		})
	}
}
