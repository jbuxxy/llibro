package process

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/audible"
)

func book(asin, title string, min int, seq float64) Candidate {
	return Candidate{Product: audible.Product{ASIN: asin, Title: title, RuntimeMin: min, Narrators: []string{"Andy Serkis"}}, Seq: seq}
}

// The Serkis set: The Hobbit, then the three Lord of the Rings books, one
// m4b with chapters every ~25 minutes and a named chapter at each book.
func serkisCuts(named bool) (float64, []Cut) {
	lengths := []float64{625, 1358, 1246, 1312} // minutes, as Audible lists them
	titles := []string{"The Hobbit", "The Fellowship of the Ring", "The Two Towers", "The Return of the King"}
	var cuts []Cut
	pos := 0.0
	for i, l := range lengths {
		start := pos
		label := "Chapter 1"
		if named {
			label = titles[i] + ": Chapter 1"
		}
		if i > 0 {
			cuts = append(cuts, Cut{At: start, Label: label})
		} else {
			cuts = append(cuts, Cut{At: 0.001, Label: label})
		}
		for t := start + 1500; t < start+l*60-60; t += 1500 {
			cuts = append(cuts, Cut{At: t, Label: "Chapter"})
		}
		pos += l*60 + 45 // rips add a little
	}
	return pos, cuts
}

func TestPlanSplitSerkis(t *testing.T) {
	books := []Candidate{
		book("1705047572", "The Fellowship of the Ring", 1358, 1),
		book("1705047580", "The Two Towers", 1246, 2),
		book("1705047599", "The Return of the King", 1312, 3),
		book("1705009050", "The Hobbit", 625, 0),
		book("XXXXXXXXXX", "The Silmarillion", 1000, 0), // not in the download
	}
	total, cuts := serkisCuts(true)
	segs, err := PlanSplit(total, cuts, books)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range segs {
		got = append(got, s.Book.Product.Title)
	}
	if strings.Join(got, "|") != "The Hobbit|The Fellowship of the Ring|The Two Towers|The Return of the King" {
		t.Fatalf("segments: %v", got)
	}
	for _, s := range segs {
		if !s.Named {
			t.Errorf("%s not confirmed by its chapter name", s.Book.Product.Title)
		}
	}
}

func TestPlanSplitNeedsASecondClue(t *testing.T) {
	// LOTR only, chapters not named: series order confirms it.
	lotr := []Candidate{book("a", "The Fellowship of the Ring", 1358, 1), book("b", "The Two Towers", 1246, 2), book("c", "The Return of the King", 1312, 3)}
	total := float64(1358+1246+1312) * 60
	cuts := []Cut{{At: 1358 * 60, Label: "x"}, {At: (1358 + 1246) * 60, Label: "y"}}
	if _, err := PlanSplit(total, cuts, lotr); err != nil {
		t.Fatalf("series order should confirm: %v", err)
	}
	// No names and no series order: refused.
	loose := []Candidate{book("a", "Alpha", 600, 0), book("b", "Beta", 700, 0)}
	if _, err := PlanSplit(1300*60, []Cut{{At: 600 * 60, Label: "Part 2"}}, loose); err == nil {
		t.Fatal("split without a second clue")
	}
	// Lengths that don't add up: refused.
	if _, err := PlanSplit(5000*60, cuts, lotr); err == nil {
		t.Fatal("split when the lengths don't add up")
	}
}

// The real Serkis Lord of the Rings download: three m4b files named after
// their books but sorted by name (Fellowship, Return, Two Towers), with
// chapters every 40 minutes. Two shorter books by the author happen to fit
// between chapters of the last file; the split must still follow the files
// that name the books rather than prefer the split with more pieces, or
// cut at a closing chapter that's nearer the Audible length.
func TestPlanSplitPrefersNamedFiles(t *testing.T) {
	dir := "The_Lord_of_the_Rings_J_R_R_Tolkien "
	files := []struct {
		name string
		min  float64
	}{
		{"The Fellowship of the Ring Lord of the Rings, Book 1", 1358},
		{"The Return of the King Lord of the Rings, Book 3", 1312},
		{"The Two Towers Lord of the Rings, Book 2", 1246},
	}
	var cuts []Cut
	pos := 0.0
	for _, f := range files {
		cuts = append(cuts, Cut{At: pos, Label: dir + f.name, File: true})
		for t := pos + 2400; t < pos+f.min*60-60; t += 2400 {
			cuts = append(cuts, Cut{At: t, Label: "Chapter"})
		}
		// Each file runs 45 s past Audible's length, with a closing
		// chapter just before its end: nearer the Audible length than the
		// file boundary is.
		cuts = append(cuts, Cut{At: pos + f.min*60 - 5, Label: "Closing Credits"})
		pos += f.min*60 + 45
	}
	books := []Candidate{
		book("1705047572", "The Fellowship of the Ring", 1358, 1),
		book("1705047580", "The Two Towers", 1246, 2),
		book("1705047599", "The Return of the King", 1312, 3),
		book("AAAAAAAAAA", "Unfinished Tales", 600, 0), // 15 chapters into The Two Towers…
		book("BBBBBBBBBB", "Leaf by Niggle", 646, 0),   // …and the rest of it
		book("1705009050", "The Hobbit", 625, 0),
	}
	segs, err := PlanSplit(pos, cuts, books)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range segs {
		got = append(got, s.Book.Product.Title)
	}
	if strings.Join(got, "|") != "The Fellowship of the Ring|The Return of the King|The Two Towers" {
		t.Fatalf("segments: %v", got)
	}
}

