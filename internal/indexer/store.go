package indexer

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/work"
)

// Store keeps indexer configs; API keys are encrypted at rest.
type Store struct {
	DB  *store.DB
	Box *secret.Box
	Log *slog.Logger
	// MagnetSize looks up a magnet link's size (through the torrent
	// client); nil leaves magnet-only releases without one.
	MagnetSize func(ctx context.Context, magnet string) (int64, error)
}

const cols = "id, name, kind, url, api_key, categories, priority, enabled"

func (s *Store) List(ctx context.Context) ([]Config, error) {
	return s.query(ctx, "ORDER BY priority, name")
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Config, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+cols+" FROM indexers "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Config{}
	for rows.Next() {
		var c Config
		var sealed string
		var en int
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.URL, &sealed, &c.Categories, &c.Priority, &en); err != nil {
			return nil, err
		}
		c.Enabled = en != 0
		if c.APIKey, err = s.Box.Open(sealed); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id int64) (Config, error) {
	cs, err := s.query(ctx, "WHERE id = ?", id)
	if err != nil {
		return Config{}, err
	}
	if len(cs) == 0 {
		return Config{}, ErrNotFound
	}
	return cs[0], nil
}

var ErrNotFound = errors.New("no such indexer")

// Validate normalizes a config and reports what's wrong with it.
func Validate(c *Config) error {
	c.Name = strings.TrimSpace(c.Name)
	c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
	c.Categories = strings.ReplaceAll(strings.TrimSpace(c.Categories), " ", "")
	if c.Categories == "" {
		c.Categories = "3030"
	}
	if !slices.Contains([]string{"prowlarr", "torznab", "newznab"}, c.Kind) {
		return errors.New("type must be Prowlarr, Torznab or Newznab")
	}
	if !strings.HasPrefix(c.URL, "http://") && !strings.HasPrefix(c.URL, "https://") {
		return errors.New("URL must start with http:// or https://")
	}
	if c.Name == "" {
		c.Name = map[string]string{"prowlarr": "Prowlarr", "torznab": "Torznab", "newznab": "Newznab"}[c.Kind]
	}
	if c.Priority < 1 || c.Priority > 50 {
		c.Priority = 25
	}
	return nil
}

// WithStoredSecrets fills a blank API key from the saved config, so forms
// can leave secrets unchanged without the browser ever seeing them.
func (s *Store) WithStoredSecrets(ctx context.Context, c Config) (Config, error) {
	if c.ID == 0 || c.APIKey != "" {
		return c, nil
	}
	old, err := s.Get(ctx, c.ID)
	if err != nil {
		return c, err
	}
	c.APIKey = old.APIKey
	return c, nil
}

// Save inserts (ID 0) or updates. An empty APIKey on update keeps the old key.
func (s *Store) Save(ctx context.Context, c Config) (Config, error) {
	if err := Validate(&c); err != nil {
		return c, err
	}
	c, err := s.WithStoredSecrets(ctx, c)
	if err != nil {
		return c, err
	}
	sealed, err := s.Box.Seal(c.APIKey)
	if err != nil {
		return c, err
	}
	en := store.Bool(c.Enabled)
	if c.ID == 0 {
		err = s.DB.QueryRow(ctx, "INSERT INTO indexers (name, kind, url, api_key, categories, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING id",
			c.Name, c.Kind, c.URL, sealed, c.Categories, c.Priority, en).Scan(&c.ID)
	} else {
		var res interface{ RowsAffected() (int64, error) }
		res, err = s.DB.Exec(ctx, "UPDATE indexers SET name = ?, kind = ?, url = ?, api_key = ?, categories = ?, priority = ?, enabled = ? WHERE id = ?",
			c.Name, c.Kind, c.URL, sealed, c.Categories, c.Priority, en, c.ID)
		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				err = ErrNotFound
			}
		}
	}
	return c, err
}

func (s *Store) Delete(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, "DELETE FROM indexers WHERE id = ?", id)
	return err
}

// Result is a search across all enabled indexers.
type Result struct {
	Verdicts []Verdict `json:"releases"`
	Errors   []string  `json:"errors,omitempty"`
}

