package process

// Collections: a download that holds several books (a trilogy, a box set,
// "The Hobbit + The Lord of the Rings") is split into its books on import.
//
// Which books, and where each starts, comes from Audible: the author's
// books (preferring the requested narrator) and their exact lengths. The
// download's own chapter and file boundaries are the only places a cut may
// fall. A split is used only when every book's length fits AND a second
// clue agrees: chapter, file or folder names that name the books, or the
// books following their series order. Otherwise nothing is cut.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/work"
)

// Cut is a place in a download where a book may start: the start of a file
// or of a chapter, with that file's or chapter's name.
type Cut struct {
	At    float64 // seconds from the start of the whole download
	Label string
	File  bool // the start of a file (rips often put one book per file)
}

// Candidate is a book that may be in the collection.
type Candidate struct {
	Product audible.Product
	Seq     float64 // position in its series, 0 if none
}

func (c Candidate) seconds() float64 { return float64(c.Product.RuntimeMin * 60) }

// Segment is one book found in the collection.
type Segment struct {
	Start, End float64
	Book       Candidate
	Named      bool // a cut label near the start names this book
}

// splitTolerance is how far a book's end may land from where its Audible
// length says: 2% or 5 minutes (rips add or trim credits).
func splitTolerance(sec float64) float64 { return math.Max(sec*0.02, 300) }

// PlanSplit finds the books in a download of total seconds, cut only at
// cuts. It returns the segments in order, or why it couldn't.
func PlanSplit(total float64, cuts []Cut, books []Candidate) ([]Segment, error) {
	if len(books) < 2 {
		return nil, errors.New("too few candidate books to split")
	}
	points := append([]Cut{{At: 0}}, cuts...)
	slices.SortFunc(points, func(a, b Cut) int { return int(math.Copysign(1, a.At-b.At)) })
	points = append(points, Cut{At: total})

	// The best path: most books named at their start, then the fewest
	// unnamed ones (the most books when nothing is named), then the
	// closest fit. (Most books alone would favour short books fitted
	// between chapters over the files that name each book.)
	var best []Segment
	bestNamed, bestErr := -1, math.Inf(1)
	used := make([]bool, len(books))
	// The books a cut label names, by cut position: those are tried first
	// at a position, so the path that follows the labels is found before
	// the step limit (a big author has dozens of books whose lengths fit
	// somewhere along hundreds of chapter files).
	labels := make([]string, len(points))
	for j, p := range points {
		labels[j] = " " + work.Normalize(p.Label) + " "
	}
	keys := make([]string, len(books))
	for i, b := range books {
		keys[i], _ = work.TitleKey(b.Product.Title, "")
	}
	namedBy := map[float64][]bool{}
	for _, p := range points {
		if _, ok := namedBy[p.At]; ok {
			continue
		}
		nb := make([]bool, len(books))
		for i, key := range keys {
			if key == "" {
				continue
			}
			for j, q := range points {
				if math.Abs(q.At-p.At) <= 60 && strings.Contains(labels[j], " "+key+" ") {
					nb[i] = true
					break
				}
			}
		}
		namedBy[p.At] = nb
	}
	var path []Segment
	steps := 0
	var walk func(pos, errSum float64)
	walk = func(pos, errSum float64) {
		if steps++; steps > 200000 || (bestNamed > 0 && bestNamed == len(best)) {
			return // out of steps, or every book found is named: none better
		}
		if math.Abs(total-pos) <= 1 { // reached the end exactly at a cut
			cand := slices.Clone(path)
			named := nameSegments(points, cand)
			// Among paths naming as many books, the one with the fewest
			// unnamed pieces (a short book fitted between chapters isn't
			// a book the files name); with no names at all, the most books.
			better := len(cand) > len(best)
			if named > 0 {
				better = len(cand) < len(best)
			}
			if named > bestNamed || (named == bestNamed && (better || (len(cand) == len(best) && errSum < bestErr))) {
				best, bestNamed, bestErr = cand, named, errSum
			}
			return
		}
		named := namedBy[pos]
		order := make([]int, 0, len(books))
		for i := range books {
			if named != nil && named[i] {
				order = append(order, i)
			}
		}
		// The closest fit first among them (two readings of one book).
		gap := func(i int) float64 {
			d := math.Inf(1)
			for _, p := range points {
				if p.At > pos && (p.File || p.At == total) {
					d = math.Min(d, math.Abs(p.At-pos-books[i].seconds()))
				}
			}
			return d
		}
		slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(gap(a), gap(b)) })
		for i := range books {
			if named == nil || !named[i] {
				order = append(order, i)
			}
		}
		for _, i := range order {
			b := books[i]
			if used[i] || b.seconds() <= 0 {
				continue
			}
			target := pos + b.seconds()
			tol := splitTolerance(b.seconds())
			// The cut nearest the book's expected end, and the nearest file
			// start (or the very end) when it's a different one in reach: a
			// chapter a minute off can be nearer than the file that is the
			// book.
			nearCut, nearD := -1.0, math.Inf(1)
			fileCut, fileD := -1.0, math.Inf(1)
			for _, p := range points {
				if p.At <= pos {
					continue
				}
				d := math.Abs(p.At - target)
				if d < nearD {
					nearCut, nearD = p.At, d
				}
				if (p.File || p.At == total) && d < fileD {
					fileCut, fileD = p.At, d
				}
			}
			ends := []float64{}
			if nearCut >= 0 && nearD <= tol {
				ends = append(ends, nearCut)
			}
			if fileCut >= 0 && fileD <= tol && fileCut != nearCut {
				ends = append(ends, fileCut)
			}
			for _, end := range ends {
				used[i] = true
				path = append(path, Segment{Start: pos, End: end, Book: b})
				walk(end, errSum+math.Abs(end-target))
				path = path[:len(path)-1]
				used[i] = false
			}
		}
	}
	walk(0, 0)
	if len(best) < 2 {
		return nil, errors.New("the books' lengths don't add up along the download's chapters and files")
	}

	// Second clue: names at the cuts, or series order.
	named := bestNamed
	ordered := true
	for i := 1; i < len(best); i++ {
		a, b := best[i-1].Book.Seq, best[i].Book.Seq
		if a == 0 || b == 0 || b <= a {
			ordered = false
		}
	}
	if named*2 < len(best) && !ordered {
		return nil, errors.New("the lengths fit, but neither the chapter names nor the series order confirm where the books start")
	}
	return best, nil
}

