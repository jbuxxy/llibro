package indexer

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/work"
)

func fixture(t *testing.T, name string) []Release {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	rs, err := parseProwlarr(b, Config{Name: "Prowlarr", Priority: 25})
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

func verdicts(t *testing.T, tgt Target, rs []Release) map[string]Verdict {
	out := map[string]Verdict{}
	for _, r := range rs {
		v := Evaluate(tgt, r)
		out[r.Title+"|"+itoa(r.Size)] = v
		t.Logf("%-8s %3d %4dkbps %-6s %s", map[bool]string{true: "REJECT", false: "ok"}[v.Reject != ""], v.Score, v.Kbps, r.Protocol, r.Title+"  "+v.Reject)
	}
	return out
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// Real Prowlarr results for Theodore Rex (captured 2026-11-26).
func TestTheodoreRex(t *testing.T) {
	tgt := Target{Title: "Theodore Rex", Authors: []string{"Edmund Morris"}, Series: []work.Series{{Name: "Theodore Roosevelt", Sequence: "2"}}, RuntimeMin: 1547, Language: "english"}
	rs := fixture(t, "Theodore_Rex_Edmund_Morris.json")
	vs := verdicts(t, tgt, rs)
	ok, rejected := 0, 0
	var best Verdict
	for _, v := range vs {
		if v.Reject == "" {
			ok++
			if v.Score > best.Score {
				best = v
			}
		} else {
			rejected++
		}
	}
	// The 74 MB and 252 MB "64 Kbps" uploads can't hold a 26-hour book.
	for _, v := range vs {
		if v.Size < 300<<20 && v.Reject == "" {
			t.Errorf("kept a release too small for the book: %s (%d MiB)", v.Title, v.Size>>20)
		}
	}
	if ok == 0 || rejected < 2 {
		t.Fatalf("ok=%d rejected=%d", ok, rejected)
	}
	// The one shown to be this recording (its size at its stated 32 kbps is
	// the book's length) beats the rest, usenet included.
	if !strings.Contains(best.Title, "32 Kbps") || !strings.Contains(best.Note, "fits") {
		t.Errorf("best = %s %q (%s), want the length-confirmed one", best.Protocol, best.Title, best.Note)
	}
	// HTML entities decoded.
	for _, r := range rs {
		if strings.Contains(r.Title, "&039;") || strings.Contains(r.Title, "&#") {
			t.Errorf("undecoded title %q", r.Title)
		}
	}
}

func TestFearTheFuture(t *testing.T) {
	tgt := Target{Title: "Fear The Future", Authors: []string{"Stephen Moss"}, Series: []work.Series{{Name: "The Fear Saga", Sequence: "3"}}, RuntimeMin: 1225}
	for _, v := range verdicts(t, tgt, fixture(t, "Fear_the_Future_Stephen_Moss.json")) {
		if v.Reject != "" {
			t.Errorf("rejected a good release %q: %s", v.Title, v.Reject)
		}
	}
	// Book 2 of the same series must be refused.
	tgt.Title, tgt.Series = "Fear the Survivors", []work.Series{{Name: "The Fear Saga", Sequence: "2"}}
	v := Evaluate(tgt, Release{Title: "Fear the Survivors: The Fear Saga, Book 3 - Stephen Moss [MP3]", Size: 500 << 20, Protocol: "usenet"})
	if !strings.Contains(v.Reject, "different book") {
		t.Errorf("wrong series number accepted: %+v", v)
	}
}

func TestRules(t *testing.T) {
	base := Target{Title: "The Twist of a Knife", Authors: []string{"Anthony Horowitz"}, Series: []work.Series{{Name: "A Hawthorne and Horowitz Mystery", Sequence: "4"}}, RuntimeMin: 511, Language: "english"}
	size := int64(300 << 20)
	cases := []struct {
		title  string
		reject string // substring; "" = accepted
	}{
		{"The Twist of a Knife: A Novel (Hawthorne and Horowitz Mystery #4) - Anthony Horowitz [MP3]", ""},
		{"Anthony Horowitz - The Twist of a Knife (2022) m4b", ""},
		{"The Twist of a Knife - Anthony Horowitz.epub", "ebook"},
		{"The Twist of a Knife - Anthony Horowitz (Abridged) mp3", "abridged"},
		{"Anthony Horowitz - Die Wendung des Messers [GER] Hörbuch The Twist of a Knife", "german"},
		{"The Sentence is Death - Anthony Horowitz", "title"},
		{"The Twist of a Knife - Some Other Writer", "author"},
		{"Anthony Horowitz - The Twist of a Knife BBC Radio 4 full cast dramatisation", "full-cast"},
		{"The Twist of a Knife - Anthony Horowitz [M4B] [32 Kbps]", "too large"}, // 300 MB is ~80 kbps for 8.5 h
	}
	for _, c := range cases {
		v := Evaluate(base, Release{Title: c.title, Size: size, Protocol: "torrent", Seeders: 3})
		if c.reject == "" && v.Reject != "" || c.reject != "" && !strings.Contains(strings.ToLower(v.Reject), c.reject) {
			t.Errorf("%q: reject=%q, want %q", c.title, v.Reject, c.reject)
		}
	}
	if v := Evaluate(base, Release{Title: "Anthony Horowitz - The Twist of a Knife mp3", Size: size, Protocol: "torrent"}); v.Reject != "no seeders" {
		t.Errorf("zero seeders: %q", v.Reject)
	}
	m4b := Evaluate(base, Release{Title: "Anthony Horowitz - The Twist of a Knife m4b", Size: size, Protocol: "torrent", Seeders: 3})
	mp3 := Evaluate(base, Release{Title: "Anthony Horowitz - The Twist of a Knife mp3", Size: size, Protocol: "torrent", Seeders: 3})
	if m4b.Score <= mp3.Score {
		t.Errorf("m4b %d should beat mp3 %d", m4b.Score, mp3.Score)
	}
	// Full-cast wanted: only full-cast releases qualify.
	fc := Target{Title: "Harry Potter and the Deathly Hallows (Full-Cast Edition)", Authors: []string{"J.K. Rowling"}, Series: []work.Series{{Name: "Harry Potter (Full-Cast Editions)", Sequence: "7"}}, RuntimeMin: 1230}
	if v := Evaluate(fc, Release{Title: "J.K. Rowling - Harry Potter and the Deathly Hallows (Jim Dale) mp3", Size: 900 << 20, Protocol: "usenet"}); !strings.Contains(v.Reject, "full-cast") {
		t.Errorf("non full-cast accepted for full-cast: %q", v.Reject)
	}
	if v := Evaluate(fc, Release{Title: "J.K. Rowling - Harry Potter and the Deathly Hallows Full-Cast Edition m4b", Size: 900 << 20, Protocol: "usenet"}); v.Reject != "" {
		t.Errorf("full-cast release rejected: %q", v.Reject)
	}
}

func TestHWFWMNumbers(t *testing.T) {
	tgt := Target{Title: "He Who Fights with Monsters 11: A LitRPG Adventure", Authors: []string{"Shirtaloon", "Travis Deverell"}, Series: []work.Series{{Name: "He Who Fights with Monsters", Sequence: "11"}}, RuntimeMin: 1579}
	if v := Evaluate(tgt, Release{Title: "Shirtaloon - He Who Fights with Monsters 12 [m4b]", Size: 900 << 20, Protocol: "usenet"}); !strings.Contains(v.Reject, "different book") {
		t.Errorf("book 12 accepted for 11: %q", v.Reject)
	}
	if v := Evaluate(tgt, Release{Title: "Shirtaloon - He Who Fights with Monsters 11 [m4b]", Size: 900 << 20, Protocol: "usenet"}); v.Reject != "" {
		t.Errorf("book 11 rejected: %q", v.Reject)
	}
}

// The release that slipped through on 2026-11-26: The Hobbit bundled with
// The Lord of the Rings.
func TestCollections(t *testing.T) {
	base := Target{Title: "The Twist of a Knife", Authors: []string{"Anthony Horowitz"}, Series: []work.Series{{Name: "A Hawthorne and Horowitz Mystery", Sequence: "4"}}, RuntimeMin: 511, Language: "english"}
	single := Evaluate(base, Release{Title: "Anthony Horowitz - The Twist of a Knife [M4B]", Size: 300 << 20, Protocol: "torrent", Seeders: 1})
	for _, title := range []string{
		"The Twist of a Knife + The Sentence Is Death - Anthony Horowitz [M4B]",
		"Hawthorne and Horowitz Mystery Books 1-4 (The Twist of a Knife) - Anthony Horowitz",
		"Anthony Horowitz - A Hawthorne and Horowitz Mystery Collection mp3", // named for the series
	} {
		v := Evaluate(base, Release{Title: title, Size: 2 << 30, Protocol: "torrent", Seeders: 40})
		if v.Reject != "" || !v.Collection {
			t.Errorf("%q: should be a usable collection: %+v", title, v)
		}
		if v.Score >= single.Score {
			t.Errorf("%q: collection %d should rank below a single book %d", title, v.Score, single.Score)
		}
	}
}

func TestHobbitBundle(t *testing.T) {
	tgt := Target{Title: "The Hobbit", Authors: []string{"J. R. R. Tolkien"}, RuntimeMin: 622, Language: "english"}
	v := Evaluate(tgt, Release{Title: "The Hobbit + The Lord of the Rings Trilogy Audiobooks, Chapterized - J. R. R. Tolkien (Andy Serkis) [M4B]",
		Size: 3 << 30, Protocol: "torrent", Seeders: 40})
	if v.Reject != "" || !v.Collection {
		t.Fatalf("bundle should be a usable collection: %+v", v)
	}
	ok := Evaluate(tgt, Release{Title: "The Hobbit, 2020 HarperCollins (Andy Serkis) - J. R. R. Tolkien [M4B] [128 Kbps]",
		Size: 600 << 20, Protocol: "torrent", Seeders: 40})
	if ok.Reject != "" {
		t.Fatalf("single book rejected: %q", ok.Reject)
	}
	// A box set that is what was asked for is fine.
	box := Target{Title: "The Lord of the Rings Collection", Authors: []string{"J. R. R. Tolkien"}, RuntimeMin: 3200, Language: "english"}
	if v := Evaluate(box, Release{Title: "The Lord of the Rings Collection - J. R. R. Tolkien [M4B]", Size: 2 << 30, Protocol: "torrent", Seeders: 5}); v.Reject != "" {
		t.Fatalf("wanted collection rejected: %q", v.Reject)
	}
}

// A version request only takes releases read by that narrator; any search
// prefers them.
func TestNarrator(t *testing.T) {
	tgt := Target{Title: "The Fellowship of the Ring", Authors: []string{"J. R. R. Tolkien"}, Narrators: []string{"Andy Serkis"},
		Series: []work.Series{{Name: "The Lord of the Rings", Sequence: "1"}}, RuntimeMin: 1355, Language: "english"}
	inglis := Release{Title: "J. R. R. Tolkien - The Fellowship of the Ring (Rob Inglis) [M4B]", Size: 700 << 20, Protocol: "torrent", Seeders: 30}
	serkis := Release{Title: "J. R. R. Tolkien - The Fellowship of the Ring (Andy Serkis) [M4B]", Size: 700 << 20, Protocol: "torrent", Seeders: 10}
	if a, b := Evaluate(tgt, serkis), Evaluate(tgt, inglis); a.Reject != "" || b.Reject != "" || a.Score <= b.Score {
		t.Fatalf("serkis %+v should beat inglis %+v", a, b)
	}
	tgt.NeedNarrator = true
	if v := Evaluate(tgt, inglis); !strings.Contains(v.Reject, "narrator") {
		t.Fatalf("wrong narration accepted for a version request: %q", v.Reject)
	}
}

func TestGermanTitleWithoutTag(t *testing.T) {
	tgt := Target{Title: "The Fellowship of the Ring", Authors: []string{"J. R. R. Tolkien"}, RuntimeMin: 1358, Language: "english"}
	v := Evaluate(tgt, Release{Title: "Der Herr der Ringe - Die Gefährten (The Fellowship of the Ring) - J.R.R. Tolkien [MP3]", Size: 1200 << 20, Protocol: "torrent", Seeders: 1})
	if !strings.Contains(v.Reject, "german") {
		t.Fatalf("German edition accepted: %+v", v)
	}
	if v := Evaluate(tgt, Release{Title: "J.R.R. Tolkien - The Fellowship of the Ring [M4B]", Size: 700 << 20, Protocol: "torrent", Seeders: 1}); v.Reject != "" {
		t.Fatalf("English rejected: %q", v.Reject)
	}
}

// The whole series in one release, named only for the series.
func TestSeriesNamedCollection(t *testing.T) {
	tgt := Target{Title: "The Fellowship of the Ring", Authors: []string{"J.R.R. Tolkien"}, Narrators: []string{"Andy Serkis"}, NeedNarrator: true,
		Series: []work.Series{{Name: "The Lord of the Rings", Sequence: "1"}}, RuntimeMin: 1358, Language: "english"}
	big := Evaluate(tgt, Release{Title: "The Lord of the Rings - Andy Serkis", Size: 4050 << 20, Protocol: "usenet"})
	if big.Reject != "" || !big.Collection {
		t.Fatalf("series release should be a collection: %+v", big)
	}
	// Small, so it's one book of the series (another one): not this book.
	small := Evaluate(tgt, Release{Title: "The Lord of the Rings - Andy Serkis", Size: 700 << 20, Protocol: "usenet"})
	if small.Reject == "" {
		t.Fatalf("one-book-sized series release accepted: %+v", small)
	}
}

// A version request (Maslany's Hunger Games, McCormick's in the library):
// releases rarely name the narrator, so the length decides.
func TestVersionByLength(t *testing.T) {
	tg := Target{Title: "The Hunger Games", Authors: []string{"Suzanne Collins"}, RuntimeMin: 635, Language: "english",
		Narrators: []string{"Tatiana Maslany"}, NeedNarrator: true, Have: []Held{{Narrator: "Carolyn McCormick", RuntimeMin: 671}}}
	rel := func(title string, size int64) Release {
		return Release{Title: title, Size: size, Seeders: 10, Protocol: "torrent", Indexer: "x", GUID: title}
	}
	for _, c := range []struct {
		title      string
		size       int64
		wantReject string // substring; "" = usable
		wantNote   string
	}{
		{"Suzanne Collins - The Hunger Games (Tatiana Maslany) m4b", 300 << 20, "", ""},
		{"Suzanne Collins - The Hunger Games 10h 35m m4b", 300 << 20, "", "fits the version you asked for"},
		{"Suzanne Collins - The Hunger Games 11h 11m m4b", 300 << 20, "the version you already have", ""},
		{"Suzanne Collins - The Hunger Games 64kbps", 64 * 1000 * 671 * 60 / 8, "the version you already have", ""},
		{"Suzanne Collins - The Hunger Games 64kbps", 64 * 1000 * 635 * 60 / 8, "", "fits the version you asked for"},
		{"Suzanne Collins - The Hunger Games 7h 02m", 300 << 20, "isn't the version you asked for", ""},
		{"The Hunger Games - Suzanne Collins - read by Carolyn McCormick", 300 << 20, "names Carolyn McCormick", ""},
		{"Suzanne Collins - The Hunger Games", 300 << 20, "", "Narrator not named"},
	} {
		v := Evaluate(tg, rel(c.title, c.size))
		if c.wantReject == "" && v.Reject != "" || c.wantReject != "" && !strings.Contains(v.Reject, c.wantReject) {
			t.Errorf("%s: reject %q, want %q", c.title, v.Reject, c.wantReject)
		}
		if !strings.Contains(v.Note, c.wantNote) {
			t.Errorf("%s: note %q, want %q", c.title, v.Note, c.wantNote)
		}
	}
	// Named narrator ranks above an unconfirmed one.
	named := Evaluate(tg, rel("Suzanne Collins - The Hunger Games (Tatiana Maslany) m4b", 300<<20))
	unsure := Evaluate(tg, rel("Suzanne Collins - The Hunger Games m4b", 300<<20))
	if named.Score <= unsure.Score {
		t.Errorf("named %d should beat unconfirmed %d", named.Score, unsure.Score)
	}
}

// Identity outranks format, seeders and indexer: a release shown to be the
// recording asked for comes first.
func TestIdentityFirst(t *testing.T) {
	tg := Target{Title: "Project Hail Mary", Authors: []string{"Andy Weir"}, RuntimeMin: 970, Language: "english", Narrators: []string{"Ray Porter"}}
	size := int64(64 * 1000 * 970 * 60 / 8)
	ev := func(title string, seeders, priority int) Verdict {
		return Evaluate(tg, Release{Title: title, Size: size, Seeders: seeders, Protocol: "torrent", Priority: priority})
	}
	both := ev("Andy Weir - Project Hail Mary (Ray Porter) [MP3] 64kbps", 2, 50)
	named := ev("Andy Weir - Project Hail Mary (Ray Porter) [MP3]", 2, 50)
	length := ev("Andy Weir - Project Hail Mary [MP3] 64kbps", 2, 50)
	plain := ev("Andy Weir - Project Hail Mary [M4B]", 50, 1)
	other := ev("Andy Weir - Project Hail Mary [M4B] 12h 10m", 50, 1)
	for _, v := range []Verdict{both, named, length, plain, other} {
		if v.Reject != "" {
			t.Fatalf("%s rejected: %s", v.Title, v.Reject)
		}
	}
	if !(both.Score > named.Score && named.Score > plain.Score && length.Score > plain.Score && plain.Score > other.Score) {
		t.Errorf("order: both %d, named %d, length %d, plain m4b %d, other edition %d", both.Score, named.Score, length.Score, plain.Score, other.Score)
	}
	if !strings.Contains(other.Note, "another edition") || !strings.Contains(both.Note, "fits") {
		t.Errorf("notes: %q / %q", other.Note, both.Note)
	}
}

func TestFixLinks(t *testing.T) {
	r := fixLinks(Release{MagnetURL: "http://prowlarr:9696/4/download?link=x",
		GUID: "magnet:?xt=urn:btih:09F8C342D4A492421BA61BD25AC5AC62C18B25E4&dn=x"})
	if r.DownloadURL != "http://prowlarr:9696/4/download?link=x" || r.MagnetURL != r.GUID || r.InfoHash != "09f8c342d4a492421ba61bd25ac5ac62c18b25e4" {
		t.Fatalf("%+v", r)
	}
}

// Real release names for a narration asked for by name, book 1 of a series
// Audible files under another name: the book itself and whole-series sets
// qualify; other single books of the series, and other productions, don't.
func TestNarrationOfSeriesBook(t *testing.T) {
	const mb = 1 << 20
	for _, c := range []struct {
		t        Target
		accept   map[string]int64
		rejected map[string]int64
	}{
		{
			t: Target{Title: "Harry Potter and the Sorcerer's Stone, Book 1", Authors: []string{"J.K. Rowling"}, Narrators: []string{"Jim Dale"},
				Series: []work.Series{{Name: "Wizarding World Collection", Sequence: "1"}}, RuntimeMin: 498, Language: "english", NeedNarrator: true},
			accept: map[string]int64{
				`Harry Potter and The Sorcerer\'s Stone Audiobook by Jim Dale`:                      682 * mb,
				"Harry Potter 1-7 Read by Jim Dale Enhanced Edition - J.K. Rowling [M4B] [64 Kbps]": 3010 * mb,
				"Harry Potter Audio Books 1-7; Read by Jim Dale [MP3]":                              1206 * mb,
				"Complete Harry Potter Audiobook by Jim Dale [MP3 128kbps Stereo]":                  6398 * mb,
			},
			rejected: map[string]int64{
				"Harry Potter - Half Blood Prince - MP3 128k - Jim Dale":                      1014 * mb,
				"J K Rowling - Harry Potter and the Deathly Hallows - Jim Dale":               980 * mb,
				"Harry Potter and the Sorcerers Stone [Full-Cast Edition] EAC3-Atmos 6ch-J.K": 2867 * mb,
			},
		},
		{
			t: Target{Title: "Harry Potter and the Philosopher's Stone, Book 1", Authors: []string{"J.K. Rowling"}, Narrators: []string{"Stephen Fry"},
				Series: []work.Series{{Name: "Harry Potter", Sequence: "1"}, {Name: "Wizarding World", Sequence: "1"}}, RuntimeMin: 505, Language: "english", NeedNarrator: true},
			accept: map[string]int64{
				"Harry Potter and the Philosophers Stone by Stephen Fry":                                                                           388 * mb,
				"Harry Potter (by J.K. Rowling) - The Complete Story (read by Stephen Fry) [V0] Book 1 - Harry Potter and the Philosopher's Stone": 697 * mb,
				"Harry Potter 1-7 UK Pottermore Collection reader Stephen Fry m4b":                                                                 3477 * mb,
			},
			rejected: map[string]int64{
				"Harry.Potter.by.J.K.Rowling-The.Complete.Story.read.by.Stephen.Fry.[V0].Book.7-Harry.Potter.and.the.Deathly.Hallows": 1968 * mb,
				"Harry Potter and the Deathly Hallows - m4b - Stephen Fry":                                                            676 * mb,
				"Harry Potter and the Deathly Hallows read by Stephen Fry":                                                            990 * mb,
				"Harry Potter and the philosophers stone read by Peter Knight":                                                        229 * mb,
			},
		},
	} {
		m := newMatcher(c.t)
		for name, size := range c.accept {
			if v := m.evaluate(Release{Title: name, Size: size, Protocol: "torrent", Seeders: 5}); v.Reject != "" {
				t.Errorf("%s: rejected %q: %s", c.t.Narrators[0], name, v.Reject)
			}
		}
		for name, size := range c.rejected {
			if v := m.evaluate(Release{Title: name, Size: size, Protocol: "torrent", Seeders: 5}); v.Reject == "" {
				t.Errorf("%s: accepted %q (score %d)", c.t.Narrators[0], name, v.Score)
			}
		}
	}
	if got := seriesNames(Target{Title: "Harry Potter and the Sorcerer's Stone, Book 1", Series: []work.Series{{Name: "Wizarding World Collection"}}}); !slices.Equal(got, []string{"Wizarding World Collection", "Harry Potter"}) {
		t.Errorf("series names: %q", got)
	}
}
