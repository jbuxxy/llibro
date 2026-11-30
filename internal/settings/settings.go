// Package settings reads and writes admin settings: one JSON document per key
// in the settings table.
package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/jbuxxy/llibro/internal/store"
)

// Get decodes key into out. It reports false (and leaves out alone) when the
// key has never been set.
func Get(ctx context.Context, db *store.DB, key string, out any) (bool, error) {
	var raw string
	err := db.QueryRow(ctx, "SELECT value FROM settings WHERE key = ?", key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(raw), out)
}

func Set(ctx context.Context, db *store.DB, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = db.Exec(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = "+db.NowText(), key, string(b))
	return err
}
