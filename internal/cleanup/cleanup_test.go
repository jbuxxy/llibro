package cleanup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/process"
	"github.com/jbuxxy/llibro/internal/settings"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

func write(t *testing.T, root, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func meta(m map[string]any) []byte { b, _ := json.Marshal(m); return b }

func TestPlanApplyRestore(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	ctx := context.Background()
	root := t.TempDir()
	same := []byte(strings.Repeat("identical audio ", 1<<17))

	// Identical duplicate under two ISBN folders.
	for _, d := range []string{"Anthony Horowitz/A Line to Kill 144346564X", "Anthony Horowitz/A Line to Kill 1473591155"} {
		write(t, root, d+"/A Line to Kill.mp3", same)
		write(t, root, d+"/metadata.json", meta(map[string]any{"title": "A Line to Kill", "authors": []string{"Anthony Horowitz"}}))
	}
	// Empty leftover.
	os.MkdirAll(filepath.Join(root, "Matt Dinniman/The Butcher's Masquerade B09ZJ82C7Y"), 0o755)
	// Split book with a sidecar (real audio, so it can be merged).
	split := "Beth Brower/The Unselected Journals of Emma M. Lion Vol. 7 B0FF6G7VYC"
	os.MkdirAll(filepath.Join(root, split), 0o755)
	out, err := exec.Command("cp", "-r", "../process/testdata/partsbook/.", filepath.Join(root, split)).CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	write(t, root, split+"/metadata.json", meta(map[string]any{"title": "The Unselected Journals of Emma M. Lion Vol. 7",
		"authors": []string{"Beth Brower"}, "series": []string{"The Unselected Journals of Emma M. Lion #7"}, "asin": "B0FF6G7VYC", "tags": []string{"keep-me"}}))
	// An "empty" leftover that only holds an ebook: trashed whole, no separate stray action.
	write(t, root, "Richard Osman/The Man Who Died Twice 0241992354/The Man Who Died Twice.epub", []byte("ebook"))
	// Stray ebook.
	write(t, root, "Louis Sachar/Holes B002UUQVAQ/Holes.m4b", []byte("holes audio"))
	write(t, root, "Louis Sachar/Holes B002UUQVAQ/Holes.epub", []byte("ebook"))
	// Same audio filed as two different books.
	book4 := []byte(strings.Repeat("book four ", 1<<17))
	write(t, root, "Shirtaloon/He Who Fights with Monsters 4 B09GHD1R2R/HWFWM 4.m4b", book4)
	write(t, root, "Shirtaloon/He Who Fights with Monsters A LitRPG Adventure 1774248182/HWFWM.m4b", book4)
	write(t, root, "Shirtaloon/He Who Fights with Monsters A LitRPG Adventure 1774248182/metadata.json", meta(map[string]any{
		"title": "He Who Fights with Monsters: A LitRPG Adventure", "authors": []string{"Shirtaloon"}, "series": []string{"He Who Fights with Monsters #1"}}))

	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return work }, Log: log,
		OnChanged: func(ctx context.Context) { scan.Scan(ctx) }}

	plan, err := s.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	var apply []string
	for _, a := range plan {
		kinds[a.Kind]++
		if a.Kind != Review && a.Kind != TrashCopy {
			apply = append(apply, a.ID)
		}
	}
	// No stray-ebook action: the scan already deleted Holes.epub.
	want := map[string]int{Review: 1, TrashCopy: 2, TrashDuplicate: 1, TrashEmpty: 2, Merge: 1, TrashStray: 0}
	for k, n := range want {
		if kinds[k] != n {
			t.Errorf("%s: %d actions, want %d (%v)", k, kinds[k], n, kinds)
		}
	}

	res, err := s.Apply(ctx, apply)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res {
		if !r.OK {
			t.Errorf("action %s failed: %s", r.ID, r.Error)
		}
	}

	// Merged in place: one .m4b, same folder, sidecar keeps its other fields.
	ents, _ := os.ReadDir(filepath.Join(root, split))
	var audio []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".m4b") {
			audio = append(audio, e.Name())
		}
	}
	if len(audio) != 1 || audio[0] != "The Unselected Journals of Emma M. Lion Vol. 7.m4b" {
		t.Fatalf("after merge: %v", audio)
	}
	var side map[string]any
	b, _ := os.ReadFile(filepath.Join(root, split, "metadata.json"))
	json.Unmarshal(b, &side)
	if side["tags"] == nil || len(side["chapters"].([]any)) != 3 {
		t.Errorf("sidecar after merge: %v", side)
	}
	// Exactly one A Line to Kill left; empty folder and epub gone.
	left := 0
	for _, d := range []string{"A Line to Kill 144346564X", "A Line to Kill 1473591155"} {
		if _, err := os.Stat(filepath.Join(root, "Anthony Horowitz", d)); err == nil {
			left++
		}
	}
	if left != 1 {
		t.Errorf("duplicate copies left: %d", left)
	}
	if _, err := os.Stat(filepath.Join(root, "Louis Sachar/Holes B002UUQVAQ/Holes.epub")); err == nil {
		t.Error("epub still there")
	}
	if _, err := os.Stat(filepath.Join(root, "Louis Sachar/Holes B002UUQVAQ/Holes.m4b")); err != nil {
		t.Error("the book itself was touched")
	}

	// The problems are gone (except the review, which needs a person).
	plan, _ = s.Plan(ctx)
	for _, a := range plan {
		if a.Kind != Review && a.Kind != TrashCopy {
			t.Errorf("still planned after apply: %s %s", a.Kind, a.Title)
		}
	}

	// Trash: one batch; restoring it brings things back without overwriting.
	tb, err := s.Trash()
	if err != nil || len(tb) != 1 {
		t.Fatalf("trash: %v %v", tb, err)
	}
	restored, skipped, err := s.Restore(ctx, tb[0].Batch)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Matt Dinniman/The Butcher's Masquerade B09ZJ82C7Y")); err != nil {
		t.Errorf("empty folder not restored (restored=%v skipped=%v)", restored, skipped)
	}
	if _, err := os.Stat(filepath.Join(root, "Louis Sachar/Holes B002UUQVAQ/Holes.epub")); !os.IsNotExist(err) {
		t.Error("ebook next to audio should have been deleted by the scan")
	}
	// Paths outside the library are refused.
	if _, err := s.abs("../etc"); err == nil {
		t.Error("escaped the library")
	}
}

