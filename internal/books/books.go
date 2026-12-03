// Package books maps records (Audible products, library folders, ABS items)
// onto books, using the identity keys from internal/work plus ASIN/ISBN.
// Whenever a record proves two books are one, they are merged.
package books

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/work"
)

// Record is one source's view of a book.
type Record struct {
	Item        work.Item
	ASIN, ISBN  string
	CoverURL    string
	DurationSec int
}

type Book struct {
	ID          int64  `json:"id"`
	Title       string `json:"title"`
	Author      string `json:"author"`
	Series      string `json:"series,omitempty"`
	SeriesSeq   string `json:"seriesSeq,omitempty"`
	Edition     string `json:"edition,omitempty"`
	ASIN        string `json:"asin,omitempty"`
	CoverURL    string `json:"coverUrl,omitempty"`
	DurationSec int    `json:"durationSec,omitempty"`
}

type Store struct{ DB *store.DB }

// identifiers returns the identity keys and edition ids of a record.
func identifiers(r Record) (keys, editions []string) {
	keys = work.Keys(r.Item)
	if a := normASIN(r.ASIN); a != "" {
		editions = append(editions, a)
	}
	if i := normISBN(r.ISBN); i != "" {
		editions = append(editions, i)
	}
	slices.Sort(editions)
	return keys, slices.Compact(editions)
}

// Lookup finds the book a record belongs to without creating anything.
func (s *Store) Lookup(ctx context.Context, r Record) (int64, bool, error) {
	keys, eds := identifiers(r)
	ids, err := findBooks(ctx, s.DB, keys, eds)
	if err != nil || len(ids) == 0 {
		return 0, false, err
	}
	return ids[0], true, nil
}

// LookupMany is Lookup for a batch (search results), in two queries;
// 0 means not found.
func (s *Store) LookupMany(ctx context.Context, rs []Record) ([]int64, error) {
	idents := make([][2][]string, len(rs))
	var allKeys, allEds []string
	for i, r := range rs {
		k, e := identifiers(r)
		idents[i] = [2][]string{k, e}
		allKeys, allEds = append(allKeys, k...), append(allEds, e...)
	}
	byKey, err := lookupMap(ctx, s.DB, "SELECT key, book_id FROM book_keys WHERE key", allKeys)
	if err != nil {
		return nil, err
	}
	byEd, err := lookupMap(ctx, s.DB, "SELECT id, book_id FROM editions WHERE id", allEds)
	if err != nil {
		return nil, err
	}
	out := make([]int64, len(rs))
	for i, id := range idents {
		var hits []int64
		for _, k := range id[0] {
			if b, ok := byKey[k]; ok {
				hits = append(hits, b)
			}
		}
		for _, e := range id[1] {
			if b, ok := byEd[e]; ok {
				hits = append(hits, b)
			}
		}
		if len(hits) > 0 {
			out[i] = slices.Min(hits) // the oldest, as Lookup picks
		}
	}
	return out, nil
}

func lookupMap(ctx context.Context, q querier, sqlText string, vals []string) (map[string]int64, error) {
	out := map[string]int64{}
	if len(vals) == 0 {
		return out, nil
	}
	in, args := store.In(vals)
	rows, err := q.Query(ctx, sqlText+" IN ("+in+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var id int64
		if err := rows.Scan(&k, &id); err != nil {
			return nil, err
		}
		out[k] = id
	}
	return out, rows.Err()
}

