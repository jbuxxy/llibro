package library

import (
	"context"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/work"
)

// reTrailingID: an ASIN or ISBN-10 at the end of a folder name.
var reTrailingID = regexp.MustCompile(`\s([0-9A-Z]{10})$`)

// CarryABSProgress moves listening progress off Audiobookshelf items whose
// folder has gone (ABS marks them missing when a folder is renamed or a
// book replaced, and the new folder comes in as a new item) onto the item
// that now holds the same book, the same length within 3% (so never onto a
// different narration). Someone's newer progress on the new item wins. It
// returns how many were moved (with apply false, how many would be).
func (s *Scanner) CarryABSProgress(ctx context.Context, c *abs.Client, apply bool) (int, error) {
	users, err := c.Users(ctx)
	if err != nil {
		return 0, err
	}
	// Items ABS has now, by ID, with their book and length.
	have := map[string]absCopy{}
	rows, err := s.DB.Query(ctx, "SELECT ref, book_id, duration_sec FROM library_items WHERE source = 'abs' AND book_id IS NOT NULL")
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var ref string
		var c absCopy
		var sec int
		if rows.Scan(&ref, &c.bookID, &sec) == nil {
			c.sec = float64(sec)
			have[ref] = c
		}
	}
	rows.Close()

	moved := 0
	runs := map[string]runMove{}       // user|first item → the newest place in a split collection
	gone := map[string]*abs.ItemInfo{} // old items looked up, nil = still there or unknown
	for _, u := range users {
		mine := map[string]abs.MediaProgress{}
		for _, p := range u.Progress {
			mine[p.LibraryItemID] = p
		}
		var as *abs.Client
		var done func()
		for _, p := range u.Progress {
			if p.EpisodeID != "" || (p.CurrentTime <= 0 && !p.IsFinished) {
				continue
			}
			if _, ok := have[p.LibraryItemID]; ok {
				continue
			}
			it, looked := gone[p.LibraryItemID]
			if !looked {
				if info, err := c.Item(ctx, p.LibraryItemID); err == nil && info.Missing {
					it = &info
				}
				gone[p.LibraryItemID] = it
			}
			if it == nil {
				continue
			}
			oldSec := p.Duration
			if oldSec <= 0 {
				oldSec = it.Media.Duration
			}
			// The same book, by what the old item said it was.
			rec := books.Record{Item: work.Item{Title: it.Media.Metadata.Title, Authors: []string{it.Author()}}, ASIN: it.Media.Metadata.ASIN}
			ids, err := s.Books.LookupMany(ctx, []books.Record{rec})
			if err == nil && ids[0] == 0 {
				// Older folders were named "Title ASIN": try that edition.
				if m := reTrailingID.FindStringSubmatch(filepath.Base(it.Path)); m != nil {
					rec.ASIN = m[1]
					ids, err = s.Books.LookupMany(ctx, []books.Record{rec})
				}
			}
			if err != nil || ids[0] == 0 {
				s.Log.Debug("audiobookshelf progress: no book for a missing item", "path", it.Path)
				continue
			}
			target, best := "", math.MaxFloat64
			for ref, c := range have {
				if c.bookID != ids[0] || oldSec <= 0 || c.sec <= 0 {
					continue
				}
				if d := math.Abs(c.sec-oldSec) / oldSec; d <= 0.03 && d < best {
					target, best = ref, d
				}
			}
			if target == "" {
				// A collection split into its books: the old file was several
				// books of a series back to back.
				if run := s.seriesRun(ctx, ids[0], oldSec, have); run != nil {
					key := u.ID + "|" + run[0].ref
					if prev, ok := runs[key]; !ok || p.LastUpdate > prev.p.LastUpdate {
						runs[key] = runMove{p: p, run: run, oldSec: oldSec, path: it.Path, title: it.Media.Metadata.Title}
					}
					continue
				}
				s.Log.Debug("audiobookshelf progress: no copy of the same length", "path", it.Path, "book", ids[0], "seconds", oldSec)
				continue
			}
			if q, ok := mine[target]; ok && q.LastUpdate >= p.LastUpdate {
				continue // newer (or already carried) progress there
			}
			newSec := have[target].sec
			at := min(p.CurrentTime*newSec/oldSec, newSec)
			if !apply {
				moved++
				s.Log.Info("would move audiobookshelf progress", "user", u.Username, "book", it.Media.Metadata.Title,
					"from", it.Path, "to", target, "position", (time.Duration(at) * time.Second).String(), "finished", p.IsFinished)
				continue
			}
			if as == nil {
				if as, done, err = c.AsUser(ctx, u.ID, "Llibro · moving progress"); err != nil {
					s.Log.Warn("audiobookshelf progress: can't act as user", "user", u.Username, "err", err)
					break
				}
			}
			if err := as.SetProgress(ctx, target, at, newSec, p.IsFinished); err != nil {
				s.Log.Warn("audiobookshelf progress: couldn't move", "user", u.Username, "book", it.Media.Metadata.Title, "err", err)
				continue
			}
			moved++
			s.Log.Info("moved audiobookshelf progress", "user", u.Username, "book", it.Media.Metadata.Title,
				"from", it.Path, "position", (time.Duration(at) * time.Second).String(), "finished", p.IsFinished)
		}
		// Split collections: books before the place are finished, the one
		// it's in gets the position.
		for key, rm := range runs {
			if !strings.HasPrefix(key, u.ID+"|") {
				continue
			}
			pos := rm.p.CurrentTime
			if rm.p.IsFinished {
				pos = rm.oldSec
			}
			var start float64
			for _, b := range rm.run {
				if q, ok := mine[b.ref]; ok && q.LastUpdate >= rm.p.LastUpdate {
					start += b.sec
					continue // newer progress there
				}
				var at float64
				fin := false
				switch {
				case pos >= start+b.sec-30: // within 30 s of its end counts as done
					at, fin = b.sec, true
				case pos > start:
					at = pos - start
				default:
					at = -1 // not reached
				}
				start += b.sec
				if at < 0 {
					break
				}
				if !apply {
					moved++
					s.Log.Info("would move audiobookshelf progress", "user", u.Username, "book", b.title, "from", rm.path,
						"position", (time.Duration(at) * time.Second).String(), "finished", fin)
					continue
				}
				if as == nil {
					var err error
					if as, done, err = c.AsUser(ctx, u.ID, "Llibro · moving progress"); err != nil {
						s.Log.Warn("audiobookshelf progress: can't act as user", "user", u.Username, "err", err)
						break
					}
				}
				if err := as.SetProgress(ctx, b.ref, at, b.sec, fin); err != nil {
					s.Log.Warn("audiobookshelf progress: couldn't move", "user", u.Username, "book", b.title, "err", err)
					continue
				}
				moved++
				s.Log.Info("moved audiobookshelf progress", "user", u.Username, "book", b.title, "from", rm.path,
					"position", (time.Duration(at) * time.Second).String(), "finished", fin)
			}
		}
		if done != nil {
			done()
		}
	}
	return moved, nil
}

