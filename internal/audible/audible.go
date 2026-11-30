// Package audible reads Audible's public catalog API (no account needed):
// search, and product lookup by ASIN. Results are cached briefly in memory.
package audible

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/work"
)

// Regions and their catalog domains.
var Regions = map[string]string{
	"us": "com", "uk": "co.uk", "ca": "ca", "au": "com.au", "de": "de",
	"fr": "fr", "it": "it", "es": "es", "in": "in", "jp": "co.jp",
}

// Main catalog language per region.
var regionLanguage = map[string]string{
	"us": "english", "uk": "english", "ca": "english", "au": "english", "in": "english",
	"de": "german", "fr": "french", "it": "italian", "es": "spanish", "jp": "japanese",
}

// Sisters are the other stores in a region's language, nearest first: a copy
// bought in one can be a recording or cut the others don't sell.
func Sisters(region string) []string {
	var out []string
	for _, r := range []string{"us", "uk", "ca", "au", "in"} {
		if r != region && regionLanguage[r] == regionLanguage[region] {
			out = append(out, r)
		}
	}
	return out
}

const responseGroups = "contributors,media,product_attrs,product_desc,product_extended_attrs,series,rating,category_ladders"

type Client struct {
	region string
	base   string
	http   *http.Client

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	at  time.Time
	ttl time.Duration
	val any
}

const (
	cacheTTL = 15 * time.Minute
	cacheMax = 4096
)

func New(region string) (*Client, error) {
	region = strings.ToLower(strings.TrimSpace(region))
	if region == "" {
		region = "us"
	}
	dom, ok := Regions[region]
	if !ok {
		return nil, fmt.Errorf("unknown Audible region %q", region)
	}
	return &Client{
		region: region,
		base:   "https://api.audible." + dom + "/1.0/catalog/products",
		http:   &http.Client{Timeout: 20 * time.Second},
		cache:  map[string]cached{},
	}, nil
}

// WithBaseURL points the client at a test server.
func (c *Client) WithBaseURL(u string) *Client { c.base = strings.TrimRight(u, "/"); return c }

func (c *Client) Region() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.region
}

// SetRegion switches the catalog region (Settings), dropping cached results.
func (c *Client) SetRegion(region string) error {
	n, err := New(region)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.region, c.base = n.region, n.base
	clear(c.cache)
	return nil
}

func (c *Client) endpoint() (base, region string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.base, c.region
}

// Product is one audiobook edition.
type Product struct {
	ASIN        string   `json:"asin"`
	Title       string   `json:"title"`
	Subtitle    string   `json:"subtitle,omitempty"`
	Authors     []string `json:"authors"`
	Narrators   []string `json:"narrators"`
	Series      []Series `json:"series,omitempty"`
	RuntimeMin  int      `json:"runtimeMin"`
	Language    string   `json:"language,omitempty"`
	Abridged    bool     `json:"abridged,omitempty"`
	ReleaseDate string   `json:"releaseDate,omitempty"`
	Publisher   string   `json:"publisher,omitempty"`
	Summary     string   `json:"summary,omitempty"` // plain text
	CoverURL    string   `json:"coverUrl,omitempty"`
	Rating      float64  `json:"rating,omitempty"`  // average stars
	Ratings     int      `json:"ratings,omitempty"` // how many people rated it
	Genres      []Genre  `json:"genres,omitempty"`  // Audible categories, broadest first
	Adult       bool     `json:"-"`
}

// Genre is one Audible category.
type Genre struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Level int    `json:"-"` // 0: a top category
}

type Series struct {
	ASIN     string `json:"asin,omitempty"`
	Name     string `json:"name"`
	Sequence string `json:"sequence,omitempty"`
}

// WorkSeries converts Audible series to the identity package's form.
func WorkSeries(ss []Series) []work.Series {
	var out []work.Series
	for _, s := range ss {
		out = append(out, work.Series{Name: s.Name, Sequence: s.Sequence})
	}
	return out
}

// Record is the product as a book record for identity matching.
func (p Product) Record() books.Record {
	it := work.Item{Title: p.Title, Subtitle: p.Subtitle, Authors: p.Authors, Abridged: p.Abridged, Series: WorkSeries(p.Series)}
	return books.Record{Item: it, ASIN: p.ASIN, CoverURL: p.CoverURL, DurationSec: p.RuntimeMin * 60}
}