// PlanByFiles finds the books in a download ripped one book per file, or
// one book per run of numbered files ("Mostly Harmless Pt 01 Of 68"…): a
// run is a book when its name names the book and its length fits it.
// lookup (optional) finds more books by a run's name when none of books
// fits. Runs that fit no book (extras, a two-books-in-one edition) are
// left out. Nil when fewer than two runs are books, leaving it to
// PlanSplit.
func PlanByFiles(p Plan, books []Candidate, lookup func(name string) []Candidate) []Segment {
	type run struct {
		start, end float64
		name       string // the run's name, part numbers taken out
	}
	var runs []run
	offset := 0.0
	top := bookFolders(p.Inputs)
	for i, pr := range p.Probes {
		name := strings.TrimSuffix(filepath.Base(p.Inputs[i]), filepath.Ext(p.Inputs[i]))
		stem := partless(name)
		if top[i] != "" {
			// A folder per book ("2 How to Be a Pirate (2004)/CD1/01 - a1.mp3"):
			// the folder is the book, whatever its files are called.
			stem = partless(top[i])
		} else if stem == "" {
			stem = partless(filepath.Base(filepath.Dir(p.Inputs[i])) + " " + name)
		}
		if n := len(runs); n > 0 && runs[n-1].name == stem && stem != "" {
			runs[n-1].end = offset + pr.Duration
		} else {
			runs = append(runs, run{start: offset, end: offset + pr.Duration, name: stem})
		}
		offset += pr.Duration
	}
	if len(runs) < 2 {
		return nil
	}
	used := map[string]bool{}
	// The book a run names with the most words ("new moon" over the
	// series' "twilight"), then the closest length, within tolerance.
	pick := func(r run, books []Candidate) int {
		label := " " + r.name + " "
		best, bestKey, bestD := -1, 0, math.Inf(1)
		for j, b := range books {
			key := namedKey(label, b.Product.Title)
			d := math.Abs((r.end - r.start) - b.seconds())
			if key == "" || used[b.Product.ASIN] || b.seconds() <= 0 || d > splitTolerance(b.seconds()) {
				continue
			}
			if n := len(strings.Fields(key)); n > bestKey || (n == bestKey && d < bestD) {
				best, bestKey, bestD = j, n, d
			}
		}
		return best
	}
	var segs []Segment
	for _, r := range runs {
		pool := books
		j := pick(r, pool)
		if j < 0 && lookup != nil && r.name != "" {
			pool = lookup(r.name)
			j = pick(r, pool)
		}
		if j >= 0 {
			used[pool[j].Product.ASIN] = true
			segs = append(segs, Segment{Start: r.start, End: r.end, Book: pool[j], Named: true})
		}
	}
	if len(segs) < 2 {
		return nil
	}
	return segs
}

