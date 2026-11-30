package library

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

func write(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func meta(t *testing.T, m map[string]any) []byte {
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fakeLibrary mirrors the problems found in the real library on 2026-11-26.
func fakeLibrary(t *testing.T) string {
	root := t.TempDir()
	same := []byte(strings.Repeat("identical audio ", 1<<17)) // 2 MiB, spans both hashed ends

	// Identical copies filed under two ISBN folders, no ASIN (A Line to Kill).
	for _, dir := range []string{"Anthony Horowitz/A Line to Kill 144346564X", "Anthony Horowitz/A Line to Kill 1473591155"} {
		write(t, root, dir+"/A Line to Kill.mp3", same)
		write(t, root, dir+"/A Line to Kill.epub", []byte("ebook"))
		write(t, root, dir+"/metadata.json", meta(t, map[string]any{"title": "A Line to Kill", "authors": []string{"Anthony Horowitz"}}))
	}
	// Two editions (different ASINs) of one book, different files.
	write(t, root, "Anthony Horowitz/Close to Death B0C43NPGKD/Close to Death.m4b", []byte("uk edition audio"))
	write(t, root, "Anthony Horowitz/Close to Death B0C43NPGKD/metadata.json", meta(t, map[string]any{
		"title": "Close to Death", "authors": []string{"Anthony Horowitz"}, "series": []string{"A Hawthorne and Horowitz Mystery #5"}, "asin": "B0C43NPGKD",
	}))
	write(t, root, "Anthony Horowitz/Close to Death B0C91T72CM/Close to Death.m4b", []byte("us edition audio"))
	write(t, root, "Anthony Horowitz/Close to Death B0C91T72CM/metadata.json", meta(t, map[string]any{
		"title": "Close to Death", "subtitle": "A Novel", "authors": []string{"Anthony Horowitz"}, "series": []string{"A Hawthorne and Horowitz Mystery #5"}, "asin": "B0C91T72CM",
		"chapters": []map[string]any{{"start": 0, "end": 100.4}, {"start": 100.4, "end": 33120.6}},
	}))
	// Pre-RMAB folder for DCC book 1, and RMAB's empty leftover whose
	// metadata.json is actually book 2's.
	write(t, root, "Matt Dinniman/Book 1 Dungeon Crawler Carl/Dungeon Crawler Carl.m4b", []byte("dcc1"))
	write(t, root, "Matt Dinniman/Carl's Doomsday Scenario B0934GTSGT/Carl's Doomsday Scenario.m4b", []byte("dcc2"))
	write(t, root, "Matt Dinniman/Dungeon Crawler Carl B08V8B2CGV/cover.jpg", []byte("jpg"))
	write(t, root, "Matt Dinniman/Dungeon Crawler Carl B08V8B2CGV/metadata.json", meta(t, map[string]any{
		"title": "Carl's Doomsday Scenario", "authors": []string{"Matt Dinniman"}, "series": []string{"Dungeon Crawler Carl #2"}, "asin": "B0934GTSGT",
	}))
	// Empty folder with nothing in it at all.
	if err := os.MkdirAll(filepath.Join(root, "Matt Dinniman/The Butcher's Masquerade B09ZJ82C7Y"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A book split into parts, and one on disc subfolders.
	for i := 1; i <= 4; i++ {
		write(t, root, "Beth Brower/The Unselected Journals of Emma M. Lion Vol. 8 B0FF5HKLY3/part "+string(rune('0'+i))+".m4b", []byte{byte(i)})
	}
	write(t, root, "Michael Crichton/Timeline B002VA96S4/CD1/01.mp3", []byte("a"))
	write(t, root, "Michael Crichton/Timeline B002VA96S4/CD2/01.mp3", []byte("b"))
	// Author/Series/Title layout.
	write(t, root, "Suzanne Collins/The Hunger Games/Catching Fire 1338589016/Catching Fire.m4b", []byte("cf"))
	return root
}

func newScanner(db *store.DB, root string) *Scanner {
	return &Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestWalkFindsBookFolders(t *testing.T) {
	folders, err := Walk(fakeLibrary(t))
	if err != nil {
		t.Fatal(err)
	}
	var rels []string
	for _, f := range folders {
		rels = append(rels, f.Rel)
	}
	want := []string{
		"Anthony Horowitz/A Line to Kill 144346564X",
		"Anthony Horowitz/A Line to Kill 1473591155",
		"Anthony Horowitz/Close to Death B0C43NPGKD",
		"Anthony Horowitz/Close to Death B0C91T72CM",
		"Beth Brower/The Unselected Journals of Emma M. Lion Vol. 8 B0FF5HKLY3",
		"Matt Dinniman/Book 1 Dungeon Crawler Carl",
		"Matt Dinniman/Carl's Doomsday Scenario B0934GTSGT",
		"Matt Dinniman/Dungeon Crawler Carl B08V8B2CGV",
		"Matt Dinniman/The Butcher's Masquerade B09ZJ82C7Y",
		"Michael Crichton/Timeline B002VA96S4",
		"Suzanne Collins/The Hunger Games/Catching Fire 1338589016",
	}
	if !slices.Equal(rels, want) {
		t.Fatalf("folders:\n got %q\nwant %q", rels, want)
	}
	for _, f := range folders {
		switch f.Rel {
		case "Michael Crichton/Timeline B002VA96S4":
			if f.AudioFiles != 2 {
				t.Errorf("disc folders: %d audio files", f.AudioFiles)
			}
		case "Anthony Horowitz/Close to Death B0C91T72CM":
			if f.DurationSec != 33121 {
				t.Errorf("duration from chapters: %d", f.DurationSec)
			}
		case "Suzanne Collins/The Hunger Games/Catching Fire 1338589016":
			if f.Author != "Suzanne Collins" || f.ASIN != "1338589016" || f.Title != "Catching Fire" {
				t.Errorf("series layout: %+v", f)
			}
		}
	}
}

func TestScanReportsProblems(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			root := fakeLibrary(t)
			s := newScanner(db, root)
			if _, err := s.Scan(ctx); err != nil {
				t.Fatal(err)
			}
			p, err := FindProblems(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			dups := map[string]DuplicateGroup{}
			for _, g := range p.Duplicates {
				dups[g.Title] = g
			}
			if len(dups) != 2 {
				t.Errorf("duplicate groups = %v", p.Duplicates)
			}
			if g := dups["A Line to Kill"]; len(g.Copies) != 2 || !g.Identical {
				t.Errorf("A Line to Kill: %+v", g)
			}
			if g := dups["Close to Death"]; len(g.Copies) != 2 || g.Identical {
				t.Errorf("Close to Death editions: %+v", g)
			}
			// The empty RMAB leftover resolves to book 2 (its metadata.json), but
			// it has no audio, so it's reported as empty, not as a second copy.
			if g, ok := dups["Carl's Doomsday Scenario"]; ok {
				t.Errorf("DCC book 2 wrongly duplicated: %+v", g)
			}
			var empty []string
			for _, c := range p.Empty {
				empty = append(empty, c.Ref)
			}
			if !slices.Equal(empty, []string{"Matt Dinniman/Dungeon Crawler Carl B08V8B2CGV", "Matt Dinniman/The Butcher's Masquerade B09ZJ82C7Y"}) {
				t.Errorf("empty = %q", empty)
			}
			var multi []string
			for _, c := range p.MultiFile {
				multi = append(multi, c.Ref)
			}
			if !slices.Equal(multi, []string{"Beth Brower/The Unselected Journals of Emma M. Lion Vol. 8 B0FF5HKLY3", "Michael Crichton/Timeline B002VA96S4"}) {
				t.Errorf("multi-file = %q", multi)
			}
			if len(p.Misfiled) != 0 {
				t.Errorf("misfiled = %+v", p.Misfiled)
			}
			// Ebooks next to audio are deleted by the scan, not reported.
			if len(p.Stray) != 0 {
				t.Errorf("stray = %+v", p.Stray)
			}
			if _, err := os.Stat(filepath.Join(root, "Anthony Horowitz/A Line to Kill 144346564X/A Line to Kill.epub")); !os.IsNotExist(err) {
				t.Errorf("ebook next to audio not deleted: %v", err)
			}

			// Rescanning after a folder is removed drops it.
			if err := os.RemoveAll(filepath.Join(root, "Anthony Horowitz/A Line to Kill 1473591155")); err != nil {
				t.Fatal(err)
			}
			r, err := s.Scan(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if r.Removed != 1 {
				t.Errorf("removed = %d", r.Removed)
			}
		})
	}
}

// Same audio in two folders that belong to different books (found in the real
// library: HWFWM book 1's folder held book 4).
func TestMisfiledAudio(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	book4 := []byte(strings.Repeat("book four ", 1<<17))
	write(t, root, "Shirtaloon/He Who Fights with Monsters 4 B09GHD1R2R/HWFWM 4.m4b", book4)
	write(t, root, "Shirtaloon/He Who Fights with Monsters A LitRPG Adventure 1774248182/HWFWM.m4b", book4)
	write(t, root, "Shirtaloon/He Who Fights with Monsters A LitRPG Adventure 1774248182/metadata.json", meta(t, map[string]any{
		"title": "He Who Fights with Monsters: A LitRPG Adventure", "authors": []string{"Shirtaloon"}, "series": []string{"He Who Fights with Monsters #1"},
	}))
	db := storetest.DBs(t)["sqlite"]
	if _, err := newScanner(db, root).Scan(ctx); err != nil {
		t.Fatal(err)
	}
	p, err := FindProblems(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Misfiled) != 1 || len(p.Misfiled[0].Copies) != 2 || len(p.Duplicates) != 0 {
		t.Fatalf("misfiled=%+v duplicates=%+v", p.Misfiled, p.Duplicates)
	}
}

func TestSyncABS(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/libraries":
			io.WriteString(w, `{"libraries":[{"id":"lib1","name":"Audiobooks","mediaType":"book"},{"id":"pod","name":"Podcasts","mediaType":"podcast"}]}`)
		case "/api/libraries/lib1/items":
			io.WriteString(w, `{"total":2,"results":[
				{"id":"li_1","relPath":"Anthony Horowitz/Close to Death B0C91T72CM","media":{"metadata":{"title":"Close to Death","authorName":"Anthony Horowitz","seriesName":"A Hawthorne and Horowitz Mystery #5","asin":"B0C91T72CM"},"numAudioFiles":1,"duration":33120.6,"size":465599761}},
				{"id":"li_2","relPath":"Maggie Haberman, Jonathan Swan/Regime Change B0GW7H3MNW","media":{"metadata":{"title":"Regime Change","authorName":"Maggie Haberman, Jonathan Swan","asin":"B0GW7H3MNW"},"numAudioFiles":1,"duration":60000,"size":1}},
				{"id":"li_3","isMissing":true,"relPath":"Shirtaloon/He Who Fights with Monsters A LitRPG Adventure 1774248182","media":{"metadata":{"title":"He Who Fights with Monsters","authorName":"Shirtaloon","asin":"1774248182"},"numAudioFiles":1,"duration":80437,"size":1}}
			]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := newScanner(db, "")
			r, err := s.SyncABS(ctx, abs.New(srv.URL, "k"))
			if err != nil {
				t.Fatal(err)
			}
			// li_3's files are gone (ABS marks it missing): not counted.
			if r.Folders != 2 || r.Books != 2 {
				t.Fatalf("%+v", r)
			}
			// The other edition is "in library" through the shared book.
			bs := &books.Store{DB: db}
			id, ok, _ := bs.Lookup(ctx, books.Record{ASIN: "B0C91T72CM"})
			other, ok2, _ := bs.Lookup(ctx, books.Record{Item: work.Item{
				Title: "Close to Death", Authors: []string{"Anthony Horowitz"},
				Series: []work.Series{{Name: "A Hawthorne and Horowitz Mystery", Sequence: "5"}},
			}, ASIN: "B0C43NPGKD"})
			if !ok || !ok2 || id != other {
				t.Fatalf("lookup: %d %v / %d %v", id, ok, other, ok2)
			}
			in, err := InLibrary(ctx, db, []int64{id})
			if err != nil || !in[id] {
				t.Fatalf("InLibrary: %v %v", in, err)
			}
		})
	}
}
