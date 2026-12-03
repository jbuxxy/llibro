package cleanup

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// An RMAB-style folder moves into the series layout with its sidecars, its
// file is named after the title (without the marketing tail), and a book
// already in the layout is left alone.
func TestRename(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	old := "Shirtaloon/He Who Fights with Monsters 11 A LitRPG Adventure B0D1DPR1X3"
	write(t, root, old+"/He Who Fights with Monsters 11 A LitRPG Adventure.m4b", []byte("audio 11"))
	write(t, root, old+"/metadata.json", meta(map[string]any{"title": "He Who Fights with Monsters 11: A LitRPG Adventure", "authors": []string{"Shirtaloon"}, "asin": "B0D1DPR1X3"}))
	// Already in the layout: left alone.
	done := "Shirtaloon/He Who Fights with Monsters/Book 12 - He Who Fights with Monsters 12"
	write(t, root, done+"/He Who Fights with Monsters 12.m4b", []byte("audio 12"))
	write(t, root, done+"/metadata.json", meta(map[string]any{"title": "He Who Fights with Monsters 12", "authors": []string{"Shirtaloon"},
		"series": []string{"He Who Fights with Monsters #12"}, "asin": "B0DWZYWQTB"}))

	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: log,
		OnChanged: func(ctx context.Context) { scan.Scan(ctx) },
		Product: func(_ context.Context, asin string) (audible.Product, error) {
			seq := map[string]string{"B0D1DPR1X3": "11", "B0DWZYWQTB": "12"}[asin]
			return audible.Product{ASIN: asin, Title: "He Who Fights with Monsters " + seq + ": A LitRPG Adventure",
				Series: []audible.Series{{Name: "He Who Fights with Monsters", Sequence: seq}}}, nil
		}}

	plan, err := s.PreviewRename(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 1 {
		t.Fatalf("plan: %+v", plan)
	}
	want := "Shirtaloon/He Who Fights with Monsters/Book 11 - He Who Fights with Monsters 11"
	if plan[0].Folder != old || plan[0].NewFolder != want || plan[0].NewFile != "He Who Fights with Monsters 11.m4b" {
		t.Fatalf("plan: %+v", plan[0])
	}
	n, err := s.ApplyRename(ctx, []string{old}, nil)
	if err != nil || n != 1 {
		t.Fatalf("apply: %d %v", n, err)
	}
	if _, err := os.Stat(filepath.Join(root, want, "He Who Fights with Monsters 11.m4b")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, want, "metadata.json")); err != nil {
		t.Fatal("sidecar didn't move with the folder")
	}
	if _, err := os.Stat(filepath.Join(root, old)); !os.IsNotExist(err) {
		t.Fatal("old folder still there")
	}
	if plan, _ := s.PreviewRename(ctx); len(plan) != 0 {
		t.Fatalf("still to rename after applying: %+v", plan)
	}
}

// A target folder that already exists is never overwritten.
func TestRenameBlockedByExistingFolder(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	write(t, root, "Andy Weir/Artemis B072R1CY4P/Artemis.m4b", []byte("a"))
	write(t, root, "Andy Weir/Artemis B072R1CY4P/metadata.json", meta(map[string]any{"title": "Artemis", "authors": []string{"Andy Weir"}}))
	os.MkdirAll(filepath.Join(root, "Andy Weir/Artemis"), 0o755)
	write(t, root, "Andy Weir/Artemis/notes.txt", []byte("someone else's"))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	scan.Scan(ctx)
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: log}
	plan, _ := s.PreviewRename(ctx)
	if len(plan) != 1 || plan[0].Blocked == "" {
		t.Fatalf("plan: %+v", plan)
	}
	if n, _ := s.ApplyRename(ctx, []string{plan[0].Folder}, nil); n != 0 {
		t.Fatal("renamed onto an existing folder")
	}
}

// Two copies of a book: each is named for its narrator, and the star
// follows the rename.
func TestRenameKeepsFavorite(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	a, b := "Andy Weir/Artemis B072R1CY4P", "Andy Weir/Artemis 2"
	write(t, root, a+"/Artemis.m4b", []byte("a"))
	write(t, root, a+"/metadata.json", meta(map[string]any{"title": "Artemis", "authors": []string{"Andy Weir"}, "narrators": []string{"Rosario Dawson"}}))
	write(t, root, b+"/Artemis.m4b", []byte("bb"))
	write(t, root, b+"/metadata.json", meta(map[string]any{"title": "Artemis", "authors": []string{"Andy Weir"}, "narrators": []string{"Wil Wheaton"}}))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, "UPDATE books SET favorite_ref = ?", b); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: log,
		OnChanged: func(ctx context.Context) { scan.Scan(ctx) }}
	plan, err := s.PreviewRename(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range plan {
		got[r.Folder] = r.NewFolder
	}
	if got[b] != "Andy Weir/Artemis (Wil Wheaton)" || got[a] != "Andy Weir/Artemis (Rosario Dawson)" {
		t.Fatalf("plan: %+v", plan)
	}
	if n, err := s.ApplyRename(ctx, []string{a, b}, nil); err != nil || n != 2 {
		t.Fatalf("apply: %d %v", n, err)
	}
	var fav string
	db.QueryRow(ctx, "SELECT favorite_ref FROM books").Scan(&fav)
	if fav != "Andy Weir/Artemis (Wil Wheaton)" {
		t.Fatalf("favorite now %q", fav)
	}
}

