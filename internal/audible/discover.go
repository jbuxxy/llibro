package audible

// Lists for Discover: similar titles, Audible's bestseller charts, a
// series' books, and many products at once. They change slowly, so answers
// are kept for hours.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const listTTL = 12 * time.Hour

// looseFloat reads a number Audible sends as a number, a string or "".
type looseFloat float64

func (f *looseFloat) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*f = 0
		return nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		*f = 0
		return nil
	}
	*f = looseFloat(v)
	return nil
}

// Similar returns Audible's "listeners also enjoyed" titles for an edition.
func (c *Client) Similar(ctx context.Context, asin string, n int) ([]Product, error) {
	asin = strings.ToUpper(strings.TrimSpace(asin))
	key := "sim:" + asin + ":" + strconv.Itoa(n)
	if v, ok := c.cached(key); ok {
		return v.([]Product), nil
	}
	v := url.Values{
		"similarity_type": {"RawSimilarities"},
		"num_results":     {strconv.Itoa(max(1, min(n, 50)))},
		"response_groups": {responseGroups},
		"image_sizes":     {"500,1024"},
	}
	var out []Product
	fromHome := false
	err := c.eachStore(func(base string, home bool) (bool, error) {
		var r struct {
			Products []raw `json:"similar_products"`
		}
		if err := c.get(ctx, base+"/"+url.PathEscape(asin)+"/sims?"+v.Encode(), &r); err != nil {
			return false, err
		}
		got := c.books(r.Products)
		// An empty list from the home store is the answer. An empty list from
		// a sister usually means that store doesn't have this ASIN.
		if len(got) == 0 {
			if home {
				out = got
				fromHome = true
				return true, nil
			}
			return false, ErrNotFound
		}
		out = got
		fromHome = home
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	ttl := listTTL
	if !fromHome {
		ttl = cacheTTL
	}
	c.storeFor(key, out, ttl)
	return out, nil
}

// Products looks up many editions at once, in the order given; unknown
// ASINs are left out.
func (c *Client) Products(ctx context.Context, asins []string) ([]Product, error) {
	out, _, err := c.products(ctx, asins)
	return out, err
}

// products is Products, and whether the list is whole: false when the home
// store was down, so books the other stores don't have may be left out.
func (c *Client) products(ctx context.Context, asins []string) (list []Product, whole bool, err error) {
	have := map[string]Product{}
	var missing []string
	for _, a := range asins {
		a = strings.ToUpper(strings.TrimSpace(a))
		if v, ok := c.cached("p:" + a); ok {
			have[a] = v.(Product)
		} else if a != "" {
			missing = append(missing, a)
		}
	}
	// Home first. When it's down, ask the other stores and keep whatever
	// editions they have (an ISBN is the same book; a store-specific ASIN
	// is left out).
	regions := c.stores()
	var homeErr error
	for i, region := range regions {
		if len(missing) == 0 {
			break
		}
		base := c.baseFor(region)
		left := missing
		missing = nil
		var failed error
		for len(left) > 0 {
			chunk := left[:min(len(left), 40)]
			left = left[len(chunk):]
			v := url.Values{"asins": {strings.Join(chunk, ",")}, "response_groups": {responseGroups}, "image_sizes": {"500,1024"}}
			var r struct {
				Products []raw `json:"products"`
			}
			if err := c.get(ctx, base+"?"+v.Encode(), &r); err != nil {
				failed = err
				left = append(chunk, left...)
				break
			}
			found := map[string]bool{}
			ttl := listTTL
			if i > 0 {
				ttl = cacheTTL
			}
			for _, p := range r.Products {
				if p.Title == "" || !p.isBook() {
					continue
				}
				pr := p.product()
				id := strings.ToUpper(pr.ASIN)
				have[id] = pr
				found[id] = true
				c.storeFor("p:"+id, pr, ttl)
			}
			for _, a := range chunk {
				if !found[strings.ToUpper(a)] {
					missing = append(missing, a)
				}
			}
		}
		if failed == nil {
			if i == 0 {
				break
			}
			continue
		}
		missing = append(missing, left...)
		if i == 0 {
			homeErr = failed
		}
		if !errors.Is(failed, ErrUnavailable) {
			return nil, false, failed
		}
	}
	if len(have) == 0 && homeErr != nil {
		return nil, false, homeErr
	}
	out := []Product{}
	for _, a := range asins {
		if p, ok := have[strings.ToUpper(strings.TrimSpace(a))]; ok {
			out = append(out, p)
		}
	}
	return out, homeErr == nil, nil
}

// SeriesBooks returns a series' books in order (by its series ASIN).
func (c *Client) SeriesBooks(ctx context.Context, seriesASIN string) ([]Product, error) {
	key := "series:" + seriesASIN
	if v, ok := c.cached(key); ok {
		return v.([]Product), nil
	}
	type rel struct {
		ASIN     string `json:"asin"`
		To       string `json:"relationship_to_product"`
		Type     string `json:"relationship_type"`
		Sort     string `json:"sort"`
		Sequence string `json:"sequence"`
	}
	var kids []struct {
		asin string
		sort float64
	}
	fromHome := false
	err := c.eachStore(func(base string, home bool) (bool, error) {
		var r struct {
			Product struct {
				Title         string `json:"title"`
				Relationships []rel  `json:"relationships"`
			} `json:"product"`
		}
		if err := c.get(ctx, base+"/"+url.PathEscape(seriesASIN)+"?response_groups=product_desc,relationships", &r); err != nil {
			return false, err
		}
		var got []struct {
			asin string
			sort float64
		}
		for _, rel := range r.Product.Relationships {
			if rel.To != "child" || rel.Type != "series" {
				continue
			}
			n, err := strconv.ParseFloat(rel.Sort, 64)
			if err != nil {
				n = 9999
			}
			got = append(got, struct {
				asin string
				sort float64
			}{rel.ASIN, n})
		}
		// No title and no children: this store doesn't have the series.
		// The home store saying that is the answer.
		if r.Product.Title == "" && len(got) == 0 {
			return false, ErrNotFound
		}
		kids = got
		fromHome = home
		return true, nil
	})
	if err != nil {
		return nil, err
	}
	// Few books per series: a simple insertion sort keeps the order stable.
	for i := 1; i < len(kids); i++ {
		for j := i; j > 0 && kids[j].sort < kids[j-1].sort; j-- {
			kids[j], kids[j-1] = kids[j-1], kids[j]
		}
	}
	asins := make([]string, len(kids))
	for i, k := range kids {
		asins[i] = k.asin
	}
	out, whole, err := c.products(ctx, asins)
	if err != nil {
		return nil, err
	}
	if !whole {
		return out, nil // ask again next time: some books may be missing from it
	}
	ttl := listTTL
	if !fromHome {
		ttl = cacheTTL
	}
	c.storeFor(key, out, ttl)
	return out, nil
}

// SeriesByName finds a series on a store that's up, by its name, when the
// series ASIN belongs to a store that can't be reached. Names differ by a
// word across stores ("The Side-Step Trilogy" and the same books), so the
// match is the series name the search results actually carry.
func (c *Client) SeriesByName(ctx context.Context, name string) ([]Product, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrNotFound
	}
	ps, err := c.Search(ctx, name, 25)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	best, id := 0, ""
	for _, p := range ps {
		for _, s := range p.Series {
			if s.ASIN == "" || !strings.EqualFold(strings.TrimSpace(s.Name), name) {
				continue
			}
			counts[s.ASIN]++
			if counts[s.ASIN] > best {
				best = counts[s.ASIN]
				id = s.ASIN
			}
		}
	}
	if id == "" {
		return nil, ErrNotFound
	}
	return c.SeriesBooks(ctx, id)
}

// ErrNoCharts: this region's Audible site has no bestseller chart pages
// Llibro can read.
var ErrNoCharts = errors.New("no Audible charts for this region")

var (
	reDataASIN  = regexp.MustCompile(`data-asin="([0-9A-Z]{10})"`)
	reChartLink = regexp.MustCompile(`href="/charts/best/([a-z0-9-]+)/(\d+)`)
)

// ChartGenres lists the categories with a bestseller chart (Audible's top
// level), by ID, with the page name their chart lives at
// ("science-fiction-fantasy-audiobooks"; see ChartSlug).
func (c *Client) ChartGenres(ctx context.Context) (map[string]string, error) {
	_, region := c.endpoint()
	if region != "us" {
		return nil, ErrNoCharts
	}
	if v, ok := c.cached("chart-genres"); ok {
		return v.(map[string]string), nil
	}
	body, err := c.page(ctx, "https://www.audible.com/charts/best")
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	for _, m := range reChartLink.FindAllStringSubmatch(body, -1) {
		out[m[2]] = m[1]
	}
	if len(out) == 0 {
		return nil, ErrNoCharts
	}
	c.storeFor("chart-genres", out, listTTL)
	return out, nil
}

// Chart returns the ASINs on Audible's bestseller chart, overall (category
// "") or for one top-level category (see ChartGenres), most popular first:
// Audible's own list, read from its web page (the catalog API has no
// popularity order).
func (c *Client) Chart(ctx context.Context, category string, pages int) ([]string, error) {
	_, region := c.endpoint()
	if region != "us" {
		return nil, ErrNoCharts
	}
	key := "chart:" + category + ":" + strconv.Itoa(pages)
	if v, ok := c.cached(key); ok {
		return v.([]string), nil
	}
	path := "https://www.audible.com/charts/best"
	if category != "" {
		genres, err := c.ChartGenres(ctx)
		if err != nil {
			return nil, err
		}
		slug, ok := genres[category]
		if !ok {
			return nil, ErrNoCharts
		}
		path += "/" + slug + "/" + url.PathEscape(category)
	}
	seen := map[string]int{}
	var out []string
	for page := 1; page <= max(1, pages); page++ {
		u := path
		if page > 1 {
			u += "?page=" + strconv.Itoa(page)
		}
		body, err := c.page(ctx, u)
		if err != nil {
			if page == 1 {
				return nil, err
			}
			break
		}
		for _, m := range reDataASIN.FindAllStringSubmatch(body, -1) {
			seen[m[1]]++
			if seen[m[1]] == 1 {
				out = append(out, m[1])
			}
		}
	}
	if len(out) == 0 {
		return nil, ErrNoCharts
	}
	c.storeFor(key, out, listTTL)
	return out, nil
}

func (c *Client) page(ctx context.Context, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; llibro)")
	req.Header.Set("Accept", "text/html")
	res, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("audible: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("audible chart: %s", res.Status)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	return string(b), err
}

// books keeps the products that are books, as Products.
func (c *Client) books(rs []raw) []Product {
	out := []Product{}
	for _, p := range rs {
		if p.ASIN == "" || !p.isBook() {
			continue
		}
		pr := p.product()
		c.storeFor("p:"+strings.ToUpper(pr.ASIN), pr, listTTL)
		out = append(out, pr)
	}
	return out
}

var reSlugJunk = regexp.MustCompile(`[^a-z0-9]+`)

// ChartSlug is the chart page name for a top category's name:
// "Mystery, Thriller & Suspense" → "mystery-thriller-suspense-audiobooks".
// (Audible files the same category under different IDs, so names are what
// match.)
func ChartSlug(name string) string {
	s := strings.ToLower(strings.ReplaceAll(name, "'", ""))
	return strings.Trim(reSlugJunk.ReplaceAllString(s, "-"), "-") + "-audiobooks"
}
