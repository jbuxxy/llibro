package library

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

func TestWrongLength(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			var bookID int64
			if err := db.QueryRow(ctx, "INSERT INTO books (title, author, asin) VALUES ('He Who Fights with Monsters', 'Shirtaloon', 'B08XYZ1234') RETURNING id").Scan(&bookID); err != nil {
				t.Fatal(err)
			}
			add := func(ref string, size int64) {
				if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, book_id, title, author, audio_files, audio_bytes, fingerprint_stamp, scanned_at)
					VALUES ('disk', ?, ?, 'He Who Fights with Monsters', 'Shirtaloon', 1, ?, ?, 'x')`, ref, bookID, size, ref); err != nil {
					t.Fatal(err)
				}
			}
			add("Shirtaloon/HWFM/Book 1", 100) // actually holds book 4
			add("Shirtaloon/HWFM 1 B08XYZ1234", 200)

			lengths := map[string]float64{"Book 1": 41 * 3600, "HWFM 1 B08XYZ1234": 30*3600 + 600}
			measured := 0
			lc := &LengthChecker{DB: db, Root: func() string { return "/media" }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Measure: func(_ context.Context, p string) (float64, error) { measured++; return lengths[filepath.Base(p)], nil },
				Runtime: func(context.Context, string) (int, error) { return 30 * 60, nil },
			}
			lc.Pass(ctx)
			lc.Pass(ctx) // nothing changed: no re-measuring
			if measured != 2 {
				t.Errorf("measured %d times, want 2", measured)
			}

			p, err := FindProblems(ctx, db)
			if err != nil {
				t.Fatal(err)
			}
			if len(p.WrongLength) != 1 || p.WrongLength[0].Ref != "Shirtaloon/HWFM/Book 1" || p.WrongLength[0].ExpectedSec != 1800*60 {
				t.Fatalf("wrong length: %+v", p.WrongLength)
			}
			// The wrong copy isn't offered as a duplicate (where "keep the best" might keep it).
			if len(p.Duplicates) != 0 {
				t.Errorf("duplicates: %+v", p.Duplicates)
			}
		})
	}
}

func TestWrongLengthRule(t *testing.T) {
	for _, c := range []struct {
		audio, expected int
		want            bool
	}{
		{36000, 36000, false},
		{36000 - 7000, 36000, false}, // a slower narration: under 20%
		{27000, 36000, true},         // 2 h 30 m short of 10 h
		{1700, 3000, true},           // 21 min short of 50 min
		{3000 - 1199, 3000, false},   // under 20 minutes off
		{0, 36000, false},            // not measured
	} {
		if got := wrongLength(Copy{AudioSec: c.audio, ExpectedSec: c.expected}); got != c.want {
			t.Errorf("audio %d expected %d: got %v", c.audio, c.expected, got)
		}
	}
}

func TestAcceptedLength(t *testing.T) {
	c := Copy{AudioSec: 20760, ExpectedSec: 16620} // Holes with the author's extras
	if !wrongLength(c) {
		t.Fatal("should be flagged before it's accepted")
	}
	c.AcceptedSec = 20760
	if wrongLength(c) {
		t.Fatal("accepted length still flagged")
	}
	c.AudioSec = 9000 // the audio changed since
	if !wrongLength(c) {
		t.Fatal("a different copy should be flagged again")
	}
}

// Two narrations of one book are versions; two copies by the same narrator
// are duplicates.
func TestVersionsAreNotDuplicates(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			var bookID int64
			if err := db.QueryRow(ctx, "INSERT INTO books (title, author, asin) VALUES ('The Fellowship of the Ring', 'J. R. R. Tolkien', 'B007978NPG') RETURNING id").Scan(&bookID); err != nil {
				t.Fatal(err)
			}
			add := func(ref, narrator, asin string) {
				if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, book_id, title, author, asin, narrator, audio_files, audio_bytes, scanned_at)
					VALUES ('disk', ?, ?, 'The Fellowship of the Ring', 'J. R. R. Tolkien', ?, ?, 1, 100, 'x')`, ref, bookID, asin, narrator); err != nil {
					t.Fatal(err)
				}
			}
			add("Tolkien/Fellowship", "Rob Inglis", "B007978NPG")
			add("Tolkien/Fellowship (Andy Serkis)", "Andy Serkis", "B0C3HNYMSY")
			p, err := FindProblems(ctx, db)
			if err != nil || len(p.Duplicates) != 0 {
				t.Fatalf("versions flagged as duplicates: %+v %v", p.Duplicates, err)
			}
			add("Tolkien/Fellowship copy", "Rob Inglis", "B007978NPG")
			p, _ = FindProblems(ctx, db)
			if len(p.Duplicates) != 1 || len(p.Duplicates[0].Copies) != 2 {
				t.Fatalf("same-narrator copies not flagged: %+v", p.Duplicates)
			}
		})
	}
}

