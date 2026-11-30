package library

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/work"
)

// LengthChecker gathers what the wrong-book check compares: Audible's runtime
// for every book in the library, and the real length of each folder's audio.
// (A folder's metadata.json can describe a different book than the audio it
// sits next to, so its chapter list can't be trusted for this.)
type LengthChecker struct {
	DB      *store.DB
	Root    func() string
	Measure func(ctx context.Context, path string) (float64, error) // seconds of audio
	Runtime func(ctx context.Context, asin string) (int, error)     // Audible minutes; 0 = unknown
	Pause   time.Duration                                           // between Audible lookups
	// Editions lists Audible editions for a title and author (the edition
	// match); Books checks which of them are the same book.
	Editions func(ctx context.Context, title, author string) ([]Edition, error)
	// MoreEditions searches the other stores in the same language (UK,
	// Canada, Australia for an English library): a copy bought there can be
	// a different recording or cut than the home store sells. Optional.
	MoreEditions func(ctx context.Context, title, author string) ([]Edition, error)
	// Chapters reads a folder's own chapters; RefChapters Audible's for an
	// edition. Both optional: they explain copies that fit no edition.
	Chapters    func(ctx context.Context, path string) ([]Chapter, error)
	RefChapters func(ctx context.Context, asin string) ([]Chapter, error)
	// Damaged spot-checks a folder's audio: where it stops decoding (-1:
	// fine). CheckDamage turns the check on (Settings → Library). Optional.
	Damaged     func(ctx context.Context, path string) (float64, error)
	CheckDamage func() bool
	Books       *books.Store
	Log         *slog.Logger
}

// Audible runtimes are looked up again after this long.
const recheckAfter = 30 * 24 * time.Hour

// Pass fills in what's missing. Safe to run often: unchanged folders and
// recently checked books are skipped.
func (l *LengthChecker) Pass(ctx context.Context) {
	if err := l.runtimes(ctx); err != nil && ctx.Err() == nil {
		l.Log.Warn("audible runtimes", "err", err)
	}
	if err := l.measure(ctx); err != nil && ctx.Err() == nil {
		l.Log.Warn("measuring audio", "err", err)
	}
	if err := l.matchEditions(ctx); err != nil && ctx.Err() == nil {
		l.Log.Warn("matching editions", "err", err)
	}
	if err := l.checkChapters(ctx); err != nil && ctx.Err() == nil {
		l.Log.Warn("checking chapters", "err", err)
	}
	if err := l.checkDamage(ctx); err != nil && ctx.Err() == nil {
		l.Log.Warn("checking audio for damage", "err", err)
	}
}

// checkDamage spot-checks each copy's audio once, and again when its files
// change (the measured-audio stamp), while the setting is on.
func (l *LengthChecker) checkDamage(ctx context.Context) error {
	if l.Damaged == nil || l.CheckDamage == nil || !l.CheckDamage() {
		return nil
	}
	type item struct {
		id         int64
		ref, stamp string
	}
	var todo []item
	rows, err := l.DB.Query(ctx, `SELECT id, ref, audio_sec_stamp FROM library_items
		WHERE source = 'disk' AND audio_files > 0 AND audio_sec_stamp <> '' AND damage_stamp <> audio_sec_stamp`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.ref, &it.stamp); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	root, bad := l.Root(), 0
	for _, it := range todo {
		if !l.CheckDamage() {
			return nil // turned off mid-pass
		}
		at, err := l.Damaged(ctx, filepath.Join(root, it.ref))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			l.Log.Warn("can't check audio", "folder", it.ref, "err", err)
			at = -1
		}
		stored := 0
		if at >= 0 {
			bad++
			stored = max(1, int(at))
			l.Log.Warn("audio is damaged", "folder", it.ref, "from_sec", stored)
		}
		if _, err := l.DB.Exec(ctx, "UPDATE library_items SET audio_damage = ?, damage_stamp = ? WHERE id = ?", stored, it.stamp, it.id); err != nil {
			return err
		}
	}
	if len(todo) > 0 {
		l.Log.Info("audio checked for damage", "folders", len(todo), "damaged", bad)
	}
	return nil
}

