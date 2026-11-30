// Package indexer searches Prowlarr, Jackett and Torznab/Newznab feeds for
// audiobook releases, and scores each release against the wanted book.
package indexer

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"github.com/jbuxxy/llibro/internal/download"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/httpx"
)

// Release is one downloadable result from an indexer.
type Release struct {
	Title       string    `json:"title"`
	Indexer     string    `json:"indexer"`
	IndexerID   int       `json:"indexerId,omitempty"` // Prowlarr's own indexer id
	Protocol    string    `json:"protocol"`            // torrent | usenet
	Size        int64     `json:"size"`
	Seeders     int       `json:"seeders"`
	Leechers    int       `json:"leechers"`
	GUID        string    `json:"guid"`
	InfoHash    string    `json:"infoHash,omitempty"`
	DownloadURL string    `json:"-"` // may carry an API key: never sent to browsers
	MagnetURL   string    `json:"-"`
	Categories  []int     `json:"categories,omitempty"`
	PublishDate time.Time `json:"publishDate"`
	Priority    int       `json:"priority"` // lower is preferred (Prowlarr convention)
	SourceID    int64     `json:"-"`        // the llibro indexer config it came from
	SourceURL   string    `json:"-"`        // that config's base URL (for 127.0.0.1 links)
	// NoPeers: the magnet lookup got no answer from any peer, so it's
	// likely dead whatever seeder count the indexer shows.
	NoPeers bool `json:"noPeers,omitempty"`
}

// Config is one configured source.
type Config struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"` // prowlarr | torznab | newznab
	URL        string `json:"url"`
	APIKey     string `json:"apiKey,omitempty"`
	Categories string `json:"categories"`
	Priority   int    `json:"priority"`
	Enabled    bool   `json:"enabled"`
}

func (c Config) cats() []string {
	var out []string
	for _, p := range strings.Split(c.Categories, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		out = []string{"3030"}
	}
	return out
}

var httpClient = &http.Client{Timeout: 90 * time.Second}

// Search queries one source.
func Search(ctx context.Context, c Config, query string) ([]Release, error) {
	switch c.Kind {
	case "prowlarr":
		return searchProwlarr(ctx, c, query)
	case "torznab", "newznab":
		return searchNewznab(ctx, c, query)
	}
	return nil, fmt.Errorf("unknown indexer kind %q", c.Kind)
}

func getBody(ctx context.Context, u string, header map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := httpClient.Do(req)
	if err != nil {
		return nil, httpx.Redact(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(b))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return nil, fmt.Errorf("%s: %s", res.Status, msg)
	}
	return b, nil
}

// Prowlarr's own search API fans out to every indexer it has.
func searchProwlarr(ctx context.Context, c Config, query string) ([]Release, error) {
	q := url.Values{"query": {query}, "type": {"search"}, "limit": {"100"}}
	for _, cat := range c.cats() {
		q.Add("categories", cat)
	}
	b, err := getBody(ctx, strings.TrimRight(c.URL, "/")+"/api/v1/search?"+q.Encode(), map[string]string{"X-Api-Key": c.APIKey})
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	rs, err := parseProwlarr(b, c)
	if err != nil {
		return nil, err
	}
	// Each Prowlarr indexer's own priority (Prowlarr: lower is preferred),
	// so a preferred indexer like AudioBookBay ranks higher.
	if prio := prowlarrPriorities(ctx, c); len(prio) > 0 {
		for i := range rs {
			if p, ok := prio[rs[i].IndexerID]; ok {
				rs[i].Priority = p
			}
		}
	}
	return rs, nil
}

var (
	prioMu    sync.Mutex
	prioCache = map[string]struct {
		at   time.Time
		prio map[int]int
	}{}
)

// prowlarrPriorities maps Prowlarr indexer ids to their priority, asked at
// most every 10 minutes. Empty if Prowlarr won't say.
func prowlarrPriorities(ctx context.Context, c Config) map[int]int {
	key := c.URL + "|" + c.APIKey
	prioMu.Lock()
	if e, ok := prioCache[key]; ok && time.Since(e.at) < 10*time.Minute {
		prioMu.Unlock()
		return e.prio
	}
	prioMu.Unlock()
	b, err := getBody(ctx, strings.TrimRight(c.URL, "/")+"/api/v1/indexer", map[string]string{"X-Api-Key": c.APIKey})
	if err != nil {
		return nil
	}
	var list []struct {
		ID       int `json:"id"`
		Priority int `json:"priority"`
	}
	if json.Unmarshal(b, &list) != nil {
		return nil
	}
	prio := map[int]int{}
	for _, x := range list {
		prio[x.ID] = x.Priority
	}
	prioMu.Lock()
	prioCache[key] = struct {
		at   time.Time
		prio map[int]int
	}{time.Now(), prio}
	prioMu.Unlock()
	return prio
}

