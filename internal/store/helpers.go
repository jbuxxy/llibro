package store

import "strings"

// Advisory lock ids (Postgres), one place so two locks can't share an id.
const (
	LockMigrate     int64 = 7262011
	LockBookResolve int64 = 7262012
	LockUsers       int64 = 7262013
)

// In returns "?,?,…" for vals and the values as query args, for
// "col IN (" + sql + ")". Callers must not pass an empty slice.
func In[T any](vals []T) (sql string, args []any) {
	args = make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	return strings.TrimSuffix(strings.Repeat("?,", len(vals)), ","), args
}

// Bool stores a bool as 0/1 (both dialects use INTEGER flags).
func Bool(b bool) int {
	if b {
		return 1
	}
	return 0
}

// NowText is an SQL expression for the current UTC time as RFC 3339 text,
// for the TEXT timestamp columns.
func (d *DB) NowText() string {
	if d.Dialect == Postgres {
		return `to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"')`
	}
	return `strftime('%Y-%m-%dT%H:%M:%SZ','now')`
}
