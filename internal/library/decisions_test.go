package library

import (
	"context"
	"testing"

	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// "Keep this copy as well?" waits until the wanted version is in.
func TestDecisionWaitsForItsRequest(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			var book, req int64
			if err := db.QueryRow(ctx, "INSERT INTO books (title, author, asin) VALUES ('The Final Empire', 'Brandon Sanderson', 'B002UZMLXM') RETURNING id").Scan(&book); err != nil {
				t.Fatal(err)
			}
			if err := db.QueryRow(ctx, `INSERT INTO requests (book_id, asin, title, status, created_at, updated_at)
				VALUES (?, 'B002UZMLXM', 'The Final Empire', 'downloading', 1, 1) RETURNING id`, book).Scan(&req); err != nil {
				t.Fatal(err)
			}
			if err := AddDecision(ctx, db, book, req, "Brandon Sanderson/The Final Empire", DecisionLength, "Keep this one as well?"); err != nil {
				t.Fatal(err)
			}
			if err := AddDecision(ctx, db, book, 0, "Brandon Sanderson/Other", DecisionExtra, "No request: ask now"); err != nil {
				t.Fatal(err)
			}
			open := func() []string {
				ds, err := OpenDecisions(ctx, db)
				if err != nil {
					t.Fatal(err)
				}
				var out []string
				for _, d := range ds {
					out = append(out, d.Folder)
				}
				return out
			}
			if got := open(); len(got) != 1 || got[0] != "Brandon Sanderson/Other" {
				t.Fatalf("while downloading: %v", got)
			}
			db.Exec(ctx, "UPDATE requests SET status = 'available' WHERE id = ?", req)
			if got := open(); len(got) != 2 {
				t.Fatalf("once in: %v", got)
			}
		})
	}
}