func TestExistingAuthor(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "J. R. R. Tolkien"), 0o755)
	if got := ExistingAuthor(dir, "J.R.R. Tolkien"); got != "J. R. R. Tolkien" {
		t.Fatalf("got %q", got)
	}
	if got := ExistingAuthor(dir, "Brandon Sanderson"); got != "Brandon Sanderson" {
		t.Fatalf("got %q", got)
	}
}

// A real Twilight Saga download: one book per file, plus a two-books-in-one
// "Dual Edition" file that fits no single book. Each file that names a book
// and has its length is that book; the rest are left out.
func TestPlanByFilesTwilight(t *testing.T) {
	files := []struct {
		name string
		min  float64
	}{
		{"Stephenie Meyer - Twilight Saga 04 - Breaking Dawn", 1229},
		{"Stephenie Meyer - Twilight Saga 01 - Twilight", 772},
		{"Stephenie Meyer - Twilight Saga 01 - Twilight Tenth Anniversary Life and Death Dual Edition", 1736},
		{"Stephenie Meyer - Twilight Saga 02 - New Moon", 891},
		{"Stephenie Meyer - Twilight Saga 03.5 - The Short Second Life of Bree Tanner", 250},
		{"Stephenie Meyer - Twilight Saga 03 - Eclipse", 986},
		{"Stephenie Meyer - Twilight Saga 05 - Midnight Sun", 1549},
	}
	var p Plan
	for _, f := range files {
		p.Inputs = append(p.Inputs, "/dl/Stephenie Meyer - Twilight/"+f.name+".m4b")
		p.Probes = append(p.Probes, Probe{Duration: f.min * 60})
	}
	books := []Candidate{
		book("B002VAA6ZQ", "Twilight", 771, 1),
		book("NM", "New Moon", 890, 2),
		book("EC", "Eclipse", 985, 3),
		book("BD", "Breaking Dawn", 1228, 4),
		book("BT", "The Short Second Life of Bree Tanner", 249, 3.5),
		book("MS", "Midnight Sun", 1548, 5),
		book("LD", "Life and Death: Twilight Reimagined", 900, 0),
	}
	segs := PlanByFiles(p, books, nil)
	var got []string
	for _, s := range segs {
		got = append(got, s.Book.Product.ASIN)
	}
	if strings.Join(got, " ") != "BD B002VAA6ZQ NM BT EC MS" {
		t.Fatalf("books: %v", got)
	}
	if s := segs[1]; s.Start != 1229*60 || s.End != (1229+772)*60 {
		t.Errorf("Twilight is the second file: %+v", s)
	}
	// One file isn't a collection.
	if PlanByFiles(Plan{Inputs: p.Inputs[:1], Probes: p.Probes[:1]}, books, nil) != nil {
		t.Error("planned a split of one file")
	}
}

// The Hitchhiker's box set: 310 numbered parts ("Mostly Harmless Pt 01 Of
// 68"), five books. Runs of parts are books; a book missing from the
// author's list is found by its run's name.
func TestPlanByFilesNumberedParts(t *testing.T) {
	books := []struct {
		name  string
		parts int
		min   float64
	}{
		{"Hitchhikers Guide To The Galaxy", 66, 350},
		{"Restaurant At The End Of The Universe", 59, 344},
		{"Life The Universe And Everything", 64, 380},
		{"So Long And Thanks For All The Fish", 53, 300},
		{"Mostly Harmless", 68, 410},
	}
	var p Plan
	n := 0
	for _, b := range books {
		for i := 1; i <= b.parts; i++ {
			n++
			p.Inputs = append(p.Inputs, fmt.Sprintf("/dl/HHGTTG/%03d - %s Pt %02d Of %d.mp3", n, b.name, i, b.parts))
			p.Probes = append(p.Probes, Probe{Duration: b.min * 60 / float64(b.parts)})
		}
	}
	known := []Candidate{book("B1", "The Hitchhiker's Guide to the Galaxy", 351, 1), book("B2", "The Restaurant at the End of the Universe", 345, 2)}
	lookup := func(name string) []Candidate {
		switch {
		case strings.Contains(name, "life"):
			return []Candidate{book("CARNELL", "Life the Universe and Everything #2", 30, 2), book("B3", "Life, the Universe and Everything", 381, 3)}
		case strings.Contains(name, "fish"):
			return []Candidate{book("B4", "So Long, and Thanks for All the Fish", 299, 4)}
		case strings.Contains(name, "harmless"):
			return []Candidate{book("B5", "Mostly Harmless", 412, 5)}
		}
		return nil
	}
	var got []string
	for _, s := range PlanByFiles(p, known, lookup) {
		got = append(got, s.Book.Product.ASIN)
	}
	if strings.Join(got, " ") != "B1 B2 B3 B4 B5" {
		t.Fatalf("books: %v", got)
	}
}

