// Package notify tells Audiobookshelf and Plex that the library changed, so
// a new book shows up there (and in LlamaAmp) within seconds.
package notify

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/auth"
	"github.com/jbuxxy/llibro/internal/plex"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/settings"
	"github.com/jbuxxy/llibro/internal/store"
)

type Notifier struct {
	DB   *store.DB
	Box  *secret.Box
	ABS  func() *abs.Client // current Audiobookshelf connection (nil = none)
	Plex *plex.Client
	Log  *slog.Logger

	mu      sync.Mutex
	plexURL string
	plexAt  time.Time
}

// LibraryChanged asks ABS and Plex to rescan. Failures are logged, not fatal:
// llibro's own library scan already knows about the book.
func (n *Notifier) LibraryChanged(ctx context.Context) {
	if c := n.ABS(); c.Enabled() {
		libs, err := c.BookLibraries(ctx)
		if err != nil {
			n.Log.Warn("audiobookshelf scan request failed", "err", err)
		}
		for _, l := range libs {
			if err := c.Scan(ctx, l.ID); err != nil {
				n.Log.Warn("audiobookshelf scan request failed", "library", l.Name, "err", err)
			}
		}
	}
	if err := n.plexRefresh(ctx); err != nil {
		n.Log.Warn("plex scan request failed", "err", err)
	}
}

// plexRefresh refreshes Plex's audiobook libraries.
func (n *Notifier) plexRefresh(ctx context.Context) error {
	pl, err := n.PlexBooks(ctx)
	if err != nil || pl == nil {
		return err
	}
	for _, key := range pl.Sections {
		if err := pl.Get(ctx, "/library/sections/"+url.PathEscape(key)+"/refresh", nil); err != nil {
			return err
		}
	}
	return nil
}

// PlexLibrary is the Plex server's audiobook libraries, ready to query as
// the server owner.
type PlexLibrary struct {
	Sections []string // section keys
	base     string
	token    string
	n        *Notifier
}

// Get calls the server.
func (p *PlexLibrary) Get(ctx context.Context, path string, out any) error {
	err := p.n.Plex.ServerGet(ctx, p.base, path, p.token, out)
	if err != nil {
		p.n.forgetBase()
	}
	return err
}

// PlexBooks finds the Plex server's audiobook libraries: "artist"-type
// sections whose name or folder mentions books or audiobooks. nil when
// Plex isn't set up.
func (n *Notifier) PlexBooks(ctx context.Context) (*PlexLibrary, error) {
	var srv auth.PlexServer
	ok, err := settings.Get(ctx, n.DB, "plex", &srv)
	if err != nil || !ok || srv.OwnerToken == "" {
		return nil, err
	}
	token, err := n.Box.Open(srv.OwnerToken)
	if err != nil {
		return nil, err
	}
	base, err := n.plexBase(ctx, token, srv.MachineID)
	if err != nil || base == "" {
		return nil, err
	}
	pl := &PlexLibrary{base: base, token: token, n: n}
	var r struct {
		MediaContainer struct {
			Directory []struct {
				Key      string `json:"key"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				Location []struct {
					Path string `json:"path"`
				} `json:"Location"`
			} `json:"Directory"`
		} `json:"MediaContainer"`
	}
	if err := pl.Get(ctx, "/library/sections", &r); err != nil {
		return nil, err
	}
	for _, d := range r.MediaContainer.Directory {
		hay := strings.ToLower(d.Title)
		for _, l := range d.Location {
			hay += " " + strings.ToLower(l.Path)
		}
		if d.Type == "artist" && (strings.Contains(hay, "book") || strings.Contains(hay, "audio")) {
			pl.Sections = append(pl.Sections, d.Key)
		}
	}
	return pl, nil
}

func (n *Notifier) plexBase(ctx context.Context, token, machineID string) (string, error) {
	n.mu.Lock()
	if n.plexURL != "" && time.Since(n.plexAt) < time.Hour {
		u := n.plexURL
		n.mu.Unlock()
		return u, nil
	}
	n.mu.Unlock()
	servers, err := n.Plex.Servers(ctx, token)
	if err != nil {
		return "", err
	}
	for _, s := range servers {
		if s.MachineID == machineID {
			u, err := n.Plex.BestConnection(ctx, s)
			if err != nil {
				return "", err
			}
			n.mu.Lock()
			n.plexURL, n.plexAt = u, time.Now()
			n.mu.Unlock()
			return u, nil
		}
	}
	return "", nil
}

func (n *Notifier) forgetBase() {
	n.mu.Lock()
	n.plexURL = ""
	n.mu.Unlock()
}