// namedKey is the part of title that label names, "" when it names none:
// the title's core, or what follows its colon. Audible files a series' books
// as "How to Train Your Dragon: How to Be a Pirate", whose core is the
// series name every book shares; a folder names the book after the colon.
func namedKey(label, title string) string {
	best := ""
	core, _ := work.TitleKey(title, "")
	keys := []string{core}
	if _, after, ok := strings.Cut(title, ":"); ok {
		k, _ := work.TitleKey(after, "")
		keys = append(keys, k)
	}
	for _, k := range keys {
		if k != "" && len(k) > len(best) && strings.Contains(label, " "+k+" ") {
			best = k
		}
	}
	return best
}

// bookFolders gives, for each input, the folder it sits in right under the
// download's own folder: the book's folder in a collection laid out one
// folder per book, however deep its files are ("Book/CD1/Track 01.mp3").
// All "" when the files don't spread over two or more such folders (disc
// and part folders don't count).
func bookFolders(inputs []string) []string {
	out := make([]string, len(inputs))
	if len(inputs) < 2 {
		return out
	}
	root := filepath.Dir(inputs[0])
	for _, in := range inputs[1:] {
		for root != "/" && root != "." && !strings.HasPrefix(filepath.Dir(in)+string(filepath.Separator), root+string(filepath.Separator)) {
			root = filepath.Dir(root)
		}
	}
	seen := map[string]bool{}
	for i, in := range inputs {
		rel, err := filepath.Rel(root, in)
		if err != nil {
			return make([]string, len(inputs))
		}
		// "CD1", "Disc 2": parts of one book, not books.
		if first, _, nested := strings.Cut(rel, string(filepath.Separator)); nested && partless(first) != "" {
			out[i] = first
			seen[first] = true
		}
	}
	if len(seen) < 2 {
		return make([]string, len(inputs))
	}
	return out
}

// Part markers in a file name: "Pt 01 Of 66", "Part 3", "Disc 2", "CD1", and
// bare track numbers.
var rePart = regexp.MustCompile(`\b(?:pt|part|disc|disk|cd|track|chapter|ch)\s*\d+(?:\s*of\s*\d+)?\b|\b\d+\b`)

// partless is a file name with its part markers taken out, normalized: the
// name all of one book's files share.
func partless(name string) string {
	return strings.Join(strings.Fields(rePart.ReplaceAllString(work.Normalize(name), " ")), " ")
}

// nameSegments marks the segments whose start has a cut label naming the
// book, and counts them.
func nameSegments(points []Cut, segs []Segment) int {
	named := 0
	for i := range segs {
		segs[i].Named = false
		key, _ := work.TitleKey(segs[i].Book.Product.Title, "")
		if key == "" {
			continue
		}
		for _, p := range points {
			if math.Abs(p.At-segs[i].Start) <= 60 && strings.Contains(" "+work.Normalize(p.Label)+" ", " "+key+" ") {
				segs[i].Named = true
				break
			}
		}
		if segs[i].Named {
			named++
		}
	}
	return named
}