// raw is the part of Audible's product JSON llibro uses.
type raw struct {
	ASIN      string `json:"asin"`
	Title     string `json:"title"`
	Subtitle  string `json:"subtitle"`
	Authors   []name `json:"authors"`
	Narrators []name `json:"narrators"`
	Series    []struct {
		ASIN     string `json:"asin"`
		Title    string `json:"title"`
		Sequence string `json:"sequence"`
	} `json:"series"`
	RuntimeLengthMin    int               `json:"runtime_length_min"`
	Language            string            `json:"language"`
	FormatType          string            `json:"format_type"`
	ContentDeliveryType string            `json:"content_delivery_type"`
	ContentType         string            `json:"content_type"`
	ReleaseDate         string            `json:"release_date"`
	PublisherName       string            `json:"publisher_name"`
	PublisherSummary    string            `json:"publisher_summary"`
	MerchandisingSum    string            `json:"merchandising_summary"`
	ProductImages       map[string]string `json:"product_images"`
	IsAdult             bool              `json:"is_adult_product"`
	Rating              struct {
		Overall struct {
			Average looseFloat `json:"display_average_rating"`
			Count   int        `json:"num_ratings"`
		} `json:"overall_distribution"`
	} `json:"rating"`
	CategoryLadders []struct {
		Ladder []Genre `json:"ladder"`
	} `json:"category_ladders"`
}

type name struct {
	ASIN string `json:"asin"`
	Name string `json:"name"`
}

// isBook filters out podcasts, series parents and other non-book products.
func (r raw) isBook() bool {
	switch r.ContentDeliveryType {
	case "SinglePartBook", "MultiPartBook", "":
	default:
		return false
	}
	return r.ContentType == "" || strings.EqualFold(r.ContentType, "Product") || strings.EqualFold(r.ContentType, "Performance")
}

func (r raw) product() Product {
	p := Product{
		ASIN: r.ASIN, Title: strings.TrimSpace(r.Title), Subtitle: strings.TrimSpace(r.Subtitle),
		RuntimeMin: r.RuntimeLengthMin, Language: r.Language, ReleaseDate: r.ReleaseDate,
		Publisher: r.PublisherName, Abridged: strings.EqualFold(r.FormatType, "abridged"),
		Authors: []string{}, Narrators: []string{},
	}
	for _, a := range r.Authors {
		p.Authors = append(p.Authors, a.Name)
	}
	for _, n := range r.Narrators {
		p.Narrators = append(p.Narrators, n.Name)
	}
	for _, s := range r.Series {
		p.Series = append(p.Series, Series{ASIN: s.ASIN, Name: s.Title, Sequence: s.Sequence})
	}
	summary := r.PublisherSummary
	if summary == "" {
		summary = r.MerchandisingSum
	}
	p.Summary = plain(summary)
	p.Adult = r.IsAdult
	p.Rating, p.Ratings = float64(r.Rating.Overall.Average), r.Rating.Overall.Count
	// Each ladder is a path from a top category down; keep every category
	// once, top levels first.
	seen := map[string]bool{}
	for depth := 0; depth < 3; depth++ {
		for _, l := range r.CategoryLadders {
			if depth < len(l.Ladder) && !seen[l.Ladder[depth].Name] {
				seen[l.Ladder[depth].Name] = true
				g := l.Ladder[depth]
				g.Level = depth
				p.Genres = append(p.Genres, g)
			}
		}
	}
	// Largest available image; Audible serves any size by rewriting the
	// "._SL500_." part of the URL.
	for _, k := range []string{"1024", "500", "252"} {
		if u := r.ProductImages[k]; u != "" {
			p.CoverURL = u
			break
		}
	}
	return p
}

var (
	reTags  = regexp.MustCompile(`<[^>]*>`)
	reSpace = regexp.MustCompile(`\s+`)
)

var (
	breaks   = strings.NewReplacer("</p>", "\n\n", "<br>", "\n", "<br/>", "\n")
	entities = strings.NewReplacer("&amp;", "&", "&quot;", `"`, "&#39;", "'", "&lt;", "<", "&gt;", ">", "&nbsp;", " ")
)