func TestMatchEdition(t *testing.T) {
	inglis := Edition{ASIN: "B0099RKRTY", Narrators: []string{"Rob Inglis"}, RuntimeMin: 1147}
	serkis := Edition{ASIN: "1705047572", Narrators: []string{"Andy Serkis"}, RuntimeMin: 1358}
	lotr := []Edition{inglis, serkis}
	cases := []struct {
		name         string
		sec          int
		label, asin  string
		eds          []Edition
		want, wantNa string
	}{
		{"tagged Serkis, Inglis length (the real case)", 69120, "Andy Serkis", "1705047572", lotr, MatchMislabelled, "Rob Inglis"},
		{"Serkis, Serkis length", 1358*60 + 90, "Andy Serkis", "", lotr, MatchVerified, "Andy Serkis"},
		{"no label: length decides", 1150 * 60, "", "", lotr, MatchVerified, "Rob Inglis"},
		{"fits nothing", 9 * 3600, "Rob Inglis", "", lotr, MatchUnmatched, ""},
		{"Audible has nothing", 9 * 3600, "", "", nil, MatchNoEditions, ""},
		{"Hobbit dramatization", 15222, "Ensemble Cast", "B002VA9IR8",
			[]Edition{{ASIN: "1705009050", Narrators: []string{"Andy Serkis"}, RuntimeMin: 625}, {ASIN: "B0099RKI5W", Narrators: []string{"Rob Inglis"}, RuntimeMin: 664},
				{ASIN: "B002VA9IR8", Narrators: []string{"Ensemble Cast"}, RuntimeMin: 253}}, MatchVerified, "Ensemble Cast"},
		{"two editions fit, no label", 600 * 60, "", "",
			[]Edition{{ASIN: "A", Narrators: []string{"Kate Reading"}, RuntimeMin: 600}, {ASIN: "B", Narrators: []string{"Ray Porter"}, RuntimeMin: 605}}, MatchAmbiguous, ""},
		{"two fit, label settles it", 600 * 60, "Ray Porter", "",
			[]Edition{{ASIN: "A", Narrators: []string{"Kate Reading"}, RuntimeMin: 600}, {ASIN: "B", Narrators: []string{"Ray Porter"}, RuntimeMin: 605}}, MatchVerified, "Ray Porter"},
	}
	for _, c := range cases {
		e, m := matchEdition(c.sec, c.label, c.asin, c.eds)
		got := ""
		if len(e.Narrators) > 0 {
			got = e.Narrators[0]
		}
		if m != c.want || got != c.wantNa {
			t.Errorf("%s: %s %q, want %s %q", c.name, m, got, c.want, c.wantNa)
		}
	}
}

func TestCopyIs(t *testing.T) {
	inglis := CopyID{ASIN: "B0099RKRTY", Edition: "B0099RKRTY", Narrator: "Rob Inglis"}
	if inglis.Is("1705047572", []string{"Andy Serkis"}) {
		t.Fatal("an Inglis copy counted as the Serkis edition")
	}
	if !inglis.Is("B0099RKRTY", nil) || !inglis.Is("B0OTHERUK0", []string{"Rob Inglis"}) {
		t.Fatal("same edition or same narrator should count")
	}
	unmatched := CopyID{ASIN: "1705047572", Narrator: ""}
	if !unmatched.Is("1705047572", []string{"Andy Serkis"}) {
		t.Fatal("label edition should count when the audio isn't matched yet")
	}
}