// cutsFor lists where books may start: every file start, and every chapter
// start inside a file.
func cutsFor(p Plan) []Cut {
	var cuts []Cut
	offset := 0.0
	top := bookFolders(p.Inputs)
	for i, pr := range p.Probes {
		name := strings.TrimSuffix(filepath.Base(p.Inputs[i]), filepath.Ext(p.Inputs[i]))
		label := filepath.Base(filepath.Dir(p.Inputs[i])) + " " + name
		if top[i] != "" {
			label = top[i] + " " + label
		}
		// The first file's name counts too: it may name the first book.
		cuts = append(cuts, Cut{At: offset, Label: label, File: true})
		for _, ch := range pr.Chapters {
			if ch.Start > 1 {
				cuts = append(cuts, Cut{At: offset + ch.Start, Label: ch.Title})
			} else if i == 0 && ch.Title != "" {
				cuts = append(cuts, Cut{At: 0.001, Label: ch.Title})
			}
		}
		offset += pr.Duration
	}
	return cuts
}

// candidates are the author's books, preferring the requested narrator,
// always including the requested book itself.
func (w *Worker) candidates(ctx context.Context, r requests.Request) []Candidate {
	author := work.PrimaryAuthor(r.Authors)
	narrator := ""
	if len(r.Narrators) > 0 {
		narrator = r.Narrators[0]
	}
	// The narrator's readings first (a title read by two people matches
	// by length), then everything by the author: a collection often has
	// books read by others too (a companion novella, a later book).
	var ps []audible.Product
	if narrator != "" {
		ps, _ = w.Audible.ByAuthor(ctx, author, narrator, 50)
	}
	all, _ := w.Audible.ByAuthor(ctx, author, "", 50)
	ps = append(ps, all...)
	if req, err := w.Audible.Product(ctx, r.ASIN); err == nil {
		ps = append([]audible.Product{req}, ps...)
	}
	return w.filterCandidates(r, ps)
}

// filterCandidates keeps the books a collection for r may hold: the
// author's own books (not a comic adaptation credited to them too), in the
// same kind of edition as the request (no radio plays or full-cast
// productions for a narration, and the other way round), once each.
func (w *Worker) filterCandidates(r requests.Request, ps []audible.Product) []Candidate {
	author := work.PrimaryAuthor(r.Authors)
	wantEd := work.Edition(work.Item{Title: r.Title, Subtitle: r.Subtitle, Series: audible.WorkSeries(r.Series), Abridged: r.Abridged})
	// A collection read by one narrator holds their readings: another
	// narrator's edition of a book they read (Jim Dale's beside Stephen
	// Fry's) only fits by length where it shouldn't.
	narrator := ""
	if len(r.Narrators) > 0 {
		narrator = strings.ToLower(r.Narrators[0])
	}
	theirs := map[string]bool{}
	reads := func(p audible.Product) bool {
		return slices.ContainsFunc(p.Narrators, func(n string) bool { return strings.ToLower(n) == narrator })
	}
	if narrator != "" {
		for _, p := range ps {
			if k, _ := work.TitleKey(p.Title, p.Subtitle); reads(p) {
				theirs[k] = true
			}
		}
	}
	seen := map[string]bool{}
	var out []Candidate
	for _, p := range ps {
		if k, _ := work.TitleKey(p.Title, p.Subtitle); narrator != "" && theirs[k] && !reads(p) {
			continue
		}
		if seen[p.ASIN] || p.RuntimeMin <= 0 || p.Abridged != r.Abridged || work.PrimaryAuthor(p.Authors) != author ||
			work.Edition(work.Item{Title: p.Title, Subtitle: p.Subtitle, Series: audible.WorkSeries(p.Series), Abridged: p.Abridged}) != wantEd {
			continue
		}
		seen[p.ASIN] = true
		c := Candidate{Product: p}
		if len(p.Series) > 0 {
			c.Seq, _ = strconv.ParseFloat(work.NormSeq(p.Series[0].Sequence), 64)
		}
		out = append(out, c)
	}
	return out
}

