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
	var r struct {
		Products []raw `json:"similar_products"`
	}
	base, _ := c.endpoint()
	if err := c.get(ctx, base+"/"+url.PathEscape(asin)+"/sims?"+v.Encode(), &r); err != nil {
		return nil, err
	}
	out := c.books(r.Products)
	c.storeFor(key, out, listTTL)
	return out, nil
}

// Products looks up many editions at once, in the order given; unknown
// ASINs are left out.
func (c *Client) Products(ctx context.Context, asins []string) ([]Product, error) {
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
	base, _ := c.endpoint()
	for len(missing) > 0 {
		chunk := missing[:min(len(missing), 40)]
		missing = missing[len(chunk):]
		v := url.Values{"asins": {strings.Join(chunk, ",")}, "response_groups": {responseGroups}, "image_sizes": {"500,1024"}}
		var r struct {
			Products []raw `json:"products"`
		}
		if err := c.get(ctx, base+"?"+v.Encode(), &r); err != nil {
			return nil, err
		}
		for _, p := range r.Products {
			if p.Title == "" || !p.isBook() {
				continue
			}
			pr := p.product()
			have[strings.ToUpper(pr.ASIN)] = pr
			c.storeFor("p:"+strings.ToUpper(pr.ASIN), pr, listTTL)
		}
	}
	out := []Product{}
	for _, a := range asins {
		if p, ok := have[strings.ToUpper(strings.TrimSpace(a))]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

// SeriesBooks returns a series' books in order (by its series ASIN).
func (c *Client) SeriesBooks(ctx context.Context, seriesASIN string) ([]Product, error) {
	key := "series:" + seriesASIN
	if v, ok := c.cached(key); ok {
		return v.([]Product), nil
	}
	var r struct {
		Product struct {
			Relationships []struct {
				ASIN     string `json:"asin"`
				To       string `json:"relationship_to_product"`
				Type     string `json:"relationship_type"`
				Sort     string `json:"sort"`
				Sequence string `json:"sequence"`
			} `json:"relationships"`
		} `json:"product"`
	}
	base, _ := c.endpoint()
	if err := c.get(ctx, base+"/"+url.PathEscape(seriesASIN)+"?response_groups=relationships", &r); err != nil {
		return nil, err
	}
	type kid struct {
		asin string
		sort float64
	}
	var kids []kid
	for _, rel := range r.Product.Relationships {
		if rel.To != "child" || rel.Type != "series" {
			continue
		}
		n, err := strconv.ParseFloat(rel.Sort, 64)
		if err != nil {
			n = 9999
		}
		kids = append(kids, kid{rel.ASIN, n})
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
	out, err := c.Products(ctx, asins)
	if err != nil {
		return nil, err
	}
	c.storeFor(key, out, listTTL)
	return out, nil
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
