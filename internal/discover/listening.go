package discover

import (
	"context"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/work"
)

// Listen is someone listening to a book in the library.
type Listen struct {
	BookID int64
	UserID int64 // the Llibro user, 0 when they can't be told apart
	At     time.Time
}

// listening builds "Because You're Listening to …" shelves from what this
// person has listened to lately, or the household's when there's nothing of
// theirs.
func (s *Service) listening(ctx context.Context, userID int64) []Shelf {
	key := strconv.FormatInt(userID, 10)
	s.mu.Lock()
	if p, ok := s.personal[key]; ok && time.Since(p.at) < listenTTL {
		s.mu.Unlock()
		return p.shelves
	}
	s.mu.Unlock()

	all := s.Listens(ctx)
	var mine []Listen
	for _, l := range all {
		if userID != 0 && l.UserID == userID {
			mine = append(mine, l)
		}
	}
	household := len(mine) == 0
	if household {
		mine = all
	}
	// The latest few books, newest first.
	var seeds []int64
	seen := map[int64]bool{}
	seenSeries := map[string]bool{}
	for _, l := range mine {
		if seen[l.BookID] {
			continue
		}
		seen[l.BookID] = true
		// One book per series: its neighbours are on Next in Your Series.
		var series string
		s.DB.QueryRow(ctx, "SELECT series FROM books WHERE id = ?", l.BookID).Scan(&series)
		if series != "" {
			if seenSeries[series] {
				continue
			}
			seenSeries[series] = true
		}
		seeds = append(seeds, l.BookID)
		if len(seeds) == 8 {
			break
		}
	}
	have, lib, err := s.owned(ctx)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	taste := s.libTaste
	s.mu.Unlock()
	if taste.titles == nil {
		taste = s.taste(lib, nil)
	}
	f := s.filter(ctx, have, taste)
	var shelves []Shelf
	for _, id := range seeds {
		if len(shelves) == 2 {
			break
		}
		var asin, title string
		var series string
		if s.DB.QueryRow(ctx, "SELECT asin, title, series FROM books WHERE id = ?", id).Scan(&asin, &title, &series) != nil || asin == "" {
			continue
		}
		sims, err := s.Audible.Similar(ctx, asin, 40)
		if err != nil {
			continue
		}
		// Its own series is on Next in Your Series; here, other books.
		var other []audible.Product
		for _, p := range sims {
			if series != "" && len(p.Series) > 0 && work.Normalize(p.Series[0].Name) == work.Normalize(series) {
				continue
			}
			other = append(other, p)
		}
		items := f(other)
		if len(items) == 0 {
			continue
		}
		short := work.ShortTitle(title, "")
		sh := Shelf{ID: "listening-" + strconv.FormatInt(id, 10), Title: "Because You're Listening to " + short, BasedOn: short, Items: items}
		if household {
			sh.Title = "Similar to " + short
			sh.Subtitle = "Being listened to on your server"
		}
		shelves = append(shelves, sh)
	}
	s.mu.Lock()
	if s.personal == nil {
		s.personal = map[string]personal{}
	}
	s.personal[key] = personal{at: time.Now(), shelves: shelves}
	s.mu.Unlock()
	return shelves
}

// Listens returns recent listening across Audiobookshelf and Plex, newest
// first, mapped to books and (where possible) Llibro users.
func (s *Service) Listens(ctx context.Context) []Listen {
	s.mu.Lock()
	if time.Since(s.listensAt) < listenTTL {
		l := s.listens
		s.mu.Unlock()
		return l
	}
	s.mu.Unlock()

	since := time.Now().AddDate(0, 0, -listenDays)
	var out []Listen
	out = append(out, s.absListens(ctx, since)...)
	out = append(out, s.plexListens(ctx, since)...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.After(out[j].At) })

	s.mu.Lock()
	s.listens, s.listensAt = out, time.Now()
	s.mu.Unlock()
	return out
}

// absListens: every Audiobookshelf user's books in progress or finished
// lately.
func (s *Service) absListens(ctx context.Context, since time.Time) []Listen {
	c := s.ABS()
	if !c.Enabled() {
		return nil
	}
	users, err := c.Users(ctx)
	if err != nil {
		s.Log.Debug("discover: audiobookshelf progress", "err", err)
		return nil
	}
	byABS := s.userIDs(ctx, "abs_id")
	byName := s.userIDs(ctx, "lower(username)") // the same name in both
	var out []Listen
	entries, recent := 0, 0
	defer func() {
		s.Log.Debug("discover: audiobookshelf progress", "users", len(users), "entries", entries, "recent", recent, "books", len(out))
	}()
	for _, u := range users {
		entries += len(u.Progress)
		for _, p := range u.Progress {
			at := time.UnixMilli(p.LastUpdate)
			if at.Before(since) || (p.Progress <= 0 && !p.IsFinished) {
				continue
			}
			recent++
			var bookID int64
			if s.DB.QueryRow(ctx, "SELECT book_id FROM library_items WHERE source = 'abs' AND ref = ? AND book_id IS NOT NULL", p.LibraryItemID).Scan(&bookID) != nil {
				continue // an item whose folder moved (its progress is carried over on the next sync)
			}
			who := byABS[u.ID]
			if who == 0 {
				who = byName[strings.ToLower(u.Username)]
			}
			out = append(out, Listen{BookID: bookID, UserID: who, At: at})
		}
	}
	return out
}