func (l *LengthChecker) runtimes(ctx context.Context) error {
	cutoff := time.Now().Add(-recheckAfter).UTC().Format(time.RFC3339)
	type book struct {
		id   int64
		asin string
	}
	var todo []book
	rows, err := l.DB.Query(ctx, `SELECT DISTINCT b.id, b.asin FROM books b JOIN library_items li ON li.book_id = b.id
		WHERE li.audio_files > 0 AND b.asin <> '' AND b.audible_checked_at < ?`, cutoff)
	if err != nil {
		return err
	}
	for rows.Next() {
		var b book
		if err := rows.Scan(&b.id, &b.asin); err != nil {
			rows.Close()
			return err
		}
		todo = append(todo, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for i, b := range todo {
		if i > 0 && l.Pause > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(l.Pause):
			}
		}
		min, err := l.Runtime(ctx, b.asin)
		if err != nil {
			return fmt.Errorf("%s: %w", b.asin, err) // probably Audible being unreachable: try next pass
		}
		if _, err := l.DB.Exec(ctx, "UPDATE books SET audible_sec = ?, audible_checked_at = ? WHERE id = ?", min*60, time.Now().UTC().Format(time.RFC3339), b.id); err != nil {
			return err
		}
	}
	if len(todo) > 0 {
		l.Log.Info("audible runtimes checked", "books", len(todo))
	}
	return nil
}

