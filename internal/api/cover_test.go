package api

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/jbuxxy/llibro/internal/prefs"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// Each version of a book has its own cover: ?item= picks the copy.
func TestBookCoverOfOneCopy(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	root := t.TempDir()
	live, err := prefs.Load(ctx, db, secret.New(make([]byte, 32)), prefs.Prefs{MediaDir: root})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{DB: db, Prefs: live}
	var book, other int64
	db.QueryRow(ctx, "INSERT INTO books (title, author) VALUES ('Holes', 'Louis Sachar') RETURNING id").Scan(&book)
	db.QueryRow(ctx, "INSERT INTO books (title, author) VALUES ('Wayside', 'Louis Sachar') RETURNING id").Scan(&other)
	item := map[string]int64{}
	for _, c := range []struct {
		ref  string
		book int64
	}{{"Louis Sachar/Holes (Kerry Beyer)", book}, {"Louis Sachar/Holes (Full Cast)", book}, {"Louis Sachar/Wayside", other}} {
		os.MkdirAll(filepath.Join(root, c.ref), 0o755)
		os.WriteFile(filepath.Join(root, c.ref, "cover.jpg"), []byte("cover of "+c.ref), 0o644)
		var id int64
		if err := db.QueryRow(ctx, `INSERT INTO library_items (source, ref, title, author, audio_files, scanned_at, book_id)
			VALUES ('disk', ?, 'x', 'y', 1, 'x', ?) RETURNING id`, c.ref, c.book).Scan(&id); err != nil {
			t.Fatal(err)
		}
		item[c.ref] = id
	}
	get := func(bookID, itemID int64) (int, string) {
		r := httptest.NewRequest("GET", "/api/books/x/cover?item="+strconv.FormatInt(itemID, 10), nil)
		r.SetPathValue("id", strconv.FormatInt(bookID, 10))
		w := httptest.NewRecorder()
		s.bookCover(w, r)
		return w.Code, w.Body.String()
	}
	for _, ref := range []string{"Louis Sachar/Holes (Kerry Beyer)", "Louis Sachar/Holes (Full Cast)"} {
		if code, body := get(book, item[ref]); code != 200 || body != "cover of "+ref {
			t.Errorf("%s: %d %q", ref, code, body)
		}
	}
	// Another book's copy isn't this book's cover
	if code, _ := get(book, item["Louis Sachar/Wayside"]); code != 404 {
		t.Errorf("another book's copy: %d", code)
	}
}
