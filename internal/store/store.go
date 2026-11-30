// Package store opens llibro's database: SQLite by default, Postgres when one
// is configured. Both sit behind database/sql; queries are written with ?
// placeholders and rebound for Postgres, and stick to SQL both dialects share.
package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/jbuxxy/llibro/internal/config"
	_ "modernc.org/sqlite"
)

type Dialect string

const (
	SQLite   Dialect = "sqlite"
	Postgres Dialect = "postgres"
)

type DB struct {
	*sql.DB
	Dialect Dialect
}

// Open connects and runs pending migrations.
func Open(ctx context.Context, cfg config.Config) (*DB, error) {
	var db *DB
	if cfg.DB.Postgres() {
		u := url.URL{
			Scheme:   "postgres",
			User:     url.UserPassword(cfg.DB.User, cfg.DB.Pass),
			Host:     cfg.DB.Host + ":" + strconv.Itoa(cfg.DB.Port),
			Path:     "/" + cfg.DB.Name,
			RawQuery: "sslmode=" + url.QueryEscape(cfg.DB.SSLMode) + "&application_name=llibro",
		}
		d, err := sql.Open("pgx", u.String())
		if err != nil {
			return nil, err
		}
		d.SetMaxOpenConns(8)
		d.SetMaxIdleConns(2)
		d.SetConnMaxIdleTime(5 * time.Minute)
		db = &DB{DB: d, Dialect: Postgres}
	} else {
		if err := os.MkdirAll(cfg.ConfigDir, 0o750); err != nil {
			return nil, err
		}
		d, err := sql.Open("sqlite", sqliteDSN(filepath.Join(cfg.ConfigDir, "llibro.db")))
		if err != nil {
			return nil, err
		}
		// One connection: SQLite has a single writer anyway, and this keeps
		// the page cache (and RAM) to one connection's worth.
		d.SetMaxOpenConns(1)
		db = &DB{DB: d, Dialect: SQLite}
	}

	pctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if err := db.PingContext(pctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("connect %s: %w", db.Dialect, err)
	}
	if err := db.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	return db, nil
}

// OpenMemory opens a private in-memory SQLite database (tests).
func OpenMemory(ctx context.Context) (*DB, error) {
	d, err := sql.Open("sqlite", sqliteDSN(":memory:"))
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(1)
	db := &DB{DB: d, Dialect: SQLite}
	if err := db.migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func sqliteDSN(path string) string {
	return "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)" +
		"&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-4000)"
}

// Rebind turns ? placeholders into $1, $2, … for Postgres. Queries must not
// contain a literal ? (none of llibro's do).
func (d *DB) Rebind(q string) string {
	if d.Dialect != Postgres || !strings.Contains(q, "?") {
		return q
	}
	var b strings.Builder
	n := 0
	for _, r := range q {
		if r == '?' {
			n++
			b.WriteByte('$')
			b.WriteString(strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Tx is a transaction with the same ?-placeholder helpers as DB.
type Tx struct {
	*sql.Tx
	db *DB
}

func (t *Tx) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return t.Tx.ExecContext(ctx, t.db.Rebind(q), args...)
}

func (t *Tx) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return t.Tx.QueryContext(ctx, t.db.Rebind(q), args...)
}

func (t *Tx) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return t.Tx.QueryRowContext(ctx, t.db.Rebind(q), args...)
}

// InTx runs fn in a transaction, committing if it returns nil. lockKey > 0
// also takes a Postgres transaction-level advisory lock, so two llibro
// processes can't interleave the same critical section (SQLite already has a
// single writer).
func (d *DB) InTx(ctx context.Context, lockKey int64, fn func(*Tx) error) error {
	sqlTx, err := d.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	tx := &Tx{Tx: sqlTx, db: d}
	if lockKey > 0 && d.Dialect == Postgres {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(?)", lockKey); err != nil {
			sqlTx.Rollback()
			return err
		}
	}
	if err := fn(tx); err != nil {
		sqlTx.Rollback()
		return err
	}
	return sqlTx.Commit()
}

func (d *DB) Exec(ctx context.Context, q string, args ...any) (sql.Result, error) {
	return d.DB.ExecContext(ctx, d.Rebind(q), args...)
}

func (d *DB) Query(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return d.DB.QueryContext(ctx, d.Rebind(q), args...)
}

func (d *DB) QueryRow(ctx context.Context, q string, args ...any) *sql.Row {
	return d.DB.QueryRowContext(ctx, d.Rebind(q), args...)
}