// A copy without chapters whose Audible chapter list fits the audio is
// marked as fixable; one whose list doesn't fit isn't.
func TestCheckChapters(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			for _, it := range []struct {
				ref, asin string
				sec       int
			}{{"Andy Weir/The Martian", "FITS", 39240}, {"Shelby Van Pelt/Remarkably Bright Creatures", "OTHER", 40620}} {
				if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, title, author, asin, audio_files, audio_bytes, audio_sec, audio_sec_stamp, scanned_at)
					VALUES ('disk', ?, 'x', 'y', ?, 1, 100, ?, 's', 'x')`, it.ref, it.asin, it.sec); err != nil {
					t.Fatal(err)
				}
			}
			named := func(end float64) []Chapter { // Opening Credits, then 20 named chapters
				out := []Chapter{{0, 60, "Opening Credits"}}
				step := (end - 60) / 20
				for i := 0; i < 20; i++ {
					out = append(out, Chapter{60 + float64(i)*step, 60 + float64(i+1)*step, fmt.Sprintf("Sol %d", i+1)})
				}
				return out
			}
			lc := &LengthChecker{DB: db, Root: func() string { return "/media" }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Chapters: func(context.Context, string) ([]Chapter, error) { return nil, nil }, // none
				RefChapters: func(_ context.Context, asin string) ([]Chapter, error) {
					if asin == "FITS" {
						return named(39240 + 20), nil
					}
					return named(30000), nil // another recording's length
				},
			}
			if err := lc.checkChapters(ctx); err != nil {
				t.Fatal(err)
			}
			cs, _ := DiskCopies(ctx, db)
			got := map[string]string{}
			for _, c := range cs {
				if !c.ChaptersWeak || c.ChapterCount != 0 {
					t.Errorf("%s: weak %v count %d", c.Ref, c.ChaptersWeak, c.ChapterCount)
				}
				got[c.Ref] = c.ChaptersASIN
			}
			if got["Andy Weir/The Martian"] != "FITS" || got["Shelby Van Pelt/Remarkably Bright Creatures"] != "" {
				t.Fatalf("fixable: %v", got)
			}
		})
	}
}

// The damage check runs only while it's on, once per audio stamp, and
// records where the audio breaks.
func TestCheckDamage(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			for _, ref := range []string{"Anthony Horowitz/Close to Death", "Andy Weir/Artemis"} {
				if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, title, author, audio_files, audio_bytes, audio_sec, audio_sec_stamp, scanned_at)
					VALUES ('disk', ?, 'x', 'y', 1, 100, 33151, 's1', 'x')`, ref); err != nil {
					t.Fatal(err)
				}
			}
			on, calls := false, 0
			lc := &LengthChecker{DB: db, Root: func() string { return "/media" }, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				CheckDamage: func() bool { return on },
				Damaged: func(_ context.Context, path string) (float64, error) {
					calls++
					if strings.Contains(path, "Close to Death") {
						return 400.9, nil
					}
					return -1, nil
				},
			}
			lc.checkDamage(ctx)
			if calls != 0 {
				t.Fatal("checked while off")
			}
			on = true
			lc.checkDamage(ctx)
			lc.checkDamage(ctx) // nothing changed: not checked again
			if calls != 2 {
				t.Fatalf("calls: %d", calls)
			}
			cs, _ := DiskCopies(ctx, db)
			got := map[string]int{}
			for _, c := range cs {
				got[c.Ref] = c.AudioDamage
			}
			if got["Anthony Horowitz/Close to Death"] != 400 || got["Andy Weir/Artemis"] != 0 {
				t.Fatalf("damage: %v", got)
			}
		})
	}
}

// Another reading filed under the same book but titled differently (Stephen
// Fry's "Philosopher's Stone" beside Jim Dale's "Sorcerer's Stone") is
// matched against its own editions, not called the other reading.
func TestMatchEditionsOwnTitle(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			bs := &books.Store{DB: db}
			hp := []work.Series{{Name: "Harry Potter", Sequence: "1"}}
			dale := books.Record{Item: work.Item{Title: "Harry Potter and the Sorcerer's Stone, Book 1", Authors: []string{"J.K. Rowling"}, Series: hp}, ASIN: "DALE"}
			fry := books.Record{Item: work.Item{Title: "Harry Potter and the Philosopher's Stone (Narrated by Stephen Fry)", Authors: []string{"J.K. Rowling"},
				Series: []work.Series{{Name: "Harry Potter (Narrated by Stephen Fry)", Sequence: "1"}}}, ASIN: "FRY"}
			id, err := bs.Resolve(ctx, dale)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, "INSERT INTO book_keys (key, book_id) VALUES (?, ?)", "a:jk rowling|t:harry potter and the philosophers stone|e:", id); err != nil {
				t.Fatal(err)
			}
			if got, ok, _ := bs.Lookup(ctx, fry); !ok || got != id {
				t.Fatalf("Fry's edition isn't the same book: %d %v", got, ok)
			}
			for _, c := range []struct {
				ref, title, narrator, asin string
				sec                        int
			}{
				{"J.K. Rowling/Harry Potter/Book 1", dale.Item.Title, "Jim Dale", "DALE", 29836},
				{"J.K. Rowling/Harry Potter/Book 1 (Stephen Fry)", fry.Item.Title, "Stephen Fry", "FRY", 30163},
			} {
				if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, book_id, title, author, narrator, asin, audio_files, audio_bytes, audio_sec, audio_sec_stamp, scanned_at)
					VALUES ('disk', ?, ?, ?, 'J.K. Rowling', ?, ?, 1, 100, ?, 's', 'x')`, c.ref, id, c.title, c.narrator, c.asin, c.sec); err != nil {
					t.Fatal(err)
				}
			}
			lc := &LengthChecker{DB: db, Books: bs, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
				Editions: func(_ context.Context, title, _ string) ([]Edition, error) {
					if strings.Contains(title, "Philosopher") {
						return []Edition{{ASIN: "FRY", Narrators: []string{"Stephen Fry"}, RuntimeMin: 505, Record: fry}}, nil
					}
					return []Edition{{ASIN: "DALE", Narrators: []string{"Jim Dale"}, RuntimeMin: 498, Record: dale}}, nil
				},
			}
			if err := lc.matchEditions(ctx); err != nil {
				t.Fatal(err)
			}
			rows, err := db.Query(ctx, "SELECT narrator, edition_asin, edition_match FROM library_items ORDER BY id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var n, asin, m string
				rows.Scan(&n, &asin, &m)
				if m != MatchVerified || (n == "Stephen Fry") != (asin == "FRY") {
					t.Errorf("%s: %s %s", n, asin, m)
				}
			}
		})
	}
}
