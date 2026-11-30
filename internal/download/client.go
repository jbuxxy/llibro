// Package download hands releases to download clients (qBittorrent,
// SABnzbd) and reads back their progress.
package download

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/httpx"
)

// Config is one configured client.
type Config struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"` // qbittorrent | sabnzbd
	URL      string `json:"url"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	APIKey   string `json:"apiKey,omitempty"`
	Category string `json:"category"`
	Enabled  bool   `json:"enabled"`
}

// Protocol is what the client downloads.
func (c Config) Protocol() string {
	if c.Kind == "sabnzbd" {
		return "usenet"
	}
	return "torrent"
}

// Item is what to add: a .torrent file, a magnet link, or an .nzb file.
type Item struct {
	Name    string
	Torrent []byte
	Magnet  string
	NZB     []byte
}

// Download states, as llibro records them.
const (
	Queued      = "queued"
	Downloading = "downloading"
	Stalled     = "stalled"
	Paused      = "paused"
	Completed   = "completed"
	Failed      = "failed"
	Missing     = "missing"  // gone from the client
	Imported    = "imported" // in the library, removed from the client
	Removed     = "removed"  // cancelled
)

// Active states still occupy the download client.
var Active = []string{Queued, Downloading, Stalled, Paused}

func IsActive(status string) bool { return slices.Contains(Active, status) }

// State of one download in the client.
type State struct {
	Status   string  // one of the states above
	Progress float64 // 0..1
	Path     string  // where the files are, once complete
	Error    string
}

type Client interface {
	Test(ctx context.Context) error
	Add(ctx context.Context, it Item) (ref string, err error)
	States(ctx context.Context, refs []string) (map[string]State, error)
	Remove(ctx context.Context, ref string, deleteFiles bool) error
}

// FolderOwner is a client whose finished jobs live under one folder that
// llibro may clean up (SABnzbd keeps completed jobs' files when the job is
// removed; qBittorrent deletes them itself).
type FolderOwner interface {
	CompleteDir(ctx context.Context) (string, error)
}

// Inside reports whether path is strictly inside dir (never dir itself).
func Inside(dir, path string) bool {
	dir, path = filepath.Clean(dir), filepath.Clean(path)
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && filepath.IsAbs(path)
}

func New(c Config) (Client, error) {
	c.URL = strings.TrimRight(c.URL, "/")
	if c.Category == "" {
		c.Category = "llibro"
	}
	switch c.Kind {
	case "qbittorrent":
		return newQbit(c), nil
	case "sabnzbd":
		return &sab{cfg: c, http: &http.Client{Timeout: 30 * time.Second}}, nil
	}
	return nil, fmt.Errorf("unknown download client %q", c.Kind)
}

// Fetched is a release file ready to hand to a client.
type Fetched struct {
	Item
	InfoHash string
}

// Fetch downloads a release's .torrent/.nzb (or follows it to a magnet link).
// Links Prowlarr gives as 127.0.0.1/localhost are rewritten to indexerBase,
// since llibro usually runs in a different container than Prowlarr.
func Fetch(ctx context.Context, downloadURL, magnet, protocol, indexerBase, name string) (Fetched, error) {
	f := Fetched{Item: Item{Name: name}}
	// A "magnet" that's an http link is a download link (it redirects).
	if magnet != "" && !strings.HasPrefix(magnet, "magnet:") {
		if downloadURL == "" {
			downloadURL = magnet
		}
		magnet = ""
	}
	if downloadURL == "" && magnet != "" {
		f.Magnet, f.InfoHash = magnet, MagnetHash(magnet)
		return f, nil
	}
	if downloadURL == "" {
		return f, errors.New("release has no download link")
	}
	if strings.HasPrefix(downloadURL, "magnet:") {
		f.Magnet, f.InfoHash = downloadURL, MagnetHash(downloadURL)
		return f, nil
	}
	u, err := url.Parse(downloadURL)
	if err != nil {
		return f, err
	}
	if h := u.Hostname(); (h == "127.0.0.1" || h == "localhost" || h == "::1") && indexerBase != "" {
		if base, err := url.Parse(indexerBase); err == nil {
			u.Scheme, u.Host = base.Scheme, base.Host
		}
	}
	var magnetRedirect string
	hc := &http.Client{
		Timeout: 60 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if req.URL.Scheme == "magnet" {
				magnetRedirect = req.URL.String()
				return http.ErrUseLastResponse
			}
			if len(via) > 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return f, err
	}
	res, err := hc.Do(req)
	if err != nil {
		// Some indexers redirect to magnet: with a Location the client can't parse.
		if magnetRedirect != "" {
			f.Magnet, f.InfoHash = magnetRedirect, MagnetHash(magnetRedirect)
			return f, nil
		}
		if protocol == "torrent" && strings.HasPrefix(magnet, "magnet:") {
			f.Magnet, f.InfoHash = magnet, MagnetHash(magnet) // the link failed; the magnet will do
			return f, nil
		}
		return f, fmt.Errorf("fetching release: %w", httpx.Redact(err))
	}
	defer res.Body.Close()
	if loc := res.Header.Get("Location"); res.StatusCode/100 == 3 && strings.HasPrefix(loc, "magnet:") {
		f.Magnet, f.InfoHash = loc, MagnetHash(loc)
		return f, nil
	}
	if magnetRedirect != "" {
		f.Magnet, f.InfoHash = magnetRedirect, MagnetHash(magnetRedirect)
		return f, nil
	}
	if res.StatusCode != http.StatusOK {
		if protocol == "torrent" && strings.HasPrefix(magnet, "magnet:") {
			f.Magnet, f.InfoHash = magnet, MagnetHash(magnet)
			return f, nil
		}
		return f, fmt.Errorf("fetching release: %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, 32<<20))
	if err != nil {
		return f, err
	}
	if protocol == "usenet" {
		if !strings.Contains(string(body[:min(len(body), 2048)]), "<nzb") {
			return f, errors.New("indexer didn't return an NZB file")
		}
		f.NZB = body
		return f, nil
	}
	h, err := InfoHash(body)
	if err != nil {
		return f, fmt.Errorf("indexer didn't return a torrent file: %w", err)
	}
	f.Torrent, f.InfoHash = body, h
	return f, nil
}
