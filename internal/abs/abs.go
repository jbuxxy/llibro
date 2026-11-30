// Package abs talks to Audiobookshelf: list book libraries and their items,
// and ask for a scan after an import.
package abs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Client struct {
	BaseURL string // e.g. http://audiobookshelf:13378
	APIKey  string
	HTTP    *http.Client
}

func New(baseURL, apiKey string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), APIKey: apiKey, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

func (c *Client) Enabled() bool { return c != nil && c.BaseURL != "" && c.APIKey != "" }

type Library struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
}

// Item is a library item from the minified items listing.
type Item struct {
	ID      string `json:"id"`
	Path    string `json:"path"`
	RelPath string `json:"relPath"`
	// Missing: ABS still lists the item but its files are gone (moved or
	// deleted); Invalid: it has no usable audio.
	Missing bool `json:"isMissing"`
	Invalid bool `json:"isInvalid"`
	Media   struct {
		Metadata struct {
			Title        string `json:"title"`
			Subtitle     string `json:"subtitle"`
			AuthorName   string `json:"authorName"`
			NarratorName string `json:"narratorName"`
			SeriesName   string `json:"seriesName"` // "Name #1, Other #2"
			ASIN         string `json:"asin"`
			ISBN         string `json:"isbn"`
			Abridged     bool   `json:"abridged"`
		} `json:"metadata"`
		NumAudioFiles int     `json:"numAudioFiles"`
		Duration      float64 `json:"duration"`
		Size          int64   `json:"size"`
	} `json:"media"`
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Accept", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("audiobookshelf: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("audiobookshelf %s: %s %s", path, res.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(res.Body).Decode(out)
}

// BookLibraries returns the libraries holding books (not podcasts).
func (c *Client) BookLibraries(ctx context.Context) ([]Library, error) {
	var r struct {
		Libraries []Library `json:"libraries"`
	}
	if err := c.get(ctx, "/api/libraries", &r); err != nil {
		return nil, err
	}
	var out []Library
	for _, l := range r.Libraries {
		if l.MediaType == "book" {
			out = append(out, l)
		}
	}
	return out, nil
}

// Items returns every item of a library, a page at a time.
func (c *Client) Items(ctx context.Context, libraryID string) ([]Item, error) {
	const limit = 200
	var all []Item
	for page := 0; ; page++ {
		var r struct {
			Results []Item `json:"results"`
			Total   int    `json:"total"`
		}
		q := url.Values{"limit": {strconv.Itoa(limit)}, "page": {strconv.Itoa(page)}, "minified": {"1"}}
		if err := c.get(ctx, "/api/libraries/"+url.PathEscape(libraryID)+"/items?"+q.Encode(), &r); err != nil {
			return nil, err
		}
		all = append(all, r.Results...)
		if len(r.Results) < limit || len(all) >= r.Total {
			return all, nil
		}
	}
}

// Scan asks ABS to rescan a library (after llibro adds or removes a book).
func (c *Client) Scan(ctx context.Context, libraryID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/libraries/"+url.PathEscape(libraryID)+"/scan", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("audiobookshelf scan: %s", res.Status)
	}
	return nil
}

// UpdateMetadata changes an item's book metadata (narrators, asin, …).
func (c *Client) UpdateMetadata(ctx context.Context, itemID string, metadata map[string]any) error {
	body, _ := json.Marshal(map[string]any{"metadata": metadata})
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, c.BaseURL+"/api/items/"+url.PathEscape(itemID)+"/media", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	res.Body.Close()
	if res.StatusCode >= 300 {
		return fmt.Errorf("audiobookshelf update: %s", res.Status)
	}
	return nil
}

// User is an Audiobookshelf account (from Login).
type User struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Type     string `json:"type"` // root | admin | user | guest
	IsActive bool   `json:"isActive"`
}

// ErrBadLogin means ABS rejected the username or password.
var ErrBadLogin = errors.New("audiobookshelf: wrong username or password")