// A merge that can't place its new file puts the original parts back.
func TestFailedMergeRestoresParts(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("needs ffmpeg")
	}
	ctx := context.Background()
	root := t.TempDir()
	split := "Kate Moore/The Radium Girls B06ZXTMXSH"
	os.MkdirAll(filepath.Join(root, split), 0o755)
	if out, err := exec.Command("cp", "-r", "../process/testdata/partsbook/.", filepath.Join(root, split)).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	write(t, root, split+"/metadata.json", meta(map[string]any{"title": "The Radium Girls", "authors": []string{"Kate Moore"}}))
	before, _ := filepath.Glob(filepath.Join(root, split, "*.m4b"))
	// Something already sits where the merged file must go.
	os.MkdirAll(filepath.Join(root, split, process.FileName(process.Meta{Title: "The Radium Girls"})), 0o755)

	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	work := t.TempDir()
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return work }, Log: log}
	plan, _ := s.Plan(ctx)
	var ids []string
	for _, a := range plan {
		if a.Kind == Merge {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) != 1 {
		t.Fatalf("plan: %+v", plan)
	}
	res, err := s.Apply(ctx, ids)
	if err != nil || len(res) != 1 || res[0].OK {
		t.Fatalf("merge should fail: %+v %v", res, err)
	}
	after, _ := filepath.Glob(filepath.Join(root, split, "*.m4b"))
	// The blocking folder matches *.m4b too.
	if len(after) != len(before)+1 {
		t.Fatalf("parts not restored: before %v after %v", before, after)
	}
}