// Accepted returns usable releases, best first.
func (r Result) Accepted() []Verdict {
	var out []Verdict
	for _, v := range r.Verdicts {
		if v.Reject == "" {
			out = append(out, v)
		}
	}
	return out
}

// Find searches every enabled indexer for the target and scores the results:
// accepted releases best first, then the rejected ones with their reasons.
// seriesNames are the names a series set may go by: Audible's series (up
// to two: "Harry Potter", "Wizarding World") and the title's lead before
// "and the" ("Harry Potter" from "Harry Potter and the Sorcerer's Stone",
// when Audible files it only as "Wizarding World Collection").
func seriesNames(t Target) []string {
	var out []string
	add := func(n string) {
		n = strings.TrimSpace(work.StripBrackets(n))
		if n != "" && !slices.ContainsFunc(out, func(o string) bool { return strings.EqualFold(o, n) }) {
			out = append(out, n)
		}
	}
	for i, s := range t.Series {
		if i < 2 {
			add(s.Name)
		}
	}
	if lead := titleLead(t.Title); lead != "" {
		add(lead)
	}
	return out
}

var reAndThe = regexp.MustCompile(`(?i)^(.{4,}?)\s+and\s+the\s+\S`)

// titleLead is the part of a title before "and the", when that's at least
// two words: the name of a series whose books are all "X and the Y".
func titleLead(title string) string {
	core := SearchTitles(title)[0]
	m := reAndThe.FindStringSubmatch(core)
	if m == nil || len(strings.Fields(m[1])) < 2 {
		return ""
	}
	return m[1]
}

// A title's place in its series, as Audible tacks it on: ", Book 1",
// " (Book 2)", ", Volume 3", ", Vol. 4", ", Part 1". Never in a release name.
var bookNumber = regexp.MustCompile(`(?i)[,:\s]*\(?\b(book|volume|vol\.?|part|episode|no\.?|#)\s*\d+(\.\d+)?(\s+of\s+\d+)?\)?\s*$`)

// SearchTitles is the title as searched: before any subtitle, without
// brackets or a trailing book number. A title with an apostrophe is
// searched both ways ("Sorcerer's Stone", "Sorcerers Stone"): uploads use
// both, and indexers match them as different words.
func SearchTitles(title string) []string {
	core := strings.TrimSpace(work.StripBrackets(strings.SplitN(title, ":", 2)[0]))
	if c := strings.TrimSpace(bookNumber.ReplaceAllString(core, "")); c != "" {
		core = c
	}
	out := []string{core}
	if bare := strings.NewReplacer("'", "", "’", "").Replace(core); bare != core {
		out = append(out, bare)
	}
	return out
}