func plain(html string) string {
	s := reTags.ReplaceAllString(breaks.Replace(html), "")
	s = entities.Replace(s)
	var out []string
	for _, para := range strings.Split(s, "\n\n") {
		if p := strings.TrimSpace(reSpace.ReplaceAllString(para, " ")); p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n\n")
}

// Search returns books matching free text (title, author, narrator, series).
func (c *Client) Search(ctx context.Context, q string, limit int) ([]Product, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []Product{}, nil
	}
	return c.searchBy(ctx, url.Values{"keywords": {q}}, limit)
}

// searchBy runs one catalog search with the given fields (keywords, title,
// author, narrator).
func (c *Client) searchBy(ctx context.Context, fields url.Values, limit int) ([]Product, error) {
	limit = max(1, min(limit, 50))
	key := "s:" + strings.ToLower(fields.Encode()) + ":" + strconv.Itoa(limit)
	if v, ok := c.cached(key); ok {
		return v.([]Product), nil
	}
	v := url.Values{
		"num_results":      {strconv.Itoa(limit)},
		"products_sort_by": {"Relevance"},
		"response_groups":  {responseGroups},
		"image_sizes":      {"500,1024"},
	}
	for k, vs := range fields {
		v[k] = vs
	}
	var r struct {
		Products []raw `json:"products"`
	}
	base, region := c.endpoint()
	if err := c.get(ctx, base+"?"+v.Encode(), &r); err != nil {
		return nil, err
	}
	// Keep the region's language; other languages only when nothing matches
	// (someone searching a Spanish title should still find it).
	lang := regionLanguage[region]
	var same, other []Product
	for _, p := range r.Products {
		if !p.isBook() || p.ASIN == "" {
			continue
		}
		if p.Language == "" || strings.EqualFold(p.Language, lang) {
			same = append(same, p.product())
		} else {
			other = append(other, p.product())
		}
	}
	out := same
	if len(out) == 0 {
		out = other
	}
	if out == nil {
		out = []Product{}
	}
	c.store(key, out)
	return out, nil
}

// ErrNotFound means Audible has no such product in this region.
var ErrNotFound = errors.New("not found on Audible")

// Product looks up one edition by ASIN.
func (c *Client) Product(ctx context.Context, asin string) (Product, error) {
	asin = strings.ToUpper(strings.TrimSpace(asin))
	key := "p:" + asin
	if v, ok := c.cached(key); ok {
		return v.(Product), nil
	}
	v := url.Values{"response_groups": {responseGroups}, "image_sizes": {"500,1024"}}
	var r struct {
		Product raw `json:"product"`
	}
	base, _ := c.endpoint()
	if err := c.get(ctx, base+"/"+url.PathEscape(asin)+"?"+v.Encode(), &r); err != nil {
		return Product{}, err
	}
	// Unknown ASINs come back 200 with an empty product.
	if r.Product.Title == "" {
		return Product{}, ErrNotFound
	}
	p := r.Product.product()
	c.store(key, p)
	return p, nil
}

func (c *Client) get(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "llibro")
	res, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("audible: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("audible: %s %s", res.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}

func (c *Client) cached(key string) (any, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.cache[key]
	if !ok || time.Since(e.at) > e.ttl {
		return nil, false
	}
	return e.val, true
}

func (c *Client) store(key string, val any) { c.storeFor(key, val, cacheTTL) }

func (c *Client) storeFor(key string, val any, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.cache) >= cacheMax {
		// Drop expired entries; if still full, drop everything (cheap, rare).
		for k, e := range c.cache {
			if time.Since(e.at) > e.ttl {
				delete(c.cache, k)
			}
		}
		if len(c.cache) >= cacheMax {
			clear(c.cache)
		}
	}
	c.cache[key] = cached{at: time.Now(), ttl: ttl, val: val}
}

var (
	reASINToken = regexp.MustCompile(`(?i)^B0[0-9A-Z]{8}$`)
	reISBN10    = regexp.MustCompile(`(?i)^\d{9}[\dX]$`)
	reISBN13    = regexp.MustCompile(`^97[89]\d{10}$`)
	reByAuthor  = regexp.MustCompile(`(?i)^(.+?)\s+by\s+(.+)$`)
	reNonWord   = regexp.MustCompile(`[^\pL\pN']+`)
	fillerWords = map[string]bool{"the": true, "a": true, "an": true, "of": true, "and": true, "audiobook": true, "unabridged": true, "book": true}
)