// A run started by another process (the command line) blocks this one and
// shows in its status; a dead one stops counting.
func TestRunSharedAcrossProcesses(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	root := t.TempDir()
	s := &Service{DB: db, MediaDir: func() string { return root }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	other := runRecord{Owner: "cli-123", Heartbeat: time.Now().Unix(), Running: []string{"merge-x"}, Queued: []string{"trash-stray-y"},
		Titles: map[string]string{"merge-x": "The Radium Girls is split into 2 files"}}
	if err := settings.Set(ctx, db, runKey, other); err != nil {
		t.Fatal(err)
	}
	st := s.Status(ctx)
	if !st.Busy || len(st.Running) != 1 || len(st.Queued) != 1 || st.Titles["merge-x"] == "" {
		t.Fatalf("status: %+v", st)
	}
	if err := s.Start([]string{"anything"}); !errors.Is(err, ErrBusy) {
		t.Fatalf("start during another run: %v", err)
	}
	if _, err := s.EmptyTrash(ctx); !errors.Is(err, ErrBusy) {
		t.Fatalf("empty trash during a run: %v", err)
	}
	other.Heartbeat = time.Now().Add(-5 * time.Minute).Unix()
	settings.Set(ctx, db, runKey, other)
	if st := s.Status(ctx); st.Busy {
		t.Fatal("a dead run still blocks")
	}
	os.MkdirAll(filepath.Join(root, trashDir, "20260101-000000", "x"), 0o755)
	if n, err := s.EmptyTrash(ctx); err != nil || n != 1 {
		t.Fatalf("empty trash: %d %v", n, err)
	}
}

func TestRelabel(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	ref := "J. R. R. Tolkien/The Hobbit 1705009050"
	write(t, root, ref+"/The Hobbit.m4b", []byte("audio"))
	write(t, root, ref+"/metadata.json", meta(map[string]any{"title": "The Hobbit", "authors": []string{"J. R. R. Tolkien"},
		"narrators": []string{"Andy Serkis"}, "asin": "1705009050", "isbn": "9780008376109", "chapters": []any{map[string]any{"id": 0, "start": 0, "end": 10, "title": "One"}}}))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, Log: log}
	p := audible.Product{ASIN: "B002VA9IR8", Title: "The Hobbit", Authors: []string{"J. R. R. Tolkien"}, Narrators: []string{"Ensemble Cast"}, RuntimeMin: 253}
	if err := s.Relabel(ctx, ref, p); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(root, ref, "metadata.json"))
	var m map[string]any
	json.Unmarshal(b, &m)
	if m["asin"] != "B002VA9IR8" || m["narrators"].([]any)[0] != "Ensemble Cast" || m["isbn"] != nil || m["chapters"] == nil {
		t.Fatalf("sidecar after relabel: %v", m)
	}
	var asin, narr string
	db.QueryRow(ctx, "SELECT asin, narrator FROM library_items WHERE ref = ?", ref).Scan(&asin, &narr)
	if asin != "B002VA9IR8" || narr != "Ensemble Cast" {
		t.Fatalf("library item: %s %s", asin, narr)
	}
	if err := s.Relabel(ctx, "Nobody/Nothing", p); err == nil {
		t.Fatal("relabelled a folder that isn't in the library")
	}
}

// Deleting one version from the book panel takes it out of the library at
// once, so the panel's version list updates without waiting for a scan.
func TestTrashFolderForgetsCopy(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			write(t, root, "Louis Sachar/Holes/Holes.m4b", []byte("audio"))
			write(t, root, "Louis Sachar/Holes (Kerry Beyer)/Holes.m4b", []byte("audio"))
			for _, ref := range []string{"Louis Sachar/Holes", "Louis Sachar/Holes (Kerry Beyer)"} {
				if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, title, author, audio_files, audio_bytes, scanned_at)
					VALUES ('disk', ?, 'Holes', 'Louis Sachar', 1, 5, 'x')`, ref); err != nil {
					t.Fatal(err)
				}
			}
			s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			if err := s.TrashFolder(ctx, "Louis Sachar/Holes"); err != nil {
				t.Fatal(err)
			}
			var left []string
			rows, _ := db.Query(ctx, "SELECT ref FROM library_items")
			for rows.Next() {
				var r string
				rows.Scan(&r)
				left = append(left, r)
			}
			rows.Close()
			if len(left) != 1 || left[0] != "Louis Sachar/Holes (Kerry Beyer)" {
				t.Fatalf("library after delete: %v", left)
			}
		})
	}
}

// Actions added while a run is going join it, and the run takes them on
// before it ends; once it's closing, nothing more can join.
func TestStartJoinsRunningRun(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	root := t.TempDir()
	for _, ref := range []string{"Ernest Cline/Armada B00VN0Q8XY", "Richard Osman/We Solve Murders B0CQMJZ75J"} {
		write(t, root, ref+"/cover.jpg", []byte("img"))
		if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, title, author, audio_files, scanned_at) VALUES ('disk', ?, 'x', 'y', 0, 'x')`, ref); err != nil {
			t.Fatal(err)
		}
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return t.TempDir() }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	plan, err := s.Plan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, a := range plan {
		if a.Kind == TrashEmpty {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) != 2 {
		t.Fatalf("empty-folder actions: %v", ids)
	}
	// A run is going (this process): the second joins it.
	s.busy = true
	if err := s.Start(ids[1:]); err != nil || len(s.more) != 1 {
		t.Fatalf("join: %v, more %v", err, s.more)
	}
	res, err := s.Apply(ctx, ids[:1])
	if err != nil || len(res) != 2 || !res[0].OK || !res[1].OK {
		t.Fatalf("run took %+v (%v)", res, err)
	}
	if !s.closing {
		t.Error("finished run still accepting more")
	}
	if err := s.Start(ids); !errors.Is(err, ErrBusy) {
		t.Errorf("joined a closing run: %v", err)
	}
	for _, ref := range []string{"Ernest Cline/Armada B00VN0Q8XY", "Richard Osman/We Solve Murders B0CQMJZ75J"} {
		if _, err := os.Stat(filepath.Join(root, ref)); !os.IsNotExist(err) {
			t.Errorf("%s not trashed", ref)
		}
	}
}

