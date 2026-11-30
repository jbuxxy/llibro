package api

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/auth"
	"github.com/jbuxxy/llibro/internal/settings"
)

// DiscoverShelf is a recommendation row on the Discover page.
type DiscoverShelf struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	Subtitle string         `json:"subtitle,omitempty"`
	BasedOn  string         `json:"basedOn,omitempty"`
	Items    []SearchResult `json:"items"`
}

// discoverShelves: the signed-in person's recommendation rows.
func (s *Server) discoverShelves(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	shelves, err := s.shelves(ctx, me(r).ID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Couldn't load recommendations from Audible, try again in a moment")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shelves": shelves})
}

// shelves are the recommendation rows, with books requested or added
// since the rows were built left out.
func (s *Server) shelves(ctx context.Context, userID int64) ([]DiscoverShelf, error) {
	if s.Discover == nil {
		return []DiscoverShelf{}, nil
	}
	raw, err := s.Discover.For(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := []DiscoverShelf{}
	for _, sh := range raw {
		items, err := s.annotate(ctx, sh.Items)
		if err != nil {
			return nil, err
		}
		// Only books nobody has asked for yet: one requested or added since
		// the rows were built drops out (the page animates it away).
		keep := []SearchResult{}
		for _, it := range items {
			if it.Status == "none" {
				keep = append(keep, it)
			}
		}
		if len(keep) > 0 {
			out = append(out, DiscoverShelf{ID: sh.ID, Title: sh.Title, Subtitle: sh.Subtitle, BasedOn: sh.BasedOn, Items: keep})
		}
	}
	return out, nil
}

// FeedItem is one recommendation in the feed other apps read.
type FeedItem struct {
	ASIN        string   `json:"asin"`
	Title       string   `json:"title"`
	Subtitle    string   `json:"subtitle,omitempty"`
	Author      string   `json:"author"`
	Authors     []string `json:"authors"`
	Narrators   []string `json:"narrators"`
	Series      string   `json:"series,omitempty"` // "Name #N"
	CoverURL    string   `json:"coverUrl,omitempty"`
	Description string   `json:"description,omitempty"`
	Genres      []string `json:"genres"`
	ReleaseDate string   `json:"releaseDate,omitempty"`
	RuntimeMin  int      `json:"runtimeMin,omitempty"`
	Rating      float64  `json:"rating,omitempty"`
	Ratings     int      `json:"ratings,omitempty"`
	Status      string   `json:"status"` // "none" | "requested" | "downloading"
	URL         string   `json:"url"`    // the book in Llibro, ready to request
}

// recommendations is the feed for other apps (a dashboard's "recommended"
// row): the Discover shelves, for the household or for one Plex account
// (?plexId=). It takes the API key from Settings → General as an
// X-Api-Key header, an "Authorization: Bearer" header or ?apikey=; a
// signed-in admin can also open it.
func (s *Server) recommendations(w http.ResponseWriter, r *http.Request) {
	if u, ok := auth.UserFrom(r.Context()); !(ok && u.Admin()) && !s.apiKeyOK(r) {
		writeErr(w, http.StatusUnauthorized, "API key required (Settings → General)")
		return
	}
	// ?check=1: just "is this key right?", for an app's Test Connection button.
	if r.URL.Query().Get("check") != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	var userID int64
	if id := r.URL.Query().Get("plexId"); id != "" {
		s.DB.QueryRow(r.Context(), "SELECT id FROM users WHERE plex_id = ? AND disabled = 0", id).Scan(&userID)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	shelves, err := s.shelves(ctx, userID)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "Couldn't load recommendations from Audible")
		return
	}
	base := strings.TrimRight(s.origin(r), "/")
	type feedShelf struct {
		ID       string     `json:"id"`
		Title    string     `json:"title"`
		Subtitle string     `json:"subtitle,omitempty"`
		BasedOn  string     `json:"basedOn,omitempty"`
		Items    []FeedItem `json:"items"`
	}
	out := []feedShelf{}
	var all []FeedItem
	for _, sh := range shelves {
		fs := feedShelf{ID: sh.ID, Title: sh.Title, Subtitle: sh.Subtitle, BasedOn: sh.BasedOn, Items: []FeedItem{}}
		for _, it := range sh.Items {
			fi := feedItem(it, base)
			fs.Items = append(fs.Items, fi)
			all = append(all, fi)
		}
		out = append(out, fs)
	}
	if all == nil {
		all = []FeedItem{}
	}
	// items: every shelf's books in shelf order, each once (shelves never
	// repeat a book); basedOn: the books the listening shelves are for.
	basedOn := []string{}
	for _, sh := range out {
		if sh.BasedOn != "" {
			basedOn = append(basedOn, sh.BasedOn)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"shelves": out, "items": all, "basedOn": basedOn})
}

func feedItem(it SearchResult, base string) FeedItem {
	p := it.Product
	fi := FeedItem{ASIN: p.ASIN, Title: p.Title, Subtitle: p.Subtitle, Authors: p.Authors, Narrators: p.Narrators,
		CoverURL: p.CoverURL, Description: p.Summary, ReleaseDate: p.ReleaseDate, RuntimeMin: p.RuntimeMin,
		Rating: p.Rating, Ratings: p.Ratings, Status: it.Status, Genres: genreNames(p.Genres),
		URL: base + "/#/discover?asin=" + p.ASIN}
	if len(p.Authors) > 0 {
		fi.Author = p.Authors[0]
	}
	if len(p.Series) > 0 {
		fi.Series = p.Series[0].Name
		if p.Series[0].Sequence != "" {
			fi.Series += " #" + p.Series[0].Sequence
		}
	}
	if len(fi.Description) > 600 {
		fi.Description = strings.TrimSpace(fi.Description[:600]) + "…"
	}
	return fi
}

func genreNames(gs []audible.Genre) []string {
	out := []string{}
	for _, g := range gs {
		if len(out) == 5 {
			break
		}
		out = append(out, g.Name)
	}
	return out
}

// The API key other apps use, stored sealed.
const apiKeySetting = "api_key"

func (s *Server) apiKey(ctx context.Context) string {
	var sealed string
	if ok, err := settings.Get(ctx, s.DB, apiKeySetting, &sealed); err != nil || !ok || sealed == "" {
		return ""
	}
	k, err := s.Auth.Box.Open(sealed)
	if err != nil {
		return ""
	}
	return k
}

func (s *Server) apiKeyOK(r *http.Request) bool {
	got := r.Header.Get("X-Api-Key")
	if b, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok && got == "" {
		got = strings.TrimSpace(b)
	}
	if got == "" {
		got = r.URL.Query().Get("apikey")
	}
	want := s.apiKey(r.Context())
	return got != "" && want != "" && subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// APIKey returns the API key, making one the first time (for the CLI).
func (s *Server) APIKey(ctx context.Context) (string, error) {
	if k := s.apiKey(ctx); k != "" {
		return k, nil
	}
	return s.newAPIKey(ctx)
}

// getAPIKey shows the API key, making one the first time.
func (s *Server) getAPIKey(w http.ResponseWriter, r *http.Request) {
	k := s.apiKey(r.Context())
	if k == "" {
		var err error
		if k, err = s.newAPIKey(r.Context()); err != nil {
			writeErr(w, http.StatusInternalServerError, "couldn't make an API key")
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": k, "feed": strings.TrimRight(s.origin(r), "/") + "/api/recommendations"})
}

// regenerateAPIKey replaces the key; apps using the old one stop working.
func (s *Server) regenerateAPIKey(w http.ResponseWriter, r *http.Request) {
	k, err := s.newAPIKey(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "couldn't make an API key")
		return
	}
	s.Log.Info("api key regenerated", "by", me(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"key": k, "feed": strings.TrimRight(s.origin(r), "/") + "/api/recommendations"})
}

func (s *Server) newAPIKey(ctx context.Context) (string, error) {
	b := make([]byte, 20)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	k := hex.EncodeToString(b)
	sealed, err := s.Auth.Box.Seal(k)
	if err != nil {
		return "", err
	}
	return k, settings.Set(ctx, s.DB, apiKeySetting, sealed)
}
