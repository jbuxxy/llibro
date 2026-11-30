// Package discover builds the recommendation shelves on the Discover page
// (and the feed other apps read): Audible's own lists, filtered to books
// the library doesn't have.
//
//   - Because You're Listening to …: Audible's similar titles for what
//     someone is listening to (Audiobookshelf progress, Plex history).
//   - Next in Your Series: the book after the last one you have.
//   - More Like Your Library: similar titles most of your books point to.
//   - Popular New Releases / Popular Missing From Your Library: Audible's
//     bestseller charts for the library's main genres.
//
// The library-wide shelves are the same for everyone and are rebuilt every
// few hours in the background; the listening shelves are per person.
package discover

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/notify"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/work"
)

// Shelf is one row of recommendations.
type Shelf struct {
	ID       string            `json:"id"`
	Title    string            `json:"title"`
	Subtitle string            `json:"subtitle,omitempty"`
	BasedOn  string            `json:"basedOn,omitempty"` // the book a listening shelf is for
	Items    []audible.Product `json:"items"`
}

type Service struct {
	DB      *store.DB
	Books   *books.Store
	Audible *audible.Client
	ABS     func() *abs.Client
	Plex    func(ctx context.Context) (*notify.PlexLibrary, error) // nil = no Plex
	Log     *slog.Logger

	mu        sync.Mutex
	shared    []Shelf
	sharedAt  time.Time
	building  chan struct{} // closed when the current build finishes
	listens   []Listen
	listensAt time.Time
	personal  map[string]personal
	libTaste  libTaste // from the last shared build
}

type personal struct {
	at      time.Time
	shelves []Shelf
}

const (
	sharedTTL    = 6 * time.Hour
	listenTTL    = 20 * time.Minute
	perShelf     = 20
	newDays      = 120 // a release this recent counts as new
	listenDays   = 45  // listening this recent counts
	maxPerAuthor = 2
)

// For returns the shelves for one person (userID 0: the whole household),
// building what's missing. The first call can take a while (many Audible
// lookups); later ones come from memory.
func (s *Service) For(ctx context.Context, userID int64) ([]Shelf, error) {
	shared, err := s.Shared(ctx)
	if err != nil {
		return nil, err
	}
	mine := s.listening(ctx, userID)
	// Each book once, on the first shelf that has it.
	seen := map[string]bool{}
	var out []Shelf
	for _, sh := range append(mine, shared...) {
		var items []audible.Product
		for _, p := range sh.Items {
			k := itemKey(p)
			if seen[k] {
				continue
			}
			seen[k] = true
			items = append(items, p)
		}
		if len(items) >= 4 {
			sh.Items = items
			out = append(out, sh)
		}
	}
	return out, nil
}

// Shared returns the library-wide shelves, building them once if needed;
// after that they're refreshed in the background.
func (s *Service) Shared(ctx context.Context) ([]Shelf, error) {
	s.mu.Lock()
	sh, at, b := s.shared, s.sharedAt, s.building
	stale := time.Since(at) > sharedTTL
	if stale && b == nil {
		b = make(chan struct{})
		s.building = b
		go s.build(b)
	}
	s.mu.Unlock()
	if sh != nil {
		return sh, nil // stale is fine: the rebuild replaces it
	}
	select {
	case <-b:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.shared, nil
}

// Refresh rebuilds the shared shelves now (e.g. after the library changed).
func (s *Service) Refresh() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.building == nil {
		s.building = make(chan struct{})
		go s.build(s.building)
	}
}

func (s *Service) build(done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	start := time.Now()
	shelves, err := s.buildShared(ctx)
	s.mu.Lock()
	if err == nil {
		s.shared, s.sharedAt = shelves, time.Now()
		s.personal = nil // they're deduplicated against these
	} else if s.shared == nil {
		s.shared = []Shelf{}
	}
	s.building = nil
	s.mu.Unlock()
	close(done)
	if err != nil {
		s.Log.Warn("discover shelves", "err", err)
		return
	}
	s.Log.Info("discover shelves built", "shelves", len(shelves), "ms", time.Since(start).Milliseconds())
}