// plexListens: Plex's play history in the audiobook libraries (everyone on
// the server), plus the owner's books in progress.
func (s *Service) plexListens(ctx context.Context, since time.Time) []Listen {
	if s.Plex == nil {
		return nil
	}
	pl, err := s.Plex(ctx)
	if err != nil || pl == nil {
		if err != nil {
			s.Log.Debug("discover: plex", "err", err)
		}
		return nil
	}
	byPlex := s.userIDs(ctx, "plex_id")
	var owner int64
	s.DB.QueryRow(ctx, "SELECT id FROM users WHERE plex_owner = 1 LIMIT 1").Scan(&owner)

	type track struct {
		Album        string `json:"parentTitle"`
		Artist       string `json:"grandparentTitle"`
		OriginalArt  string `json:"originalTitle"`
		ViewedAt     int64  `json:"viewedAt"`
		LastViewedAt int64  `json:"lastViewedAt"`
		ViewOffset   int64  `json:"viewOffset"`
		AccountID    int64  `json:"accountID"`
	}
	var tracks []track
	for _, sec := range pl.Sections {
		var h struct {
			MediaContainer struct {
				Metadata []track `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		q := url.Values{"librarySectionID": {sec}, "sort": {"viewedAt:desc"}, "viewedAt>": {strconv.FormatInt(since.Unix(), 10)},
			"X-Plex-Container-Start": {"0"}, "X-Plex-Container-Size": {"300"}}
		if pl.Get(ctx, "/status/sessions/history/all?"+q.Encode(), &h) == nil {
			tracks = append(tracks, h.MediaContainer.Metadata...)
		}
		// The owner's tracks in progress (a long single-file book only
		// shows in history once it's finished).
		var p struct {
			MediaContainer struct {
				Metadata []track `json:"Metadata"`
			} `json:"MediaContainer"`
		}
		q = url.Values{"type": {"10"}, "sort": {"lastViewedAt:desc"}, "X-Plex-Container-Start": {"0"}, "X-Plex-Container-Size": {"50"}}
		if pl.Get(ctx, "/library/sections/"+url.PathEscape(sec)+"/all?"+q.Encode(), &p) == nil {
			for _, t := range p.MediaContainer.Metadata {
				if t.LastViewedAt > 0 && (t.ViewOffset > 0 || t.ViewedAt == 0) {
					t.ViewedAt, t.AccountID = t.LastViewedAt, 1
					tracks = append(tracks, t)
				}
			}
		}
	}
	s.Log.Debug("discover: plex listening", "sections", len(pl.Sections), "tracks", len(tracks))
	// Album (book) and artist (author) to a book in the library.
	recs := make([]books.Record, len(tracks))
	for i, t := range tracks {
		author := t.Artist
		if author == "" {
			author = t.OriginalArt
		}
		recs[i] = books.Record{Item: work.Item{Title: t.Album, Authors: []string{author}}}
	}
	ids, err := s.Books.LookupMany(ctx, recs)
	if err != nil {
		return nil
	}
	var out []Listen
	for i, t := range tracks {
		at := time.Unix(t.ViewedAt, 0)
		if ids[i] == 0 || at.Before(since) {
			continue
		}
		user := byPlex[strconv.FormatInt(t.AccountID, 10)]
		if t.AccountID == 1 {
			user = owner // Plex numbers the server owner 1
		}
		out = append(out, Listen{BookID: ids[i], UserID: user, At: at})
	}
	return out
}

// userIDs maps an external account ID (users.abs_id or users.plex_id) to
// the Llibro user.
func (s *Service) userIDs(ctx context.Context, column string) map[string]int64 {
	out := map[string]int64{}
	rows, err := s.DB.Query(ctx, "SELECT id, "+column+" FROM users WHERE "+column+" IS NOT NULL AND disabled = 0")
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var ext any
		if rows.Scan(&id, &ext) == nil {
			switch v := ext.(type) {
			case int64:
				out[strconv.FormatInt(v, 10)] = id
			case string:
				out[v] = id
			case []byte:
				out[string(v)] = id
			}
		}
	}
	return out
}