type runMove struct {
	p      abs.MediaProgress
	run    []runBook
	oldSec float64
	path   string
	title  string
}

type runBook struct {
	ref   string // ABS item
	title string
	sec   float64
}

// absCopy is a book's item in Audiobookshelf and its length.
type absCopy struct {
	bookID int64
	sec    float64
}

// seriesRun finds consecutive books of bookID's series, one of them bookID,
// whose ABS copies add up to sec (the closest, within 0.5%): the books a
// collection file held, in order.
func (s *Scanner) seriesRun(ctx context.Context, bookID int64, sec float64, have map[string]absCopy) []runBook {
	var series, author string
	if s.DB.QueryRow(ctx, "SELECT series, author FROM books WHERE id = ?", bookID).Scan(&series, &author) != nil || series == "" || sec <= 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx, "SELECT id, title, series_seq FROM books WHERE series = ? AND author = ?", series, author)
	if err != nil {
		return nil
	}
	type sb struct {
		id    int64
		title string
		seq   float64
	}
	var list []sb
	for rows.Next() {
		var b sb
		var seq string
		if rows.Scan(&b.id, &b.title, &seq) == nil {
			if f, err := strconv.ParseFloat(seq, 64); err == nil {
				b.seq = f
				list = append(list, b)
			}
		}
	}
	rows.Close()
	sort.Slice(list, func(i, j int) bool { return list[i].seq < list[j].seq })
	// Each book's ABS copy (the first, if there are several).
	books := make([]runBook, len(list))
	for i, b := range list {
		for ref, c := range have {
			if c.bookID == b.id && (books[i].ref == "" || ref < books[i].ref) {
				books[i] = runBook{ref: ref, title: b.title, sec: c.sec}
			}
		}
	}
	// The closest run (within 0.5%) that holds bookID.
	var best []runBook
	bestErr := 0.005
	for i := range books {
		var sum float64
		for j := i; j < len(books) && books[j].ref != ""; j++ {
			sum += books[j].sec
			if sum > sec*1.01 {
				break
			}
			e := math.Abs(sum-sec) / sec
			if j == i || e >= bestErr {
				continue
			}
			for k := i; k <= j; k++ {
				if list[k].id == bookID {
					best, bestErr = books[i:j+1], e
				}
			}
		}
	}
	if best != nil {
		return best
	}
	return nil
}