// A full-cast production is a version of the book: it moves beside the
// narration, named for its edition, and the narration is named for its
// narrator.
func TestRenameFullCastIsAVersion(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	plain := "J.K. Rowling/Harry Potter/Book 1 - Harry Potter and the Sorcerer's Stone, Book 1"
	full := "J.K. Rowling/Harry Potter (Full-Cast Editions)/Book 1 - Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)"
	write(t, root, plain+"/Harry Potter and the Sorcerer's Stone, Book 1.m4b", []byte("a"))
	write(t, root, plain+"/metadata.json", meta(map[string]any{"title": "Harry Potter and the Sorcerer's Stone, Book 1", "authors": []string{"J.K. Rowling"},
		"narrators": []string{"Jim Dale"}, "series": []string{"Harry Potter #1"}}))
	write(t, root, full+"/Harry Potter and the Sorcerer’s Stone (Full-Cast Edition).m4b", []byte("bb"))
	write(t, root, full+"/metadata.json", meta(map[string]any{"title": "Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)", "authors": []string{"J.K. Rowling"},
		"narrators": []string{"Hugh Laurie", "Matthew Macfadyen"}, "series": []string{"Harry Potter (Full-Cast Editions) #1"}}))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	var n int
	db.QueryRow(ctx, "SELECT count(DISTINCT book_id) FROM library_items WHERE source = 'disk'").Scan(&n)
	if n != 1 {
		t.Fatalf("the two copies are %d books", n)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: log}
	plan, err := s.PreviewRename(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range plan {
		got[r.Folder] = r.NewFolder
	}
	if got[plain] != plain+" (Jim Dale)" || got[full] != plain+" (Full Cast)" {
		t.Fatalf("plan: %+v", plan)
	}
}

// A book Audible lists in two series (Narnia's two reading orders, in no
// fixed order) stays in the one it's filed under.
func TestRenameKeepsASeriesItsIn(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ref := "C. S. Lewis/The Chronicles of Narnia (Author's Preferred Order)/Book 1 - The Chronicles of Narnia Complete Audio Collection"
	write(t, root, ref+"/The Chronicles of Narnia Complete Audio Collection.m4b", []byte("a"))
	write(t, root, ref+"/metadata.json", meta(map[string]any{"title": "The Chronicles of Narnia Complete Audio Collection", "authors": []string{"C. S. Lewis"},
		"series": []string{"The Chronicles of Narnia (Author's Preferred Order) #1-7"}, "asin": "0061999881"}))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: log,
		Product: func(_ context.Context, asin string) (audible.Product, error) {
			return audible.Product{ASIN: asin, Title: "The Chronicles of Narnia Complete Audio Collection", Series: []audible.Series{
				{Name: "The Chronicles of Narnia (Publication Order)", Sequence: "1-7"},
				{Name: "The Chronicles of Narnia (Author's Preferred Order)", Sequence: "1-7"},
			}}, nil
		}}
	plan, err := s.PreviewRename(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 0 {
		t.Fatalf("moved between its own series: %+v", plan)
	}
}

// A copy kept aside as the wrong version keeps its "(other version, …)"
// note while Llibro asks about it; once it's kept, it's named like any copy.
func TestRenameKeptAsideCopy(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ref := "Orson Scott Card/The Enderverse/Book 6 - Ender's Game (other version, 11h 11m)"
	write(t, root, ref+"/Ender's Game.m4b", []byte("a"))
	write(t, root, ref+"/metadata.json", meta(map[string]any{"title": "Ender's Game", "authors": []string{"Orson Scott Card"},
		"narrators": []string{"Stefan Rudnicki"}, "series": []string{"The Enderverse #6"}}))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	var book int64
	db.QueryRow(ctx, "SELECT book_id FROM library_items WHERE ref = ?", ref).Scan(&book)
	if err := library.AddDecision(ctx, db, book, 0, ref, "wrong-version", "keep?"); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: log}
	plan, err := s.PreviewRename(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 0 {
		t.Fatalf("asked about, but moved: %+v", plan)
	}
	db.Exec(ctx, "UPDATE decisions SET resolved_at = 1")
	if plan, err = s.PreviewRename(ctx); err != nil {
		t.Fatal(err)
	}
	if want := "Orson Scott Card/The Enderverse/Book 6 - Ender's Game"; len(plan) != 1 || plan[0].NewFolder != want {
		t.Fatalf("kept: plan %+v, want %q", plan, want)
	}
}