// The Stephen Fry Harry Potter set: one MP3 per chapter in a folder per
// book. Audible also lists Jim Dale's readings and the companion books, and
// many of them fit somewhere along 200 chapter files; the split must follow
// the folders, and pick Fry's reading where Dale's fits nearly as well.
func TestPlanSplitFryHarryPotter(t *testing.T) {
	titles := []string{"Philosopher's Stone", "Chamber of Secrets", "Prisoner of Azkaban", "Goblet of Fire", "Order of the Phoenix", "Half-Blood Prince", "Deathly Hallows"}
	fry := []int{505, 583, 723, 1254, 1741, 1231, 1439}
	dale := []int{498, 542, 709, 1236, 1588, 1112, 1296}
	chapters := []int{17, 18, 22, 37, 38, 30, 37}
	var cuts []Cut
	pos := 0.0
	for i, title := range titles {
		folder := fmt.Sprintf("Book %02d - Harry Potter and the %s", i+1, title)
		each := float64(fry[i]*60) / float64(chapters[i])
		for c := range chapters[i] {
			cuts = append(cuts, Cut{At: pos, Label: fmt.Sprintf("%s Chapter %02d - Something Happens", folder, c+1), File: true})
			pos += each
		}
	}
	var books []Candidate
	for i, title := range titles {
		books = append(books, book(fmt.Sprintf("F%d", i), "Harry Potter and the "+title+" (Narrated by Stephen Fry)", fry[i], float64(i+1)))
	}
	for i, title := range titles {
		if i == 0 {
			title = "Sorcerer's Stone"
		}
		books = append(books, book(fmt.Sprintf("D%d", i), fmt.Sprintf("Harry Potter and the %s, Book %d", title, i+1), dale[i], float64(i+1)))
	}
	books = append(books, book("Q", "Quidditch Through the Ages", 186, 0), book("B", "Fantastic Beasts and Where to Find Them", 114, 0), book("T", "The Tales of Beedle the Bard", 104, 0))
	segs, err := PlanSplit(pos, cuts, books)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range segs {
		got = append(got, s.Book.Product.ASIN)
	}
	if want := "F0 F1 F2 F3 F4 F5 F6"; strings.Join(got, " ") != want {
		t.Errorf("split into %v, want %s", got, want)
	}
}

// A How to Train Your Dragon box set: a folder per book, CD folders inside
// some, and files that often don't name the book ("01 - a1.mp3",
// "1.01. CD Track 01.mp3"). The folders are the books.
func TestPlanByFilesBookFolders(t *testing.T) {
	type f struct {
		path string
		min  float64
	}
	files := []f{
		{"1 How To Train Your Dragon (2003)/CD1/Cressida Cowell - How To Train Your Dragon - Track 01.mp3", 100},
		{"1 How To Train Your Dragon (2003)/CD2/Cressida Cowell - How To Train Your Dragon - Track 01.mp3", 109},
		{"2 How to Be a Pirate (2004)/CD1/01 - a1.mp3", 90},
		{"2 How to Be a Pirate (2004)/CD2/02 - a2.mp3", 83},
		{"6 A Hero's Guide to Deadly Dragons (2008)/1.01. CD Track 01.mp3", 80},
		{"6 A Hero's Guide to Deadly Dragons (2008)/1.02. CD Track 02.mp3", 77},
	}
	var p Plan
	for _, x := range files {
		p.Inputs = append(p.Inputs, "/dl/How To Train Your Dragon by Cressida Cowell/"+x.path)
		p.Probes = append(p.Probes, Probe{Duration: x.min * 60})
	}
	books := []Candidate{
		// Audible's titles: the series name, then the book after a colon.
		book("B1", "How to Train Your Dragon", 210, 1),
		book("B2", "How to Train Your Dragon: How to Be a Pirate", 174, 2),
		book("B6", "A How to Train Your Dragon: A Hero's Guide to Deadly Dragons", 160, 6),
	}
	var got []string
	for _, s := range PlanByFiles(p, books, nil) {
		got = append(got, s.Book.Product.ASIN)
	}
	if strings.Join(got, " ") != "B1 B2 B6" {
		t.Fatalf("books: %v", got)
	}
}

func TestBookFoldersNeedsTwoFolders(t *testing.T) {
	flat := bookFolders([]string{"/dl/Set/a.mp3", "/dl/Set/b.mp3"})
	one := bookFolders([]string{"/dl/Set/Book/CD1/a.mp3", "/dl/Set/Book/CD2/b.mp3"})
	for _, got := range append(flat, one...) {
		if got != "" {
			t.Fatalf("want no book folders, got %q", got)
		}
	}
}