// measure probes folders whose book has an Audible runtime to compare with.
func (l *LengthChecker) measure(ctx context.Context) error {
	type item struct {
		id         int64
		ref, stamp string
	}
	var todo []item
	rows, err := l.DB.Query(ctx, `SELECT li.id, li.ref, li.fingerprint_stamp, li.audio_files, li.audio_bytes, li.audio_sec_stamp
		FROM library_items li JOIN books b ON b.id = li.book_id
		WHERE li.source = 'disk' AND li.audio_files > 0`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var it item
		var fp, old string
		var n int
		var size int64
		if err := rows.Scan(&it.id, &it.ref, &fp, &n, &size, &old); err != nil {
			rows.Close()
			return err
		}
		if it.stamp = fmt.Sprintf("%d:%d:%s", n, size, fp); it.stamp != old {
			todo = append(todo, it)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	root := l.Root()
	for _, it := range todo {
		sec, err := l.Measure(ctx, filepath.Join(root, it.ref))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			// Unreadable audio: remember the stamp so it isn't retried until the files change.
			l.Log.Warn("can't measure audio", "folder", it.ref, "err", err)
			sec = 0
		}
		// New audio: an earlier damage finding was about the old files.
		if _, err := l.DB.Exec(ctx, "UPDATE library_items SET audio_sec = ?, audio_sec_stamp = ?, audio_damage = 0 WHERE id = ?", int(sec+0.5), it.stamp, it.id); err != nil {
			return err
		}
	}
	if len(todo) > 0 {
		l.Log.Info("audio measured", "folders", len(todo))
	}
	return nil
}

// wrongLength reports whether a copy's audio is far from Audible's runtime
// for its book: more than 20% and more than 20 minutes off. Different
// narrations of one book differ by up to ~20% (Inglis vs Serkis reading
// Tolkien), so smaller gaps are normal; bigger ones mean a different book,
// an abridged edition, a dramatization or missing or doubled parts.
func wrongLength(c Copy) bool {
	if c.AcceptedSec > 0 && absInt(c.AudioSec-c.AcceptedSec) <= 60 {
		return false // the admin confirmed this length
	}
	// Matched against every Audible edition: only "fits none" is wrong.
	switch c.EditionMatch {
	case MatchUnmatched:
		return true
	case MatchVerified, MatchMislabelled, MatchAmbiguous:
		return false
	}
	if c.AudioSec == 0 || c.ExpectedSec == 0 {
		return false
	}
	if c.ASIN != "" && c.BookASIN != "" && !strings.EqualFold(c.ASIN, c.BookASIN) {
		return false // another edition (a version): Audible's runtime is for a different recording
	}
	if c.AcceptedSec > 0 && absInt(c.AudioSec-c.AcceptedSec) <= 60 {
		return false // the admin confirmed this length
	}
	diff := c.AudioSec - c.ExpectedSec
	if diff < 0 {
		diff = -diff
	}
	return diff > 20*60 && diff*100 > c.ExpectedSec*20
}

func absInt(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// Edition is one Audible edition of a book (a narration, a production).
type Edition struct {
	ASIN       string
	Narrators  []string
	RuntimeMin int
	Region     string       // the store it's from, when not the home one
	Record     books.Record // for identity: is it the same book?
}

// Edition match results stored on each library copy.
const (
	MatchVerified    = "verified"    // the audio is this edition (length, and narrator when known)
	MatchMislabelled = "mislabelled" // one edition fits the length, but the label names another narrator
	MatchAmbiguous   = "ambiguous"   // several editions fit; the label can't settle it
	MatchUnmatched   = "unmatched"   // no edition is this long: wrong book, abridged, incomplete…
	MatchNoEditions  = "noeditions"  // Audible has nothing for this book
)

// editionTolerance is how far a copy's length may be from an edition's and
// still be that recording: 3% or 10 minutes, whichever is larger. Different
// narrations of a book usually differ by 10-25%.
func editionTolerance(sec int) int { return max(sec*3/100, 600) }

func sameNarrator(a, b string) bool {
	la, lb := lastName(a), lastName(b)
	return la != "" && la == lb
}

func lastName(n string) string {
	f := strings.Fields(work.Normalize(n))
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// matchEdition decides which edition a copy is. label is the narrator the
// copy says it has (may be empty), asin the edition it claims.
func matchEdition(audioSec int, label, asin string, eds []Edition) (Edition, string) {
	if len(eds) == 0 {
		return Edition{}, MatchNoEditions
	}
	var fits []Edition
	for _, e := range eds {
		d := e.RuntimeMin*60 - audioSec
		if d < 0 {
			d = -d
		}
		if e.RuntimeMin > 0 && d <= editionTolerance(e.RuntimeMin*60) {
			fits = append(fits, e)
		}
	}
	reads := func(e Edition, n string) bool {
		return slices.ContainsFunc(e.Narrators, func(x string) bool { return sameNarrator(x, n) })
	}
	switch {
	case len(fits) == 0:
		return Edition{}, MatchUnmatched
	case label != "":
		for _, e := range fits {
			if reads(e, label) {
				return e, MatchVerified
			}
		}
		if len(fits) == 1 {
			return fits[0], MatchMislabelled
		}
	}
	for _, e := range fits {
		if asin != "" && strings.EqualFold(e.ASIN, asin) {
			return e, MatchVerified
		}
	}
	if len(fits) == 1 {
		return fits[0], MatchVerified
	}
	return Edition{}, MatchAmbiguous
}

// matchEditions records, for every measured disk copy, which Audible edition
// its audio is. Redone when the audio, the label or the month changes.
func (l *LengthChecker) matchEditions(ctx context.Context) error {
	if l.Editions == nil || l.Books == nil {
		return nil
	}
	type item struct {
		id, book                int64
		audio                   int
		ref, label, asin, stamp string
		bookASIN                string
		title, author           string
		own                     string // the copy's own title (another reading may carry another)
	}
	month := time.Now().Format("2006-01")
	rows, err := l.DB.Query(ctx, `SELECT li.id, li.book_id, li.audio_sec, li.ref, li.narrator, li.asin, li.audio_sec_stamp, li.edition_stamp, b.asin, b.title, b.author, COALESCE(li.title, '')
		FROM library_items li JOIN books b ON b.id = li.book_id
		WHERE li.source = 'disk' AND li.audio_files > 0 AND li.audio_sec > 0`)
	if err != nil {
		return err
	}
	byBook := map[int64][]item{}
	for rows.Next() {
		var it item
		var audioStamp, old string
		if err := rows.Scan(&it.id, &it.book, &it.audio, &it.ref, &it.label, &it.asin, &audioStamp, &old, &it.bookASIN, &it.title, &it.author, &it.own); err != nil {
			rows.Close()
			return err
		}
		// "3": stores beyond the home one, and causes, were added; "4": copies
		// searched by their own title too.
		if it.stamp = strings.Join([]string{audioStamp, it.label, it.asin, month, "4"}, "|"); it.stamp != old {
			byBook[it.book] = append(byBook[it.book], it)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Only editions that are this same book (llibro's identity rules).
	same := func(found []Edition, book int64) []Edition {
		var eds []Edition
		for _, e := range found {
			if id, ok, err := l.Books.Lookup(ctx, e.Record); err == nil && ok && id == book {
				eds = append(eds, e)
			}
		}
		return eds
	}
	n := 0
	for book, items := range byBook {
		if n > 0 && l.Pause > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(l.Pause):
			}
		}
		n++
		found, err := l.Editions(ctx, items[0].title, items[0].author)
		if err != nil {
			return fmt.Errorf("%s: %w", items[0].title, err) // Audible unreachable: next pass
		}
		// A copy titled differently (Stephen Fry's "Philosopher's Stone"
		// beside Jim Dale's "Sorcerer's Stone") has editions the book's
		// title doesn't find: without them it looks like the other reading.
		searched := map[string]bool{work.Normalize(items[0].title): true}
		for _, it := range items {
			if k := work.Normalize(it.own); k != "" && !searched[k] {
				searched[k] = true
				extra, err := l.Editions(ctx, it.own, items[0].author)
				if err != nil {
					return fmt.Errorf("%s: %w", it.own, err)
				}
				found = append(found, extra...)
			}
		}
		eds := same(dedupeEditions(found), book)
		var more []Edition
		looked := false
		for _, it := range items {
			e, m := matchEdition(it.audio, it.label, it.asin, eds)
			if m == MatchUnmatched && l.MoreEditions != nil {
				if !looked {
					looked = true
					found, err := l.MoreEditions(ctx, it.title, it.author)
					if err != nil {
						return fmt.Errorf("%s: %w", it.title, err)
					}
					more = same(found, book)
				}
				if e2, m2 := matchEdition(it.audio, it.label, it.asin, more); m2 != MatchUnmatched && m2 != MatchNoEditions {
					e, m = e2, m2
				}
			}
			var cause Cause
			if m == MatchUnmatched {
				cause = l.cause(ctx, it.audio, it.ref, cmp.Or(it.asin, it.bookASIN), append(slices.Clone(eds), more...))
			}
			narrator := ""
			if len(e.Narrators) > 0 {
				narrator = e.Narrators[0]
			}
			if _, err := l.DB.Exec(ctx, `UPDATE library_items SET edition_asin = ?, edition_narrator = ?, edition_sec = ?, edition_match = ?, edition_region = ?,
				length_cause = ?, length_note = ?, edition_stamp = ? WHERE id = ?`,
				e.ASIN, narrator, e.RuntimeMin*60, m, e.Region, cause.Kind, cause.Note, it.stamp, it.id); err != nil {
				return err
			}
		}
	}
	if n > 0 {
		l.Log.Info("editions matched", "books", n)
	}
	return nil
}

// dedupeEditions keeps each edition once (two searches can find it).
func dedupeEditions(eds []Edition) []Edition {
	seen := map[string]bool{}
	var out []Edition
	for _, e := range eds {
		k := e.Region + "|" + strings.ToUpper(e.ASIN)
		if !seen[k] {
			seen[k] = true
			out = append(out, e)
		}
	}
	return out
}

// cause works out why a copy fits no edition (see lengthCause).
func (l *LengthChecker) cause(ctx context.Context, audio int, ref, asin string, eds []Edition) Cause {
	var runtimes []int
	for _, e := range eds {
		runtimes = append(runtimes, e.RuntimeMin*60)
	}
	var mine, theirs []Chapter
	if l.Chapters != nil {
		mine, _ = l.Chapters(ctx, filepath.Join(l.Root(), ref))
	}
	if l.RefChapters != nil && asin != "" {
		theirs, _ = l.RefChapters(ctx, asin)
	}
	return lengthCause(audio, runtimes, mine, theirs)
}

// checkChapters records each single-file copy's chapters and, when they're
// weak, whether Audible's chapter list for its edition fits the audio (the
// whole length within 1%) and can replace them. Redone when the audio, the
// matched edition or the month changes (Audible adds chapter lists).
func (l *LengthChecker) checkChapters(ctx context.Context) error {
	if l.Chapters == nil {
		return nil
	}
	type item struct {
		id       int64
		ref      string
		audio    int
		stamp    string
		editions []string // to try, best first
	}
	month := time.Now().Format("2006-01")
	rows, err := l.DB.Query(ctx, `SELECT li.id, li.ref, li.audio_sec, li.audio_sec_stamp, li.chapters_stamp, li.asin, li.edition_asin, li.edition_match, li.edition_region, COALESCE(b.asin, '')
		FROM library_items li LEFT JOIN books b ON b.id = li.book_id
		WHERE li.source = 'disk' AND li.audio_files = 1 AND li.audio_sec > 0`)
	if err != nil {
		return err
	}
	var todo []item
	for rows.Next() {
		var it item
		var audioStamp, old, asin, edASIN, match, region, bookASIN string
		if err := rows.Scan(&it.id, &it.ref, &it.audio, &audioStamp, &old, &asin, &edASIN, &match, &region, &bookASIN); err != nil {
			rows.Close()
			return err
		}
		if (match == MatchVerified || match == MatchMislabelled) && region == "" && edASIN != "" {
			it.editions = append(it.editions, edASIN)
		}
		for _, a := range []string{asin, bookASIN} {
			if a != "" && !slices.ContainsFunc(it.editions, func(e string) bool { return strings.EqualFold(e, a) }) {
				it.editions = append(it.editions, a)
			}
		}
		if it.stamp = strings.Join([]string{audioStamp, edASIN, month}, "|"); it.stamp != old {
			todo = append(todo, it)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	looked := 0
	for _, it := range todo {
		chs, err := l.Chapters(ctx, filepath.Join(l.Root(), it.ref))
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			continue // unreadable: tried again when the audio changes
		}
		titles := make([]string, len(chs))
		for i, c := range chs {
			titles[i] = c.Title
		}
		weak := work.WeakChapters(titles, float64(it.audio))
		fix, expected, sample := "", 0, ""
		if len(chs) > 0 {
			sample = chs[0].Title
		}
		if weak && l.RefChapters != nil {
			for _, asin := range it.editions {
				if looked > 0 && l.Pause > 0 {
					select {
					case <-ctx.Done():
						return ctx.Err()
					case <-time.After(l.Pause):
					}
				}
				looked++
				ref, err := l.RefChapters(ctx, asin)
				if err != nil || len(ref) < 2 {
					continue
				}
				refTitles := make([]string, len(ref))
				for i, c := range ref {
					refTitles[i] = c.Title
				}
				end := ref[len(ref)-1].End
				if math.Abs(end-float64(it.audio)) <= float64(it.audio)*0.01 && !work.WeakChapters(refTitles, end) {
					fix, expected = asin, len(ref)
					break
				}
			}
		}
		if _, err := l.DB.Exec(ctx, "UPDATE library_items SET chapter_count = ?, chapters_weak = ?, chapters_asin = ?, chapters_expected = ?, chapters_sample = ?, chapters_stamp = ? WHERE id = ?",
			len(chs), store.Bool(weak), fix, expected, sample, it.stamp, it.id); err != nil {
			return err
		}
	}
	if len(todo) > 0 {
		l.Log.Info("chapters checked", "folders", len(todo))
	}
	return nil
}