func parseProwlarr(b []byte, c Config) ([]Release, error) {
	var rs []struct {
		Title       string    `json:"title"`
		Size        int64     `json:"size"`
		Seeders     *int      `json:"seeders"`
		Leechers    *int      `json:"leechers"`
		Protocol    string    `json:"protocol"`
		Indexer     string    `json:"indexer"`
		IndexerID   int       `json:"indexerId"`
		GUID        string    `json:"guid"`
		InfoHash    string    `json:"infoHash"`
		DownloadURL string    `json:"downloadUrl"`
		MagnetURL   string    `json:"magnetUrl"`
		PublishDate time.Time `json:"publishDate"`
		Categories  []struct {
			ID int `json:"id"`
		} `json:"categories"`
	}
	if err := json.Unmarshal(b, &rs); err != nil {
		return nil, fmt.Errorf("%s: unexpected response: %w", c.Name, err)
	}
	out := make([]Release, 0, len(rs))
	for _, r := range rs {
		rel := Release{
			Title: cleanTitle(r.Title), Indexer: r.Indexer, IndexerID: r.IndexerID, Protocol: r.Protocol,
			Size: r.Size, GUID: r.GUID, InfoHash: strings.ToLower(r.InfoHash), DownloadURL: r.DownloadURL,
			MagnetURL: r.MagnetURL, PublishDate: r.PublishDate, Priority: c.Priority,
		}
		if r.Seeders != nil {
			rel.Seeders = *r.Seeders
		}
		if r.Leechers != nil {
			rel.Leechers = *r.Leechers
		}
		for _, cat := range r.Categories {
			rel.Categories = append(rel.Categories, cat.ID)
		}
		out = append(out, fixLinks(rel))
	}
	return out, nil
}

// Torznab (torrents) and Newznab (usenet) share one XML format.
func searchNewznab(ctx context.Context, c Config, query string) ([]Release, error) {
	base := strings.TrimRight(c.URL, "/")
	if !strings.HasSuffix(base, "/api") {
		base += "/api"
	}
	q := url.Values{"t": {"search"}, "q": {query}, "cat": {strings.Join(c.cats(), ",")}, "limit": {"100"}}
	if c.APIKey != "" {
		q.Set("apikey", c.APIKey)
	}
	b, err := getBody(ctx, base+"?"+q.Encode(), nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.Name, err)
	}
	return parseNewznab(b, c)
}

type rss struct {
	Channel struct {
		Items []struct {
			Title     string `xml:"title"`
			GUID      string `xml:"guid"`
			Link      string `xml:"link"`
			PubDate   string `xml:"pubDate"`
			Size      int64  `xml:"size"`
			Enclosure struct {
				URL    string `xml:"url,attr"`
				Length int64  `xml:"length,attr"`
			} `xml:"enclosure"`
			Attrs []struct {
				Name  string `xml:"name,attr"`
				Value string `xml:"value,attr"`
			} `xml:"attr"`
			JackettIndexer string `xml:"jackettindexer"`
		} `xml:"item"`
	} `xml:"channel"`
	Error *struct {
		Code        string `xml:"code,attr"`
		Description string `xml:"description,attr"`
	} `xml:"error"`
}

func parseNewznab(b []byte, c Config) ([]Release, error) {
	var doc rss
	if err := xml.Unmarshal(b, &doc); err != nil {
		// Newznab errors are a bare <error> root.
		var e struct {
			Description string `xml:"description,attr"`
		}
		if xml.Unmarshal(b, &e) == nil && e.Description != "" {
			return nil, fmt.Errorf("%s: %s", c.Name, e.Description)
		}
		return nil, fmt.Errorf("%s: unexpected response: %w", c.Name, err)
	}
	protocol := "torrent"
	if c.Kind == "newznab" {
		protocol = "usenet"
	}
	var out []Release
	for _, it := range doc.Channel.Items {
		r := Release{
			Title: cleanTitle(it.Title), Indexer: c.Name, Protocol: protocol, GUID: it.GUID,
			DownloadURL: it.Enclosure.URL, Size: it.Size, Priority: c.Priority,
		}
		if r.DownloadURL == "" {
			r.DownloadURL = it.Link
		}
		if r.Size == 0 {
			r.Size = it.Enclosure.Length
		}
		if it.JackettIndexer != "" {
			r.Indexer = it.JackettIndexer
		}
		if t, err := time.Parse(time.RFC1123Z, it.PubDate); err == nil {
			r.PublishDate = t
		}
		for _, a := range it.Attrs {
			switch a.Name {
			case "seeders":
				r.Seeders, _ = strconv.Atoi(a.Value)
			case "peers":
				if p, err := strconv.Atoi(a.Value); err == nil && r.Seeders <= p {
					r.Leechers = p - r.Seeders
				}
			case "size":
				if r.Size == 0 {
					r.Size, _ = strconv.ParseInt(a.Value, 10, 64)
				}
			case "infohash":
				r.InfoHash = strings.ToLower(a.Value)
			case "magneturl":
				r.MagnetURL = a.Value
			case "category":
				if n, err := strconv.Atoi(a.Value); err == nil {
					r.Categories = append(r.Categories, n)
				}
			}
		}
		if strings.HasPrefix(r.DownloadURL, "magnet:") && r.MagnetURL == "" {
			r.MagnetURL = r.DownloadURL
		}
		out = append(out, fixLinks(r))
	}
	return out, nil
}

// cleanTitle decodes entities (some indexers double-encode: "&amp;039;").
func cleanTitle(s string) string {
	s = strings.ReplaceAll(s, "&039;", "'")
	for range 2 {
		s = html.UnescapeString(s)
	}
	return strings.Join(strings.Fields(s), " ")
}

// fixLinks tidies a release's links. Prowlarr sometimes gives no download
// link and a "magnet" link that is really an http link to itself (which
// redirects to the magnet): that's the download link. A magnet in the GUID
// (The Pirate Bay's) is kept as the magnet, to fall back on.
func fixLinks(r Release) Release {
	if r.MagnetURL != "" && !strings.HasPrefix(r.MagnetURL, "magnet:") {
		if r.DownloadURL == "" {
			r.DownloadURL = r.MagnetURL
		}
		r.MagnetURL = ""
	}
	if r.MagnetURL == "" && strings.HasPrefix(r.GUID, "magnet:") {
		r.MagnetURL = r.GUID
	}
	if r.InfoHash == "" && r.MagnetURL != "" {
		r.InfoHash = download.MagnetHash(r.MagnetURL)
	}
	return r
}
