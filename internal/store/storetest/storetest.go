// Package storetest opens test databases: always a fresh in-memory SQLite,
// plus a Postgres database when LLIBRO_TEST_PG_HOST is set (scripts/test.sh
// starts a throwaway postgres:18 container for it). Each Postgres run gets
// its own empty database, so tests never see each other's rows.
package storetest

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jbuxxy/llibro/internal/config"
	"github.com/jbuxxy/llibro/internal/store"
)

var seq atomic.Int64

// DBs returns {"sqlite": …, "postgres": …(if configured)}.
func DBs(t *testing.T) map[string]*store.DB {
	t.Helper()
	ctx := context.Background()
	out := map[string]*store.DB{}

	lite, err := store.OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lite.Close() })
	out["sqlite"] = lite

	host := os.Getenv("LLIBRO_TEST_PG_HOST")
	if host == "" {
		return out
	}
	name := fmt.Sprintf("t_%d_%d", time.Now().UnixNano()%1e9, seq.Add(1))
	admin, err := sql.Open("pgx", "postgres://postgres:test@"+host+":5432/llibro_test?sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	if _, err := admin.ExecContext(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	pg, err := store.Open(ctx, config.Config{DB: config.DB{
		Host: host, Port: 5432, User: "postgres", Pass: "test", Name: name, SSLMode: "disable",
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pg.Close() })
	out["postgres"] = pg
	return out
}
