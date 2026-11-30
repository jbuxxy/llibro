package library

import (
	"context"
	"slices"
	"strings"

	"github.com/jbuxxy/llibro/internal/store"
)

// Copy is one library item as reported to the UI.
type Copy struct {
	ID          int64    `json:"id"`
	Source      string   `json:"source"` // disk | abs
	Ref         string   `json:"ref"`    // folder (disk) or item id (abs)
	BookID      int64    `json:"bookId,omitempty"`
	Title       string   `json:"title"`
	Author      string   `json:"author"`
	ASIN        string   `json:"asin,omitempty"`
	ISBN        string   `json:"isbn,omitempty"`
	AudioFiles  int      `json:"audioFiles"`
	AudioBytes  int64    `json:"audioBytes"`
	Formats     []string `json:"formats"`
	DurationSec int      `json:"durationSec"`
	AudioSec    int      `json:"audioSec,omitempty"`    // measured length of the audio
	ExpectedSec int      `json:"expectedSec,omitempty"` // Audible's runtime for the book
	AcceptedSec int      `json:"-"`                     // a length the admin said is right
	BookASIN    string   `json:"-"`                     // the edition expectedSec belongs to
	Narrator    string   `json:"narrator,omitempty"`    // what the copy's label says
	// The Audible edition the audio matched (see LengthChecker).
	EditionASIN     string `json:"editionAsin,omitempty"`
	EditionNarrator string `json:"editionNarrator,omitempty"`
	EditionSec      int    `json:"editionSec,omitempty"`
	EditionMatch    string `json:"editionMatch,omitempty"`
	EditionRegion   string `json:"editionRegion,omitempty"` // the store the edition is from, if not the home one
	// For a copy that fits no edition: the likely cause (Cause*) and why.
	LengthCause string `json:"lengthCause,omitempty"`
	LengthNote  string `json:"lengthNote,omitempty"`
	// A single-file copy's chapters: how many (-1 = not checked), whether
	// they're weak, and the Audible edition whose chapters fit instead.
	ChapterCount int    `json:"chapterCount"`
	ChaptersWeak bool   `json:"chaptersWeak,omitempty"`
	ChaptersASIN string `json:"chaptersAsin,omitempty"`
	// ChaptersExpected is how many chapters that Audible edition has;
	// ChaptersSample one of the copy's own titles ("Disc 01").
	ChaptersExpected int    `json:"chaptersExpected,omitempty"`
	ChaptersSample   string `json:"chaptersSample,omitempty"`
	// AudioDamage is where the audio stops decoding, in seconds from the
	// start (0: fine, or not checked).
	AudioDamage int      `json:"audioDamage"`
	Fingerprint string   `json:"fingerprint,omitempty"`
	Stray       []string `json:"stray,omitempty"`
}

// DuplicateGroup is one book stored more than once.
type DuplicateGroup struct {
	BookID    int64  `json:"bookId"`
	Title     string `json:"title"`
	Author    string `json:"author"`
	Identical bool   `json:"identical"` // every copy has the same fingerprint
	Copies    []Copy `json:"copies"`
}

type Problems struct {
	Duplicates []DuplicateGroup `json:"duplicates"`
	// Byte-identical audio filed under two different books: at least one of
	// those folders holds the wrong book.
	Misfiled []DuplicateGroup `json:"misfiled"`
	// Audio far longer or shorter than Audible's runtime for the book: likely
	// the wrong book, an abridged edition, or missing parts.
	WrongLength []Copy `json:"wrongLength"`
	// The label names one narrator, but the audio's length fits another
	// edition only: e.g. tagged Andy Serkis, length of the Rob Inglis reading.
	Mislabelled []Copy `json:"mislabelled"`
	Empty       []Copy `json:"empty"`     // folders with no audio
	MultiFile   []Copy `json:"multiFile"` // books not yet merged into one file
	Stray       []Copy `json:"stray"`     // ebooks and other non-audio files
}

const copyCols = `id, source, ref, COALESCE(book_id, 0), title, author, asin, isbn, audio_files, audio_bytes, audio_formats, duration_sec, fingerprint, stray_files, audio_sec,
	COALESCE((SELECT audible_sec FROM books WHERE books.id = library_items.book_id), 0),
	COALESCE((SELECT length_ok_sec FROM books WHERE books.id = library_items.book_id), 0),
	COALESCE((SELECT asin FROM books WHERE books.id = library_items.book_id), ''), narrator,
	edition_asin, edition_narrator, edition_sec, edition_match, edition_region, length_cause, length_note, chapter_count, chapters_weak, chapters_asin, chapters_expected, chapters_sample, audio_damage`