// libBook is a book in the library, as Discover sees it.
type libBook struct {
	id      int64
	asin    string
	title   string
	author  string
	addedAt string
}

// owned: every book with a copy on disk or in Audiobookshelf, or an active
// request; Discover never suggests those.
func (s *Service) owned(ctx context.Context) (map[int64]bool, []libBook, error) {
	have := map[int64]bool{}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT book_id FROM library_items WHERE book_id IS NOT NULL AND audio_files > 0
		UNION SELECT book_id FROM requests WHERE status NOT IN ('available', 'cancelled', 'denied', 'failed')`)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			have[id] = true
		}
	}
	rows.Close()
	rows, err = s.DB.Query(ctx, `SELECT b.id, b.asin, b.title, b.author, b.created_at FROM books b
		WHERE EXISTS (SELECT 1 FROM library_items li WHERE li.book_id = b.id AND li.audio_files > 0)
		ORDER BY b.created_at DESC`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var lib []libBook
	for rows.Next() {
		var b libBook
		if rows.Scan(&b.id, &b.asin, &b.title, &b.author, &b.addedAt) == nil {
			lib = append(lib, b)
		}
	}
	return have, lib, rows.Err()
}

func (s *Service) buildShared(ctx context.Context) ([]Shelf, error) {
	have, lib, err := s.owned(ctx)
	if err != nil {
		return nil, err
	}
	var asins []string
	for _, b := range lib {
		if b.asin != "" {
			asins = append(asins, b.asin)
		}
	}
	libProducts, err := s.Audible.Products(ctx, asins)
	if err != nil {
		return nil, err
	}
	taste := s.taste(lib, libProducts)
	s.mu.Lock()
	s.libTaste = taste
	s.mu.Unlock()
	f := s.filter(ctx, have, taste)
	var shelves []Shelf

	// Next in Your Series
	if items := s.nextInSeries(ctx, libProducts, have, f); len(items) > 0 {
		shelves = append(shelves, Shelf{ID: "series", Title: "Next in Your Series", Subtitle: "The book after the last one you have", Items: items})
	}

	// More Like Your Library: what most of your books' "similar" lists share.
	score := map[string]float64{}
	byKey := map[string]audible.Product{}
	sims := parallel(ctx, libProducts, 6, func(p audible.Product) []audible.Product {
		out, _ := s.Audible.Similar(ctx, p.ASIN, 25)
		return out
	})
	for _, list := range sims {
		for rank, p := range list {
			k := itemKey(p)
			score[k] += 1 + 1/float64(rank+2) // agreement first, then how high it ranked
			byKey[k] = p
		}
	}
	var pool []audible.Product
	for _, p := range byKey {
		pool = append(pool, p)
	}
	sort.SliceStable(pool, func(i, j int) bool {
		a, b := score[itemKey(pool[i])], score[itemKey(pool[j])]
		if a != b {
			return a > b
		}
		return pool[i].Ratings > pool[j].Ratings
	})
	if items := f(pool); len(items) > 0 {
		shelves = append(shelves, Shelf{ID: "library", Title: "More Like Your Library", Subtitle: "Titles your books have most in common", Items: items})
	}

	// Popular New Releases / Popular Missing From Your Library, from the
	// bestseller charts of the library's main genres.
	newer, older := s.charts(ctx, libProducts)
	if items := f(newer); len(items) > 0 {
		shelves = append(shelves, Shelf{ID: "new", Title: "Popular New Releases", Subtitle: "Audible bestsellers from the last few months, in the genres you read", Items: items})
	}
	if items := f(older); len(items) > 0 {
		shelves = append(shelves, Shelf{ID: "popular", Title: "Popular Missing From Your Library", Subtitle: "Audible bestsellers in the genres you read", Items: items})
	}
	return shelves, nil
}

// nextInSeries finds, for each series in the library, the first book after
// the highest one you have.
func (s *Service) nextInSeries(ctx context.Context, lib []audible.Product, have map[int64]bool, f func([]audible.Product) []audible.Product) []audible.Product {
	series := map[string]bool{}
	var ids []string
	for _, p := range lib {
		for _, sr := range p.Series {
			if sr.ASIN != "" && !series[sr.ASIN] {
				series[sr.ASIN] = true
				ids = append(ids, sr.ASIN)
			}
		}
	}
	lists := parallel(ctx, ids, 6, func(id string) []audible.Product {
		out, _ := s.Audible.SeriesBooks(ctx, id)
		return out
	})
	var next []audible.Product
	for i, list := range lists {
		if len(list) == 0 {
			continue
		}
		owned := s.ownedIn(ctx, list, have)
		last := -1
		for j := range list {
			if owned[j] {
				last = j
			}
		}
		if last < 0 {
			continue
		}
		// The first one after it that isn't a box set of earlier books.
		for _, p := range list[last+1:] {
			if seq := seqOf(p, ids[i]); seq != "" && !strings.ContainsAny(seq, "-,") {
				next = append(next, p)
				break
			}
		}
	}
	sort.SliceStable(next, func(i, j int) bool { return next[i].Ratings > next[j].Ratings })
	return f(next)
}

func seqOf(p audible.Product, seriesASIN string) string {
	for _, sr := range p.Series {
		if sr.ASIN == seriesASIN {
			return sr.Sequence
		}
	}
	return ""
}

// ownedIn says which of these products the library has (any edition).
func (s *Service) ownedIn(ctx context.Context, ps []audible.Product, have map[int64]bool) []bool {
	recs := make([]books.Record, len(ps))
	for i, p := range ps {
		recs[i] = p.Record()
	}
	out := make([]bool, len(ps))
	ids, err := s.Books.LookupMany(ctx, recs)
	if err != nil {
		return out
	}
	for i, id := range ids {
		out[i] = id != 0 && have[id]
	}
	return out
}

// charts returns bestsellers from the library's top genres (and overall),
// split into recent releases and older ones, most popular first.
func (s *Service) charts(ctx context.Context, lib []audible.Product) (newer, older []audible.Product) {
	genres, err := s.Audible.ChartGenres(ctx)
	if err != nil {
		return nil, nil
	}
	bySlug := map[string]string{}
	for id, slug := range genres {
		bySlug[slug] = id
	}
	count := map[string]int{}
	for _, p := range lib {
		for _, g := range p.Genres {
			if id, ok := bySlug[audible.ChartSlug(g.Name)]; ok && g.Level == 0 {
				count[id]++
			}
		}
	}
	var top []string
	for id := range count {
		top = append(top, id)
	}
	sort.Slice(top, func(i, j int) bool { return count[top[i]] > count[top[j]] })
	// Literature & Fiction holds nearly every novel: too broad to say much.
	if len(top) > 1 {
		top = slices.DeleteFunc(top, func(id string) bool { return genres[id] == "literature-fiction-audiobooks" })
	}
	// Only genres a good part of the library is in (a fifth or more).
	top = slices.DeleteFunc(top, func(id string) bool { return count[id]*5 < len(lib) })
	top = top[:min(len(top), 3)]
	for _, id := range top {
		s.Log.Debug("discover: library genre", "chart", genres[id], "books", count[id])
	}
	lists := parallel(ctx, top, 3, func(id string) []audible.Product {
		asins, err := s.Audible.Chart(ctx, id, 3)
		if err != nil {
			return nil
		}
		ps, _ := s.Audible.Products(ctx, asins)
		return ps
	})
	// Round-robin across genres, so the top genre doesn't crowd out the rest.
	cut := time.Now().AddDate(0, 0, -newDays).Format("2006-01-02")
	seen := map[string]bool{}
	for i := 0; ; i++ {
		more := false
		for _, l := range lists {
			if i >= len(l) {
				continue
			}
			more = true
			p := l[i]
			if seen[p.ASIN] {
				continue
			}
			seen[p.ASIN] = true
			if p.ReleaseDate >= cut {
				newer = append(newer, p)
			} else {
				older = append(older, p)
			}
		}
		if !more {
			break
		}
	}
	return newer, older
}

// filter drops what the library has or asked for, other languages, adult
// titles, pre-orders and repeats, keeps two books per author, and stops at
// a shelf's worth.
func (s *Service) filter(ctx context.Context, have map[int64]bool, lib libTaste) func([]audible.Product) []audible.Product {
	lang := regionLanguage(s.Audible.Region())
	today := time.Now().Format("2006-01-02")
	return func(ps []audible.Product) []audible.Product {
		var keep []audible.Product
		for _, p := range ps {
			if p.Adult || p.Title == "" || (p.Language != "" && !strings.EqualFold(p.Language, lang)) {
				continue
			}
			if p.ReleaseDate != "" && p.ReleaseDate > today {
				continue
			}
			if lib.titles[itemKey(p)] || lib.avoids(p) {
				continue
			}
			keep = append(keep, p)
		}
		recs := make([]books.Record, len(keep))
		for i, p := range keep {
			recs[i] = p.Record()
		}
		ids, err := s.Books.LookupMany(ctx, recs)
		if err != nil {
			ids = make([]int64, len(keep))
		}
		seen := map[string]bool{}
		authors := map[string]int{}
		out := []audible.Product{}
		for i, p := range keep {
			if ids[i] != 0 && have[ids[i]] {
				continue
			}
			k := itemKey(p)
			a := ""
			if len(p.Authors) > 0 {
				a = work.Normalize(p.Authors[0])
			}
			if seen[k] || authors[a] >= maxPerAuthor {
				continue
			}
			seen[k] = true
			authors[a]++
			out = append(out, p)
			if len(out) == perShelf {
				break
			}
		}
		return out
	}
}

// libTaste is what the library says about what to leave out: its own
// titles (any edition), and genres it doesn't read.
type libTaste struct {
	titles map[string]bool
	genres map[string]int // books per top Audible category, by name
	books  int
}

// Top categories that are a strong signal on their own: suggested only when
// they're a real part of the library (8% or more of its books).
var pickyGenres = []string{"Romance", "Erotica"}

func (t libTaste) avoids(p audible.Product) bool {
	for _, g := range p.Genres {
		if g.Level == 0 && slices.Contains(pickyGenres, g.Name) && t.genres[g.Name]*100 < t.books*8 {
			return true
		}
	}
	return false
}

func (s *Service) taste(lib []libBook, products []audible.Product) libTaste {
	t := libTaste{titles: map[string]bool{}, genres: map[string]int{}, books: len(products)}
	for _, b := range lib {
		t.titles[titleKey(b.title, []string{b.author})] = true
	}
	for _, p := range products {
		t.titles[itemKey(p)] = true
		for _, g := range p.Genres {
			if g.Level == 0 {
				t.genres[g.Name]++
			}
		}
	}
	return t
}

// itemKey: the same book in another edition or narration is the same item
// ("Harry Potter and the Sorcerer's Stone, Book 1" and "… (Full-Cast
// Edition)").
func itemKey(p audible.Product) string {
	return titleKey(p.Title, p.Authors)
}

var reEditionNote = regexp.MustCompile(`\s*[\(\[][^\)\]]*[\)\]]|[:,].*$`)

func titleKey(title string, authors []string) string {
	a := ""
	if len(authors) > 0 {
		a = lastWord(work.Normalize(authors[0]))
	}
	return a + "|" + work.Normalize(reEditionNote.ReplaceAllString(work.ShortTitle(title, ""), ""))
}

func lastWord(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

func regionLanguage(region string) string {
	switch region {
	case "de":
		return "german"
	case "fr":
		return "french"
	case "it":
		return "italian"
	case "es":
		return "spanish"
	case "jp":
		return "japanese"
	}
	return "english"
}

// parallel maps fn over in with n at a time, keeping the order.
func parallel[T, R any](ctx context.Context, in []T, n int, fn func(T) R) []R {
	out := make([]R, len(in))
	sem := make(chan struct{}, n)
	var wg sync.WaitGroup
	for i, v := range in {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			out[i] = fn(v)
		}()
	}
	wg.Wait()
	return out
}