// isbn13To10 converts an ISBN-13 (978…) to the ISBN-10 Audible uses as an
// ASIN for many books.
func isbn13To10(isbn string) string {
	if !strings.HasPrefix(isbn, "978") {
		return ""
	}
	core := isbn[3:12]
	sum := 0
	for i, r := range core {
		sum += (10 - i) * int(r-'0')
	}
	check := (11 - sum%11) % 11
	if check == 10 {
		return core + "X"
	}
	return core + strconv.Itoa(check)
}

// Find is the forgiving search behind Discover: Audible IDs and ISBNs are
// looked up directly; "Title by Author" is split; when keywords find little,
// title, author and narrator searches and a simplified query fill in.
// Results are merged without duplicates, exact ID matches first.
func (c *Client) Find(ctx context.Context, q string, limit int) ([]Product, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []Product{}, nil
	}
	limit = max(1, min(limit, 50))
	var out []Product
	seen := map[string]bool{}
	add := func(ps ...Product) {
		for _, p := range ps {
			if !seen[p.ASIN] && len(out) < limit {
				seen[p.ASIN] = true
				out = append(out, p)
			}
		}
	}

	// 1. IDs anywhere in the query.
	var rest []string
	for _, tok := range strings.Fields(q) {
		t := strings.ToUpper(strings.ReplaceAll(strings.Trim(tok, ".,;:()[]"), "-", ""))
		var ids []string
		switch {
		case reASINToken.MatchString(t), reISBN10.MatchString(t):
			ids = []string{t}
		case reISBN13.MatchString(t):
			ids = []string{t, isbn13To10(t)}
		default:
			rest = append(rest, tok)
			continue
		}
		for _, id := range ids {
			if id == "" {
				continue
			}
			if p, err := c.Product(ctx, id); err == nil {
				add(p)
				break
			}
		}
	}
	if len(rest) == 0 {
		if len(out) == 0 {
			// Only an ID, and Audible didn't know it: try it as keywords.
			ps, err := c.searchBy(ctx, url.Values{"keywords": {q}}, limit)
			if err != nil {
				return nil, err
			}
			add(ps...)
		}
		return nonNil(out), nil
	}
	text := strings.Join(rest, " ")

	// 2. Keywords, the usual case.
	ps, err := c.searchBy(ctx, url.Values{"keywords": {text}}, limit)
	if err != nil {
		return nil, err
	}
	// 3. "Title by Author" reads better as fields.
	if m := reByAuthor.FindStringSubmatch(text); m != nil {
		if byFields, err := c.searchBy(ctx, url.Values{"title": {m[1]}, "author": {m[2]}}, limit); err == nil {
			add(byFields...)
		}
	}
	add(ps...)

	// 4. Few results: try the query as a title, an author, a narrator, and
	// simplified (no punctuation or filler words).
	if len(out) < 8 {
		var words []string
		for _, w := range strings.Fields(reNonWord.ReplaceAllString(strings.ToLower(text), " ")) {
			if !fillerWords[w] {
				words = append(words, w)
			}
		}
		simple := strings.Join(words, " ")
		tries := []url.Values{{"title": {text}}, {"author": {text}}, {"narrator": {text}}}
		if simple != "" && simple != strings.ToLower(text) {
			tries = append(tries, url.Values{"keywords": {simple}})
		}
		for _, f := range tries {
			if len(out) >= limit {
				break
			}
			if more, err := c.searchBy(ctx, f, limit); err == nil {
				add(more...)
			}
		}
	}
	return nonNil(out), nil
}

func nonNil(ps []Product) []Product {
	if ps == nil {
		return []Product{}
	}
	return ps
}

// ByAuthor lists an author's audiobooks, optionally only those a narrator
// reads (the candidates when a collection is split into books).
func (c *Client) ByAuthor(ctx context.Context, author, narrator string, limit int) ([]Product, error) {
	f := url.Values{"author": {author}}
	if narrator != "" {
		f.Set("narrator", narrator)
	}
	return c.searchBy(ctx, f, limit)
}