// Login checks a username and password against ABS (llibro's ABS sign-in).
func (c *Client) Login(ctx context.Context, username, password string) (User, error) {
	body, _ := json.Marshal(map[string]string{"username": username, "password": password})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/login", bytes.NewReader(body))
	if err != nil {
		return User{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return User{}, fmt.Errorf("audiobookshelf: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return User{}, ErrBadLogin
	}
	var out struct {
		User User `json:"user"`
	}
	if res.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out) != nil || out.User.ID == "" {
		return User{}, fmt.Errorf("audiobookshelf login: %s", res.Status)
	}
	return out.User, nil
}

// UserProgress is one Audiobookshelf user and where they are in each book.
type UserProgress struct {
	ID       string          `json:"id"`
	Username string          `json:"username"`
	Progress []MediaProgress `json:"mediaProgress"`
}

type MediaProgress struct {
	LibraryItemID string  `json:"libraryItemId"`
	EpisodeID     string  `json:"episodeId"`
	CurrentTime   float64 `json:"currentTime"` // seconds
	Duration      float64 `json:"duration"`
	Progress      float64 `json:"progress"` // 0..1
	IsFinished    bool    `json:"isFinished"`
	LastUpdate    int64   `json:"lastUpdate"` // unix ms
}

// Users lists every user with their listening progress (needs an admin
// key). The user list leaves progress out, so each user is read in turn.
func (c *Client) Users(ctx context.Context) ([]UserProgress, error) {
	var r struct {
		Users []UserProgress `json:"users"`
	}
	if err := c.get(ctx, "/api/users", &r); err != nil {
		return nil, err
	}
	for i, u := range r.Users {
		if len(u.Progress) > 0 {
			continue
		}
		var full UserProgress
		if err := c.get(ctx, "/api/users/"+url.PathEscape(u.ID), &full); err == nil {
			r.Users[i].Progress = full.Progress
		}
	}
	return r.Users, nil
}

// ItemInfo is a library item's path and state, for diagnosis.
type ItemInfo struct {
	ID        string `json:"id"`
	LibraryID string `json:"libraryId"`
	Path      string `json:"path"`
	Missing   bool   `json:"isMissing"`
	Invalid   bool   `json:"isInvalid"`
	Media     struct {
		Metadata struct {
			Title      string `json:"title"`
			AuthorName string `json:"authorName"`
			ASIN       string `json:"asin"`
			Authors    []struct {
				Name string `json:"name"`
			} `json:"authors"`
		} `json:"metadata"`
		Duration float64 `json:"duration"`
	} `json:"media"`
}

// Author is the item's first author.
func (it ItemInfo) Author() string {
	if a := it.Media.Metadata.AuthorName; a != "" {
		return a
	}
	if len(it.Media.Metadata.Authors) > 0 {
		return it.Media.Metadata.Authors[0].Name
	}
	return ""
}

// Item reads one library item.
func (c *Client) Item(ctx context.Context, id string) (ItemInfo, error) {
	var it ItemInfo
	err := c.get(ctx, "/api/items/"+url.PathEscape(id), &it)
	return it, err
}

// send makes a request with a JSON body and decodes the answer into out
// (if given).
func (c *Client) send(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("audiobookshelf: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("audiobookshelf %s %s: %s %s", method, path, res.Status, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
	}
	return nil
}

// AsUser returns a client acting as one user, and a function that retires
// it. Audiobookshelf only lets people change their own progress, so the
// admin key makes a short-lived API key for that user.
func (c *Client) AsUser(ctx context.Context, userID, name string) (*Client, func(), error) {
	var r struct {
		APIKey struct {
			ID     string `json:"id"`
			APIKey string `json:"apiKey"`
		} `json:"apiKey"`
	}
	err := c.send(ctx, http.MethodPost, "/api/api-keys", map[string]any{"name": name, "userId": userID, "isActive": true, "expiresIn": 600}, &r)
	if err != nil {
		return nil, nil, err
	}
	if r.APIKey.APIKey == "" {
		return nil, nil, errors.New("audiobookshelf didn't make a key")
	}
	done := func() {
		dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		c.send(dctx, http.MethodDelete, "/api/api-keys/"+url.PathEscape(r.APIKey.ID), nil, nil)
	}
	return &Client{BaseURL: c.BaseURL, APIKey: r.APIKey.APIKey, HTTP: c.HTTP}, done, nil
}

// SetProgress sets this client's user's place in a book.
func (c *Client) SetProgress(ctx context.Context, itemID string, currentTime, duration float64, finished bool) error {
	progress := 0.0
	if duration > 0 {
		progress = min(1, currentTime/duration)
	}
	if finished {
		progress = 1
	}
	return c.send(ctx, http.MethodPatch, "/api/me/progress/"+url.PathEscape(itemID), map[string]any{
		"currentTime": currentTime, "duration": duration, "progress": progress, "isFinished": finished,
	}, nil)
}

// Provider is ABS's metadata provider for an Audible store region
// ("audible" for the US store, "audible.uk" and so on for the others).
func Provider(region string) string {
	if region == "" || region == "us" {
		return "audible"
	}
	return "audible." + region
}

// Series is one series a book is in, with its number ("4", "4.5", or "").
type Series struct {
	Name     string `json:"name"`
	Sequence string `json:"sequence"`
}

// QuickMatch runs ABS's Quick Match on one item: its empty fields (series and
// number, cover, description…) are filled from provider, and fields that
// already have a value are left alone. It returns the item's series after.
func (c *Client) QuickMatch(ctx context.Context, itemID, provider string) ([]Series, error) {
	body, _ := json.Marshal(map[string]string{"provider": provider})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/api/items/"+url.PathEscape(itemID)+"/match", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("audiobookshelf: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode >= 300 {
		return nil, fmt.Errorf("audiobookshelf match: %s", res.Status)
	}
	var out struct {
		LibraryItem struct {
			Media struct {
				Metadata struct {
					Series []Series `json:"series"`
				} `json:"metadata"`
			} `json:"media"`
		} `json:"libraryItem"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(&out); err != nil {
		return nil, fmt.Errorf("audiobookshelf match: %w", err)
	}
	return out.LibraryItem.Media.Metadata.Series, nil
}

// DeleteItem removes an item from Audiobookshelf's database. Its files are
// left alone (no "hard" delete): used for items whose files are already
// gone.
func (c *Client) DeleteItem(ctx context.Context, id string) error {
	return c.send(ctx, http.MethodDelete, "/api/items/"+url.PathEscape(id), nil, nil)
}