func scanCopies(ctx context.Context, db *store.DB, where string, args ...any) ([]Copy, error) {
	rows, err := db.Query(ctx, "SELECT "+copyCols+" FROM library_items "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Copy
	for rows.Next() {
		var c Copy
		var formats, stray string
		var weak int
		if err := rows.Scan(&c.ID, &c.Source, &c.Ref, &c.BookID, &c.Title, &c.Author, &c.ASIN, &c.ISBN,
			&c.AudioFiles, &c.AudioBytes, &formats, &c.DurationSec, &c.Fingerprint, &stray, &c.AudioSec, &c.ExpectedSec, &c.AcceptedSec, &c.BookASIN, &c.Narrator, &c.EditionASIN, &c.EditionNarrator, &c.EditionSec, &c.EditionMatch, &c.EditionRegion, &c.LengthCause, &c.LengthNote, &c.ChapterCount, &weak, &c.ChaptersASIN, &c.ChaptersExpected, &c.ChaptersSample, &c.AudioDamage); err != nil {
			return nil, err
		}
		c.ChaptersWeak = weak != 0
		c.Formats = splitNonEmpty(formats, ",")
		c.Stray = splitNonEmpty(stray, "\x1f")
		out = append(out, c)
	}
	return out, rows.Err()
}

func splitNonEmpty(s, sep string) []string {
	if s == "" {
		return []string{}
	}
	return strings.Split(s, sep)
}

// DiskCopies lists every measured library folder with audio.
func DiskCopies(ctx context.Context, db *store.DB) ([]Copy, error) {
	return scanCopies(ctx, db, "WHERE source = 'disk' AND audio_files > 0 AND audio_sec > 0 ORDER BY author, title, ref")
}

// FindProblems reports duplicates, empty folders, unmerged books and stray
// files. Duplicates count disk copies with audio; when the disk isn't
// scanned (library only reachable through ABS), ABS items are used instead.
func FindProblems(ctx context.Context, db *store.DB) (Problems, error) {
	p := Problems{Duplicates: []DuplicateGroup{}, Misfiled: []DuplicateGroup{}, WrongLength: []Copy{}, Mislabelled: []Copy{}}
	src := "disk"
	var n int
	if err := db.QueryRow(ctx, "SELECT count(*) FROM library_items WHERE source = 'disk'").Scan(&n); err != nil {
		return p, err
	}
	if n == 0 {
		src = "abs"
	}
	// One read; everything below is grouping in memory.
	all, err := scanCopies(ctx, db, "WHERE source = ? ORDER BY author, title, ref", src)
	if err != nil {
		return p, err
	}
	var withAudio []Copy
	for _, c := range all {
		if src == "abs" {
			c.AudioSec = c.DurationSec // ABS measures the audio itself
		}
		if c.AudioFiles > 0 {
			withAudio = append(withAudio, c)
		}
	}

	// Same book twice, or byte-identical files filed under different books.
	// Copies of one book by different narrators are versions, not
	// duplicates: group by book and narrator.
	type versionKey struct {
		book     int64
		narrator string
	}
	byBook := map[versionKey][]Copy{}
	byPrint := map[string][]Copy{}
	for _, c := range withAudio {
		if c.BookID != 0 {
			k := versionKey{c.BookID, lastName(c.TrueNarrator())}
			byBook[k] = append(byBook[k], c)
		}
		if c.Fingerprint != "" {
			byPrint[c.Fingerprint] = append(byPrint[c.Fingerprint], c)
		}
	}
	// Identical audio under different books first: those copies are misfiled,
	// and listing them again as plain duplicates would only confuse.
	misfiled := map[int64]bool{}
	for _, cs := range byPrint {
		if len(cs) < 2 || !slices.ContainsFunc(cs[1:], func(c Copy) bool { return c.BookID != cs[0].BookID }) {
			continue
		}
		p.Misfiled = append(p.Misfiled, group(cs[0].BookID, cs))
		for _, c := range cs {
			misfiled[c.ID] = true
		}
	}
	// A copy of the wrong length is reported on its own, not as a duplicate:
	// keeping "the best copy" could otherwise keep the wrong book.
	for _, c := range withAudio {
		switch {
		case misfiled[c.ID]:
		case wrongLength(c):
			p.WrongLength = append(p.WrongLength, c)
			misfiled[c.ID] = true
		case c.EditionMatch == MatchMislabelled:
			p.Mislabelled = append(p.Mislabelled, c) // still counts as a copy: not excluded from duplicates
		}
	}
	for k, cs := range byBook {
		cs = slices.DeleteFunc(slices.Clone(cs), func(c Copy) bool { return misfiled[c.ID] })
		if len(cs) > 1 {
			p.Duplicates = append(p.Duplicates, group(k.book, cs))
		}
	}
	byName := func(a, b DuplicateGroup) int { return strings.Compare(a.Author+a.Title, b.Author+b.Title) }
	slices.SortFunc(p.Duplicates, byName)
	slices.SortFunc(p.Misfiled, byName)

	if src == "disk" {
		byRef := slices.Clone(all)
		slices.SortFunc(byRef, func(a, b Copy) int { return strings.Compare(a.Ref, b.Ref) })
		for _, c := range byRef {
			switch {
			case c.AudioFiles == 0:
				p.Empty = append(p.Empty, c)
			case c.AudioFiles > 1:
				p.MultiFile = append(p.MultiFile, c)
			}
			if len(c.Stray) > 0 {
				p.Stray = append(p.Stray, c)
			}
		}
	}
	for _, s := range []*[]Copy{&p.Empty, &p.MultiFile, &p.Stray} {
		if *s == nil {
			*s = []Copy{}
		}
	}
	return p, nil
}

func group(bookID int64, cs []Copy) DuplicateGroup {
	g := DuplicateGroup{BookID: bookID, Title: cs[0].Title, Author: cs[0].Author, Copies: cs, Identical: true}
	for _, c := range cs[1:] {
		if c.Fingerprint == "" || c.Fingerprint != cs[0].Fingerprint {
			g.Identical = false
		}
	}
	return g
}

// InLibrary returns which of the given books have at least one copy with audio.
func InLibrary(ctx context.Context, db *store.DB, bookIDs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	ids := slices.DeleteFunc(slices.Clone(bookIDs), func(id int64) bool { return id == 0 })
	if len(ids) == 0 {
		return out, nil
	}
	in, args := store.In(ids)
	rows, err := db.Query(ctx, "SELECT DISTINCT book_id FROM library_items WHERE audio_files > 0 AND book_id IN ("+in+")", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// TrueNarrator is who reads this copy: the matched edition's narrator when
// the audio was identified by length, otherwise the label.
func (c Copy) TrueNarrator() string {
	if (c.EditionMatch == MatchVerified || c.EditionMatch == MatchMislabelled) && c.EditionNarrator != "" {
		return c.EditionNarrator
	}
	return c.Narrator
}

// CopyID is what identifies one library copy's edition.
type CopyID struct {
	ASIN     string // the label's edition
	Edition  string // the edition its audio matched, if any
	Narrator string // who reads it (matched, else the label)
}

// Is reports whether this copy is the given edition: same edition ID, or
// read by one of narrators.
func (c CopyID) Is(asin string, narrators []string) bool {
	if asin != "" {
		ed := c.Edition
		if ed == "" {
			ed = c.ASIN
		}
		if strings.EqualFold(ed, asin) {
			return true
		}
	}
	// Same narrator, another edition of it (UK vs US release): same version.
	return slices.ContainsFunc(narrators, func(n string) bool { return sameNarrator(c.Narrator, n) })
}

// CopiesOf lists the library copies (with audio) of the given books.
func CopiesOf(ctx context.Context, db *store.DB, bookIDs []int64) (map[int64][]CopyID, error) {
	out := map[int64][]CopyID{}
	ids := slices.DeleteFunc(slices.Clone(bookIDs), func(id int64) bool { return id == 0 })
	if len(ids) == 0 {
		return out, nil
	}
	in, args := store.In(ids)
	rows, err := db.Query(ctx, `SELECT book_id, asin, edition_asin, edition_match, edition_narrator, narrator FROM library_items
		WHERE audio_files > 0 AND book_id IN (`+in+`) AND source = CASE WHEN EXISTS (SELECT 1 FROM library_items WHERE source = 'disk') THEN 'disk' ELSE 'abs' END`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var asin, ed, match, edNarr, narr string
		if err := rows.Scan(&id, &asin, &ed, &match, &edNarr, &narr); err != nil {
			return nil, err
		}
		c := CopyID{ASIN: asin, Narrator: narr}
		if match == MatchVerified || match == MatchMislabelled {
			c.Edition = ed
			if edNarr != "" {
				c.Narrator = edNarr
			}
		}
		out[id] = append(out[id], c)
	}
	return out, rows.Err()
}
