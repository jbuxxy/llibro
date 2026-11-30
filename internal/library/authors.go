package library

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/store"
)

// AuthorKey is how author names are matched (case and spacing ignored).
func AuthorKey(name string) string { return strings.Join(strings.Fields(strings.ToLower(name)), " ") }

// RefreshAuthors looks up photos for the authors of books in the library or
// requested: new authors now, authors without a photo again after 30 days.
func RefreshAuthors(ctx context.Context, db *store.DB, find func(ctx context.Context, name string) (asin, image string, err error), pause time.Duration, log *slog.Logger) {
	rows, err := db.Query(ctx, `SELECT DISTINCT b.author FROM books b
		WHERE b.author <> '' AND (EXISTS (SELECT 1 FROM library_items li WHERE li.book_id = b.id AND li.audio_files > 0)
			OR EXISTS (SELECT 1 FROM requests r WHERE r.book_id = b.id AND r.status NOT IN ('cancelled', 'denied')))`)
	if err != nil {
		log.Warn("authors", "err", err)
		return
	}
	var names []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			names = append(names, n)
		}
	}
	rows.Close()
	stale := time.Now().Add(-30 * 24 * time.Hour).Unix()
	n := 0
	for _, name := range names {
		key := AuthorKey(name)
		var checked int64
		var image string
		if db.QueryRow(ctx, "SELECT checked_at, image_url FROM authors WHERE key = ?", key).Scan(&checked, &image) == nil && (image != "" || checked > stale) {
			continue
		}
		if n > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(pause):
			}
		}
		n++
		asin, img, err := find(ctx, name)
		if err != nil {
			log.Warn("author photo", "author", name, "err", err)
			return // Audnexus unreachable: next run
		}
		if _, err := db.Exec(ctx, `INSERT INTO authors (key, name, asin, image_url, checked_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (key) DO UPDATE SET name = excluded.name, asin = excluded.asin, image_url = excluded.image_url, checked_at = excluded.checked_at`,
			key, name, asin, img, time.Now().Unix()); err != nil {
			log.Warn("authors", "err", err)
			return
		}
	}
	if n > 0 {
		log.Info("author photos checked", "authors", n)
	}
}

// AuthorImages maps author keys to photo URLs.
func AuthorImages(ctx context.Context, db *store.DB) (map[string]string, error) {
	rows, err := db.Query(ctx, "SELECT key, image_url FROM authors WHERE image_url <> ''")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, u string
		if err := rows.Scan(&k, &u); err != nil {
			return nil, err
		}
		out[k] = u
	}
	return out, rows.Err()
}