func (s *Store) Find(ctx context.Context, t Target) (Result, error) {
	cfgs, err := s.List(ctx)
	if err != nil {
		return Result{}, err
	}
	var res Result
	var enabled []Config
	for _, c := range cfgs {
		if c.Enabled {
			enabled = append(enabled, c)
		}
	}
	if len(enabled) == 0 {
		return res, errors.New("no indexers set up yet: add Prowlarr or another indexer in Settings")
	}

	m := newMatcher(t)
	forms := SearchTitles(t.Title)
	author := ""
	if len(t.Authors) > 0 {
		author = t.Authors[0]
	}
	seen := map[string]bool{}
	var mu sync.Mutex // guards res and seen across concurrent queries
	run := func(q string) {
		var wg sync.WaitGroup
		for _, c := range enabled {
			wg.Add(1)
			go func() {
				defer wg.Done()
				cctx, cancel := context.WithTimeout(ctx, 100*time.Second)
				defer cancel()
				rs, err := Search(cctx, c, q)
				// Score outside the lock so indexers don't wait on each other.
				vs := make([]Verdict, len(rs))
				for i, r := range rs {
					r.SourceID, r.SourceURL = c.ID, c.URL
					vs[i] = m.evaluate(r)
				}
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					res.Errors = append(res.Errors, err.Error())
					s.Log.Warn("indexer search failed", "indexer", c.Name, "err", err)
					return
				}
				for _, v := range vs {
					r := v.Release
					key := r.InfoHash
					if key == "" {
						key = r.GUID
					}
					if key == "" {
						key = r.Title + "|" + r.Indexer
					}
					if seen[key] {
						continue
					}
					seen[key] = true
					res.Verdicts = append(res.Verdicts, v)
				}
			}()
		}
		wg.Wait()
	}
	// The book, and its series (collections are named for the series: "The
	// Lord of the Rings - Narrated by Andy Serkis"), searched at the same
	// time so the slower indexers are only waited on once.
	var queries []string
	for _, f := range forms {
		queries = append(queries, strings.TrimSpace(f+" "+author))
	}
	series := seriesNames(t)
	if len(series) > 0 && !strings.EqualFold(series[0], forms[0]) {
		queries = append(queries, strings.TrimSpace(series[0]+" "+author))
	}
	// A narration asked for by name: whole-series sets are named for the
	// series and the reader ("Harry Potter 1-7 - Stephen Fry"), and Llibro
	// splits a set into its books.
	if len(t.Narrators) > 0 && t.Narrators[0] != "" {
		for _, sn := range series {
			queries = append(queries, sn+" "+t.Narrators[0])
		}
	}
	var qwg sync.WaitGroup
	for _, q := range queries {
		qwg.Add(1)
		go func() { defer qwg.Done(); run(q) }()
	}
	qwg.Wait()
	// Few hits with the author added: try the title alone (some uploads
	// leave the author out, or spell it "J K Rowling").
	if len(res.Accepted()) < 2 && author != "" && len(strings.Fields(forms[0])) >= 2 {
		var wg sync.WaitGroup
		for _, f := range forms {
			wg.Add(1)
			go func() { defer wg.Done(); run(f) }()
		}
		wg.Wait()
	}
	s.fillSizes(ctx, m, res.Verdicts)
	slices.SortStableFunc(res.Verdicts, func(a, b Verdict) int {
		if (a.Reject == "") != (b.Reject == "") {
			if a.Reject == "" {
				return -1
			}
			return 1
		}
		return b.Score - a.Score
	})
	return res, nil
}

// fillSizes finds the real size of the best usable torrent releases whose
// indexer didn't give one (AudioBookBay never does), then scores them again:
// size checks (complete? one book or several?) need it. A .torrent file is
// read directly; a magnet link is looked up through the torrent client
// (MagnetSize). At most six, three at a time, 45 seconds in all.
func (s *Store) fillSizes(ctx context.Context, m *matcher, vs []Verdict) {
	var todo []int
	for i, v := range vs {
		if v.Reject == "" && v.Size == 0 && v.Protocol == "torrent" && (v.DownloadURL != "" || v.MagnetURL != "") {
			todo = append(todo, i)
		}
	}
	slices.SortStableFunc(todo, func(a, b int) int { return vs[b].Score - vs[a].Score })
	todo = todo[:min(len(todo), 6)]
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, i := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			n, err := s.releaseSize(ctx, vs[i].Release)
			r := vs[i].Release
			switch {
			case n > 0:
				r.Size = n
			case errors.Is(err, download.ErrNoPeers):
				r.NoPeers = true
			default:
				return // a slow site: leave it unknown
			}
			vs[i] = m.evaluate(r)
		}()
	}
	wg.Wait()
}

func (s *Store) releaseSize(ctx context.Context, r Release) (int64, error) {
	f, err := download.Fetch(ctx, r.DownloadURL, r.MagnetURL, r.Protocol, r.SourceURL, r.Title)
	if err != nil {
		return 0, err
	}
	if len(f.Torrent) > 0 {
		return download.TorrentSize(f.Torrent)
	}
	if f.Magnet == "" || s.MagnetSize == nil {
		return 0, nil
	}
	n, err := s.MagnetSize(ctx, f.Magnet)
	if err != nil && s.Log != nil && ctx.Err() == nil {
		s.Log.Debug("magnet lookup failed", "release", r.Title, "err", err)
	}
	return n, err
}