// lookupCandidates finds books by a collection part's name (with the
// author), for a book the author's book list didn't reach.
func (w *Worker) lookupCandidates(ctx context.Context, r requests.Request, name string) []Candidate {
	ps, err := w.Audible.Search(ctx, name+" "+work.PrimaryAuthor(r.Authors), 20)
	if err != nil {
		return nil
	}
	return w.filterCandidates(r, ps)
}

// splitCollection splits a collection download and queues each book. It
// reports whether the download was handled (split and queued).
func (w *Worker) splitCollection(ctx context.Context, r requests.Request, d requests.Download, plan Plan) (bool, error) {
	if w.Audible == nil {
		return false, nil
	}
	books := w.candidates(ctx, r)
	segs := PlanByFiles(plan, books, func(name string) []Candidate { return w.lookupCandidates(ctx, r, name) })
	var err error
	if segs == nil {
		segs, err = PlanSplit(plan.Duration, cutsFor(plan), books)
	}
	if err == nil && !slices.ContainsFunc(segs, func(s Segment) bool { return strings.EqualFold(s.Book.Product.ASIN, r.ASIN) }) {
		// The books were found, just not the edition asked for: say so,
		// rather than that the collection couldn't be split.
		why := notInCollection(r, segs)
		w.Log.Warn("collection doesn't hold the requested edition", "book", r.Title, "why", why)
		return false, why
	}
	if err != nil {
		w.Log.Warn("couldn't split a collection", "book", r.Title, "hours", int(plan.Duration/3600), "why", err)
		return false, nil
	}
	var names []string
	for _, s := range segs {
		names = append(names, s.Book.Product.Title)
	}
	w.Log.Info("splitting a collection", "request", r.Title, "books", strings.Join(names, " | "))
	w.Requests.SetStatus(ctx, r.ID, requests.Processing, fmt.Sprintf("Splitting a collection of %d books", len(segs)))

	root := filepath.Join(w.WorkDir(), "split-"+strconv.FormatInt(r.ID, 10))
	os.RemoveAll(root)
	db := w.Requests.DB
	queued := 0
	for i, s := range segs {
		p := s.Book.Product
		dir := filepath.Join(root, fmt.Sprintf("%02d %s", i+1, safe(p.Title)))
		if err := extractSegment(ctx, plan, s, dir); err != nil {
			os.RemoveAll(root)
			return false, fmt.Errorf("cutting %s out of the collection: %w", p.Title, err)
		}
		target := r
		if !strings.EqualFold(p.ASIN, r.ASIN) {
			// Another book in the collection: add it, as a version if you
			// have it read by someone else; skip it if you have this reading.
			bookID, err := w.Requests.Books.Resolve(ctx, p.Record())
			if err != nil {
				continue
			}
			have, same := w.libraryNarrators(ctx, bookID, p.Narrators)
			if same {
				w.Log.Info("collection: already have this reading, skipped", "book", p.Title)
				os.RemoveAll(dir)
				continue
			}
			target, err = w.Requests.CreateWith(ctx, p, r.UserID, requests.CreateOpts{Approved: true, AddVersion: have, Hold: true, FromRequest: r.ID})
			if errors.Is(err, requests.ErrRequested) && (target.Status == requests.Waiting || target.Status == requests.Searching) {
				err = nil // already wanted: this fills it
			}
			if err != nil {
				w.Log.Info("collection: not adding", "book", p.Title, "why", err)
				os.RemoveAll(dir)
				continue
			}
		}
		now := time.Now().Unix()
		if _, err := db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, title, protocol, size, status, progress, last_progress_at, content_path, created_at, updated_at)
			VALUES (?, ?, ?, 'manual', 0, ?, 1, ?, ?, ?, ?)`, target.ID, d.ClientID, "From collection: "+d.Title, download.Completed, now, dir, now, now); err != nil {
			return false, err
		}
		w.Requests.SetStatus(ctx, target.ID, requests.Downloaded, fmt.Sprintf("Cut from a collection (%s); adding it next", hoursMin(int(s.End-s.Start))))
		queued++
	}
	// The collection itself: cleared from the client like any finished download.
	w.removeDownload(ctx, d)
	w.Log.Info("collection split", "books", len(segs), "queued", queued)
	w.Kick()
	return true, nil
}

// libraryNarrators reports whether the library has the book at all, and
// whether it has it read by one of narrators.
func (w *Worker) libraryNarrators(ctx context.Context, bookID int64, narrators []string) (have, same bool) {
	rows, err := w.Requests.DB.Query(ctx, `SELECT CASE WHEN edition_narrator <> '' AND edition_match IN ('verified', 'mislabelled') THEN edition_narrator ELSE narrator END
		FROM library_items WHERE book_id = ? AND source = 'disk' AND audio_files > 0`, bookID)
	if err != nil {
		return false, false
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		rows.Scan(&n)
		have = true
		for _, want := range narrators {
			if lastWordOf(n) != "" && lastWordOf(n) == lastWordOf(want) {
				same = true
			}
		}
	}
	return have, same
}

func lastWordOf(s string) string {
	f := strings.Fields(work.Normalize(s))
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// extractSegment writes one book's audio into dir: whole files are copied,
// files the book only partly covers are cut without re-encoding.
func extractSegment(ctx context.Context, p Plan, s Segment, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	offset := 0.0
	n := 0
	for i, pr := range p.Probes {
		fs, fe := offset, offset+pr.Duration
		offset = fe
		a, b := math.Max(fs, s.Start), math.Min(fe, s.End)
		if b-a < 1 {
			continue
		}
		n++
		in := p.Inputs[i]
		ext := filepath.Ext(in)
		out := filepath.Join(dir, fmt.Sprintf("%03d%s", n, ext))
		if a-fs < 1 && fe-b < 1 {
			if err := copyFile(in, out); err != nil {
				return err
			}
			continue
		}
		args := []string{"-nostdin", "-v", "error", "-y", "-ss", strconv.FormatFloat(a-fs, 'f', 3, 64), "-to", strconv.FormatFloat(b-fs, 'f', 3, 64),
			"-i", in, "-map", "0:a:0", "-c", "copy", "-map_chapters", "-1"}
		if ext == ".m4b" || ext == ".m4a" || ext == ".mp4" {
			args = append(args, "-f", "mp4")
		}
		cmd := exec.CommandContext(ctx, "ffmpeg", append(args, out)...)
		if b, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("ffmpeg: %v %s", err, strings.TrimSpace(string(b)))
		}
	}
	if n == 0 {
		return errors.New("no audio in that stretch")
	}
	return nil
}

func copyFile(src, dst string) error {
	b, err := os.Open(src)
	if err != nil {
		return err
	}
	defer b.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := plainCopy(out, b); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// notInCollection explains a collection, split into its books, that
// doesn't hold the edition asked for: often it has the book, read or
// edited differently (another length).
func notInCollection(r requests.Request, segs []Segment) error {
	want, _ := work.TitleKey(r.Title, r.Subtitle)
	for _, s := range segs {
		if k, _ := work.TitleKey(s.Book.Product.Title, s.Book.Product.Subtitle); k == want {
			return fmt.Errorf("its %s is %s long, a different edition from the %s one you asked for. Pick a release of that edition",
				r.Title, minutesText(int((s.End-s.Start)/60)), minutesText(r.RuntimeMin))
		}
	}
	return fmt.Errorf("%s isn't one of the %d books in this collection. Pick a release with that book", r.Title, len(segs))
}

func minutesText(min int) string { return fmt.Sprintf("%dh %02dm", min/60, min%60) }