// Resolve returns the record's book, creating it if new. If the record's
// keys point at more than one existing book, those books are merged into the
// oldest one first.
func (s *Store) Resolve(ctx context.Context, r Record) (int64, error) {
	keys, eds := identifiers(r)
	if len(keys) == 0 && len(eds) == 0 {
		return 0, errors.New("record has no author/title and no ASIN/ISBN")
	}
	var id int64
	err := s.DB.InTx(ctx, store.LockBookResolve, func(tx *store.Tx) error {
		ids, err := findBooks(ctx, tx, keys, eds)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			id, err = insertBook(ctx, tx, r)
			if err != nil {
				return err
			}
		} else {
			// Several books are one (editions of it, say): keep the plain
			// edition's, so the book is named and shown as itself, not as
			// its full-cast production; else the oldest
			if id, err = plainFirst(ctx, tx, ids); err != nil {
				return err
			}
			for _, other := range ids {
				if other == id {
					continue
				}
				if err := merge(ctx, tx, other, id); err != nil {
					return err
				}
			}
			if err := fillGaps(ctx, tx, id, r); err != nil {
				return err
			}
		}
		for _, k := range keys {
			if _, err := tx.Exec(ctx, "INSERT INTO book_keys (key, book_id) VALUES (?, ?) ON CONFLICT (key) DO NOTHING", k, id); err != nil {
				return err
			}
		}
		for _, e := range eds {
			kind := "asin"
			if isISBN(e) {
				kind = "isbn"
			}
			if _, err := tx.Exec(ctx, "INSERT INTO editions (id, kind, book_id) VALUES (?, ?, ?) ON CONFLICT (id) DO NOTHING", e, kind, id); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

type querier interface {
	Query(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// findBooks returns the distinct books matching any key or edition, oldest first.
func findBooks(ctx context.Context, q querier, keys, eds []string) ([]int64, error) {
	var ids []int64
	collect := func(sqlText string, vals []string) error {
		if len(vals) == 0 {
			return nil
		}
		in, args := store.In(vals)
		rows, err := q.Query(ctx, sqlText+" IN ("+in+")", args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	}
	if err := collect("SELECT book_id FROM book_keys WHERE key", keys); err != nil {
		return nil, err
	}
	if err := collect("SELECT book_id FROM editions WHERE id", eds); err != nil {
		return nil, err
	}
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func insertBook(ctx context.Context, tx *store.Tx, r Record) (int64, error) {
	b := display(r)
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO books (title, author, series, series_seq, edition, asin, cover_url, duration_sec)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		b.Title, b.Author, b.Series, b.SeriesSeq, b.Edition, b.ASIN, b.CoverURL, b.DurationSec).Scan(&id)
	return id, err
}

// plainFirst picks the book to keep of several: the oldest plain edition,
// else the oldest.
func plainFirst(ctx context.Context, tx *store.Tx, ids []int64) (int64, error) {
	in, args := store.In(ids)
	var id int64
	err := tx.QueryRow(ctx, "SELECT id FROM books WHERE id IN ("+in+") AND edition = '' ORDER BY id LIMIT 1", args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return ids[0], nil
	}
	return id, err
}

// fillGaps sets display fields the book doesn't have yet. A book known only
// by a production of it (full-cast, abridged) takes a plain edition's title,
// series and cover once one comes along.
func fillGaps(ctx context.Context, tx *store.Tx, id int64, r Record) error {
	b := display(r)
	if b.Edition == "" {
		if _, err := tx.Exec(ctx, `UPDATE books SET title = ?, edition = '', series = ?, series_seq = ?,
			asin = CASE WHEN ? <> '' THEN ? ELSE asin END, cover_url = CASE WHEN ? <> '' THEN ? ELSE cover_url END
			WHERE id = ? AND edition <> ''`, b.Title, b.Series, b.SeriesSeq, b.ASIN, b.ASIN, b.CoverURL, b.CoverURL, id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE books SET
		series = CASE WHEN series = '' THEN ? ELSE series END,
		series_seq = CASE WHEN series_seq = '' THEN ? ELSE series_seq END,
		asin = CASE WHEN asin = '' THEN ? ELSE asin END,
		cover_url = CASE WHEN cover_url = '' THEN ? ELSE cover_url END,
		duration_sec = CASE WHEN duration_sec = 0 THEN ? ELSE duration_sec END
		WHERE id = ?`, b.Series, b.SeriesSeq, b.ASIN, b.CoverURL, b.DurationSec, id)
	return err
}

// merge moves everything of book `from` onto book `into` and deletes `from`.
func merge(ctx context.Context, tx *store.Tx, from, into int64) error {
	for _, q := range []string{
		"UPDATE book_keys SET book_id = ? WHERE book_id = ?",
		"UPDATE editions SET book_id = ? WHERE book_id = ?",
		"UPDATE library_items SET book_id = ? WHERE book_id = ?",
	} {
		if _, err := tx.Exec(ctx, q, into, from); err != nil {
			return err
		}
	}
	// A starred copy stays starred, unless the kept book has one already
	if _, err := tx.Exec(ctx, `UPDATE books SET favorite_ref = f.favorite_ref, favorite_cover = f.favorite_cover
		FROM (SELECT favorite_ref, favorite_cover FROM books WHERE id = ?) f
		WHERE books.id = ? AND books.favorite_ref = '' AND f.favorite_ref <> ''`, from, into); err != nil {
		return err
	}
	for _, h := range mergeHooks {
		if err := h(ctx, tx, from, into); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, "DELETE FROM books WHERE id = ?", from)
	return err
}

// MergeHook moves another package's rows from book `from` to book `into`,
// inside the merge transaction.
type MergeHook func(ctx context.Context, tx *store.Tx, from, into int64) error

var mergeHooks []MergeHook

// OnMerge registers a hook (requests, blocklist, …). Call from init.
func OnMerge(h MergeHook) { mergeHooks = append(mergeHooks, h) }

func display(r Record) Book {
	b := Book{
		Title:       strings.TrimSpace(r.Item.Title),
		Edition:     work.Edition(r.Item),
		ASIN:        normASIN(r.ASIN),
		CoverURL:    r.CoverURL,
		DurationSec: r.DurationSec,
	}
	if len(r.Item.Authors) > 0 {
		b.Author = strings.TrimSpace(r.Item.Authors[0])
	}
	if s, ok := work.MainSeries(r.Item.Title, r.Item.Series); ok {
		b.Series, b.SeriesSeq = s.Name, s.Sequence
	}
	if b.Title == "" {
		b.Title = "Unknown title"
	}
	return b
}

// normASIN uppercases a 10-character ASIN, or returns "" if it isn't one.
// For books Amazon uses the ISBN-10 as the ASIN, so Audible ASINs can be
// all digits ("1473591155"): any 10-character id is one edition id.
func normASIN(s string) string {
	s = strings.ToUpper(strings.TrimSpace(s))
	if len(s) == 10 && isAlnum(s) {
		return s
	}
	return ""
}

// normISBN keeps digits (and a final X) of an ISBN-10/13, or returns "".
func normISBN(s string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(s) {
		if (r >= '0' && r <= '9') || r == 'X' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if isISBN(out) {
		return out
	}
	return ""
}

func isISBN(s string) bool {
	if len(s) != 10 && len(s) != 13 {
		return false
	}
	for i, r := range s {
		if !(r >= '0' && r <= '9') && !(r == 'X' && i == len(s)-1) {
			return false
		}
	}
	return true
}

func isAlnum(s string) bool {
	for _, r := range s {
		if !(r >= '0' && r <= '9') && !(r >= 'A' && r <= 'Z') {
			return false
		}
	}
	return true
}

// IDFromToken classifies a folder-name token. Only real id shapes count, so
// a 10-letter word ending a folder name ("Adventures") is never an ASIN:
// "B0" + 8 characters, or an ISBN-10 shape (which for books is the ASIN),
// or a 13-digit ISBN.
func IDFromToken(tok string) (asin, isbn string) {
	tok = strings.ToUpper(strings.TrimSpace(tok))
	if reASINToken.MatchString(tok) {
		return tok, ""
	}
	if len(tok) == 13 && isDigits(tok) {
		return "", tok
	}
	return "", ""
}

var reASINToken = regexp.MustCompile(`^(B0[0-9A-Z]{8}|[0-9]{9}[0-9X])$`)

func isDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