// A run cut off by a restart (its record left behind, gone stale) is taken
// up again, and its half-built files cleared.
func TestResumeAfterRestart(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	root, work := t.TempDir(), t.TempDir()
	write(t, root, "Ernest Cline/Armada B00VN0Q8XY/cover.jpg", []byte("img"))
	write(t, work, "cleanup-rebuild-0304a09b9ed3/book.m4b", []byte("half"))
	if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, title, author, audio_files, scanned_at) VALUES ('disk', 'Ernest Cline/Armada B00VN0Q8XY', 'x', 'y', 0, 'x')`); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, WorkDir: func() string { return work }, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	plan, _ := s.Plan(ctx)
	if len(plan) == 0 {
		t.Fatal("no actions")
	}
	// The dead process's record: running one action, last heard of long ago.
	settings.Set(ctx, db, runKey, runRecord{Owner: "old-process", Heartbeat: time.Now().Add(-time.Hour).Unix(), Running: []string{plan[0].ID}})
	s.Resume(ctx)
	for i := 0; i < 100 && s.Status(ctx).Busy; i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(root, "Ernest Cline/Armada B00VN0Q8XY")); !os.IsNotExist(err) {
		t.Error("interrupted action not resumed")
	}
	if _, err := os.Stat(filepath.Join(work, "cleanup-rebuild-0304a09b9ed3")); !os.IsNotExist(err) {
		t.Error("half-built files left behind")
	}
}

// Ignored actions stay in the plan, marked, until brought back.
func TestIgnore(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	write(t, root, "Someone/Empty Book/cover.jpg", []byte("img"))
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, Log: log}
	plan, err := s.Plan(ctx)
	if err != nil || len(plan) != 1 || plan[0].Ignored {
		t.Fatalf("plan: %+v %v", plan, err)
	}
	if err := s.Ignore(ctx, []string{plan[0].ID}, true); err != nil {
		t.Fatal(err)
	}
	if plan, _ = s.Plan(ctx); !plan[0].Ignored {
		t.Fatal("not marked ignored")
	}
	s.Ignore(ctx, []string{plan[0].ID}, false)
	if plan, _ = s.Plan(ctx); plan[0].Ignored {
		t.Fatal("still ignored after bringing it back")
	}
}

// Deleting one of two versions renames the one left: its "(Narrator)" is
// only there to tell it apart. A suffix that's part of the title stays.
func TestDropVersionName(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	book := func(ref, title, narrator, asin string) {
		write(t, root, ref+"/"+title+".m4b", []byte("audio "+ref))
		write(t, root, ref+"/metadata.json", meta(map[string]any{"title": title, "authors": []string{"Louis Sachar"}, "narrators": []string{narrator}, "asin": asin}))
	}
	book("Louis Sachar/Holes Series/Book 1 - Holes", "Holes", "Kerry Beyer", "B002UUQVAQ")
	book("Louis Sachar/Holes Series/Book 1 - Holes (Louis Sachar)", "Holes", "Louis Sachar", "B01FT317HM")
	book("Louis Sachar/Wayside/Book 1 - Wayside (Full-Cast Edition)", "Wayside (Full-Cast Edition)", "Various", "B0WAYSIDE1")
	db := storetest.DBs(t)["sqlite"]
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	scan := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Root: root, Log: log}
	if _, err := scan.Scan(ctx); err != nil {
		t.Fatal(err)
	}
	// Both Holes folders are one book.
	var n int
	db.QueryRow(ctx, "SELECT count(DISTINCT book_id) FROM library_items WHERE ref LIKE '%Holes%'").Scan(&n)
	if n != 1 {
		t.Skipf("the two Holes folders scanned as %d books", n)
	}
	s := &Service{DB: db, MediaDir: func() string { return root }, Log: log}
	if err := s.TrashFolder(ctx, "Louis Sachar/Holes Series/Book 1 - Holes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "Louis Sachar/Holes Series/Book 1 - Holes/Holes.m4b")); err != nil {
		t.Fatalf("the last copy wasn't renamed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Louis Sachar/Holes Series/Book 1 - Holes (Louis Sachar)")); !os.IsNotExist(err) {
		t.Fatal("the old folder is still there")
	}
	// A one-copy book whose suffix is part of its title: untouched.
	var id int64
	db.QueryRow(ctx, "SELECT book_id FROM library_items WHERE ref LIKE '%Wayside%'").Scan(&id)
	s.dropVersionName(ctx, id)
	if _, err := os.Stat(filepath.Join(root, "Louis Sachar/Wayside/Book 1 - Wayside (Full-Cast Edition)")); err != nil {
		t.Fatal("renamed a title's own (Full-Cast Edition)")
	}
}
