package store

import (
	"context"
	"os"
	"testing"

	"github.com/jbuxxy/llibro/internal/config"
)

// testDBs returns in-memory SQLite, plus Postgres when LLIBRO_TEST_PG_HOST is
// set (scripts/test.sh starts a throwaway postgres:18 container for it).
// Other packages use storetest.DBs, which gives each test its own database.
func testDBs(t *testing.T) map[string]*DB {
	t.Helper()
	ctx := context.Background()
	out := map[string]*DB{}
	lite, err := OpenMemory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lite.Close() })
	out["sqlite"] = lite

	if host := os.Getenv("LLIBRO_TEST_PG_HOST"); host != "" {
		pg, err := Open(ctx, config.Config{DB: config.DB{
			Host: host, Port: 5432, User: "postgres", Pass: "test", Name: "llibro_test", SSLMode: "disable",
		}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pg.Close() })
		out["postgres"] = pg
	}
	return out
}

func TestMigrateIsIdempotentAndSettingsWork(t *testing.T) {
	ctx := context.Background()
	for name, db := range testDBs(t) {
		t.Run(name, func(t *testing.T) {
			if err := db.migrate(ctx); err != nil {
				t.Fatalf("second migrate: %v", err)
			}
			if _, err := db.Exec(ctx, "DELETE FROM settings WHERE key = ?", "t"); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, "INSERT INTO settings (key, value) VALUES (?, ?)", "t", `{"a":1}`); err != nil {
				t.Fatal(err)
			}
			var v string
			if err := db.QueryRow(ctx, "SELECT value FROM settings WHERE key = ?", "t").Scan(&v); err != nil {
				t.Fatal(err)
			}
			if v != `{"a":1}` {
				t.Fatalf("got %q", v)
			}
			var n int
			if err := db.QueryRow(ctx, "SELECT count(*) FROM schema_migrations").Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n < 1 {
				t.Fatal("no migrations recorded")
			}
		})
	}
}

func TestRebind(t *testing.T) {
	pg := &DB{Dialect: Postgres}
	if got := pg.Rebind("a = ? AND b = ?"); got != "a = $1 AND b = $2" {
		t.Fatalf("postgres: %q", got)
	}
	lite := &DB{Dialect: SQLite}
	if got := lite.Rebind("a = ?"); got != "a = ?" {
		t.Fatalf("sqlite: %q", got)
	}
}
