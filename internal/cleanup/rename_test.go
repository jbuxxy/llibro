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

// The starred copy takes the plain folder name, the other becomes a
// version named for its narrator, and the star follows the rename.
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
	if got[b] != "Andy Weir/Artemis" || got[a] != "Andy Weir/Artemis (Rosario Dawson)" {
		t.Fatalf("plan: %+v", plan)
	}
	if n, err := s.ApplyRename(ctx, []string{a, b}, nil); err != nil || n != 2 {
		t.Fatalf("apply: %d %v", n, err)
	}
	var fav string
	db.QueryRow(ctx, "SELECT favorite_ref FROM books").Scan(&fav)
	if fav != "Andy Weir/Artemis" {
		t.Fatalf("favorite now %q", fav)
	}
}
