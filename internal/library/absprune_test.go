package library

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

// Stale missing items go only when a live item holds the same book and
// nobody's progress lives only on the old one; never when the library looks
// offline.
func TestPruneMissingABS(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	bs := &books.Store{DB: db}
	sc := &Scanner{DB: db, Books: bs, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	resolve := func(title string) int64 {
		id, err := bs.Resolve(ctx, books.Record{Item: work.Item{Title: title, Authors: []string{"Ernest Cline"}}})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	for _, title := range []string{"Armada", "Ready Player One", "Ready Player Two"} {
		resolve(title)
	}
	item := func(id, title string, missing bool) abs.Item {
		var it abs.Item
		it.ID, it.Missing, it.RelPath = id, missing, "Ernest Cline/"+title
		it.Media.Metadata.Title, it.Media.Metadata.AuthorName = title, "Ernest Cline"
		return it
	}
	items := []abs.Item{
		item("live-armada", "Armada", false), item("live-rp1", "Ready Player One", false), item("live-rp2", "Ready Player Two", false),
		item("old-armada", "Armada", true),         // replaced, no progress: goes
		item("old-rp1", "Ready Player One", true),  // replaced, progress carried: goes
		item("old-rp2", "Ready Player Two", true),  // replaced, but progress only here: stays
		item("old-gone", "A Book Long Gone", true), // no live copy: stays
	}
	users := []abs.UserProgress{{ID: "u1", Username: "ann", Progress: []abs.MediaProgress{
		{LibraryItemID: "old-rp1", CurrentTime: 100}, {LibraryItemID: "live-rp1", CurrentTime: 100},
		{LibraryItemID: "old-rp2", CurrentTime: 500},
	}}}
	var deleted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/users":
			json.NewEncoder(w).Encode(map[string]any{"users": []abs.UserProgress{{ID: "u1", Username: "ann"}}})
		case r.URL.Path == "/api/users/u1":
			json.NewEncoder(w).Encode(users[0])
		case r.URL.Path == "/api/libraries":
			json.NewEncoder(w).Encode(map[string]any{"libraries": []abs.Library{{ID: "lib", Name: "Books", MediaType: "book"}}})
		case r.URL.Path == "/api/libraries/lib/items":
			json.NewEncoder(w).Encode(map[string]any{"results": items, "total": len(items)})
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/items/"):
			if r.URL.Query().Get("hard") != "" {
				t.Error("asked to delete files")
			}
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/items/"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := abs.New(srv.URL, "key")

	if _, err := sc.PruneMissingABS(ctx, c, false); err != nil || len(deleted) != 0 {
		t.Fatalf("dry run deleted %v (%v)", deleted, err)
	}
	gone, err := sc.PruneMissingABS(ctx, c, true)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(deleted)
	if strings.Join(deleted, " ") != "old-armada old-rp1" || len(gone) != 2 {
		t.Fatalf("deleted %v", deleted)
	}

	// Everything missing (the share offline): nothing goes.
	deleted = nil
	for i := range items {
		items[i].Missing = true
	}
	if gone, _ := sc.PruneMissingABS(ctx, c, true); len(gone) != 0 || len(deleted) != 0 {
		t.Fatalf("offline library pruned: %v", deleted)
	}
}
