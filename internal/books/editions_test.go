package books

import (
	"context"
	"testing"

	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

// A full-cast production is a version of the book: it lands on the plain
// book, and the book keeps the plain edition's name.
func TestFullCastIsAVersion(t *testing.T) {
	ctx := context.Background()
	hp := work.Series{Name: "Harry Potter", Sequence: "1"}
	fc := work.Series{Name: "Harry Potter (Full-Cast Editions)", Sequence: "1"}
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db}
			// The full-cast one first: the book is named for it until a plain edition comes along
			a, err := s.Resolve(ctx, rec("Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)", "J.K. Rowling", "B0FULLCAST", "", fc))
			if err != nil {
				t.Fatal(err)
			}
			b, err := s.Resolve(ctx, rec("Harry Potter and the Sorcerer's Stone, Book 1", "J.K. Rowling", "B017V4IM1G", "", hp))
			if err != nil || b != a {
				t.Fatalf("plain edition: book %d (full-cast %d), %v", b, a, err)
			}
			var title, edition, series string
			db.QueryRow(ctx, "SELECT title, edition, series FROM books WHERE id = ?", a).Scan(&title, &edition, &series)
			if title != "Harry Potter and the Sorcerer's Stone, Book 1" || edition != "" || series != "Harry Potter" {
				t.Fatalf("book is %q (%q, %q)", title, edition, series)
			}
		})
	}
}

// Books made before editions were versions (one per production) merge into
// the plain book on the next scan, whichever is older, with the star.
func TestOldFullCastBookMergesIntoThePlainOne(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db}
			// The full-cast book as it was stored: its own keys (with the edition) and its ASIN
			var old int64
			if err := db.QueryRow(ctx, `INSERT INTO books (title, author, series, series_seq, edition, asin, cover_url, duration_sec, favorite_ref)
				VALUES ('Harry Potter and the Deathly Hallows (Full-Cast Edition)', 'J.K. Rowling', 'Harry Potter (Full-Cast Editions)', '7', 'fullcast', 'B0FCHALLOW', '', 0, 'J.K. Rowling/x')
				RETURNING id`).Scan(&old); err != nil {
				t.Fatal(err)
			}
			db.Exec(ctx, "INSERT INTO book_keys (key, book_id) VALUES ('a:jk rowling|s:harry potter#7|e:fullcast', ?)", old)
			db.Exec(ctx, "INSERT INTO editions (id, kind, book_id) VALUES ('B0FCHALLOW', 'asin', ?)", old)
			plain, err := s.Resolve(ctx, rec("Harry Potter and the Deathly Hallows, Book 7", "J.K. Rowling", "B017V4NUPO", "", work.Series{Name: "Harry Potter", Sequence: "7"}))
			if err != nil || plain == old {
				t.Fatalf("plain book: %d (old %d), %v", plain, old, err)
			}
			// The scan meets the full-cast copy again: one book, the plain one
			got, err := s.Resolve(ctx, rec("Harry Potter and the Deathly Hallows (Full-Cast Edition)", "J.K. Rowling", "B0FCHALLOW", "", work.Series{Name: "Harry Potter (Full-Cast Editions)", Sequence: "7"}))
			if err != nil || got != plain {
				t.Fatalf("full-cast copy went to %d, want %d (%v)", got, plain, err)
			}
			if n := count(t, s, "books"); n != 1 {
				t.Fatalf("books = %d", n)
			}
			var title, fav string
			db.QueryRow(ctx, "SELECT title, favorite_ref FROM books WHERE id = ?", plain).Scan(&title, &fav)
			if title != "Harry Potter and the Deathly Hallows, Book 7" || fav != "J.K. Rowling/x" {
				t.Fatalf("kept %q, star %q", title, fav)
			}
		})
	}
}
