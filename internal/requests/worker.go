package requests

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/store"
)

// Worker runs the request pipeline in the background.
type Worker struct {
	Store    *Store
	Indexers *indexer.Store
	Clients  *download.Store
	Log      *slog.Logger

	StallAfter  time.Duration        // no progress this long = stalled (default 60m)
	Stall       func() time.Duration // current setting; overrides StallAfter when set
	RetryEvery  time.Duration        // search again when nothing was found (default 6h)
	MaxAttempts int                  // failed grabs before giving up (default 3)
	Retry       func() time.Duration // current setting; overrides RetryEvery when set
	Attempts    func() int           // current setting; overrides MaxAttempts when set

	// OnDownloaded is called when a download finishes (starts processing).
	OnDownloaded func()

	kick chan struct{}
	once sync.Once

	mu    sync.Mutex
	cache map[int64]cachedSearch // last search per request, for manual grabs
	// byBook: the last interactive search on a book's page, before any
	// request (by ASIN): Grab there makes the request, then grabs from it.
	byBook map[string]cachedSearch
}

type cachedSearch struct {
	at  time.Time
	res indexer.Result
}

func (w *Worker) init() {
	w.once.Do(func() {
		w.kick = make(chan struct{}, 1)
		w.cache = map[int64]cachedSearch{}
		w.byBook = map[string]cachedSearch{}
		if w.StallAfter == 0 {
			w.StallAfter = 60 * time.Minute
		}
		if w.RetryEvery == 0 {
			w.RetryEvery = 6 * time.Hour
		}
		if w.MaxAttempts == 0 {
			w.MaxAttempts = 3
		}
	})
}

func (w *Worker) stallAfter() time.Duration {
	if w.Stall != nil {
		if d := w.Stall(); d > 0 {
			return d
		}
	}
	return w.StallAfter
}

func (w *Worker) retryEvery() time.Duration {
	if w.Retry != nil {
		if d := w.Retry(); d > 0 {
			return d
		}
	}
	return w.RetryEvery
}

func (w *Worker) maxAttempts() int {
	if w.Attempts != nil {
		if n := w.Attempts(); n > 0 {
			return n
		}
	}
	return w.MaxAttempts
}

// Kick asks for a pass soon (new request, approval, retry).
func (w *Worker) Kick() {
	w.init()
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Run loops until ctx ends: a pass every 30 s, or sooner when kicked.
func (w *Worker) Run(ctx context.Context) {
	w.init()
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		w.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.kick:
		}
	}
}

func (w *Worker) pass(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			w.Log.Error("request worker crashed; continuing", "panic", r)
		}
	}()
	w.watchDownloads(ctx)
	w.searchDue(ctx)
}

// searchDue searches for requests that are ready for it, one at a time.
func (w *Worker) searchDue(ctx context.Context) {
	rows, err := w.Store.DB.Query(ctx, "SELECT id FROM requests WHERE status = ? OR (status = ? AND next_search_at <= ?) ORDER BY updated_at",
		Searching, Waiting, now())
	if err != nil {
		w.Log.Warn("request worker", "err", err)
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		r, err := w.Store.Get(ctx, id)
		if err != nil {
			continue
		}
		w.searchAndGrab(ctx, r)
	}
}

func (w *Worker) target(ctx context.Context, r Request) indexer.Target {
	t := indexer.Target{Title: r.Title, Subtitle: r.Subtitle, Authors: r.Authors, Series: audible.WorkSeries(r.Series),
		RuntimeMin: r.RuntimeMin, Language: r.Language, Abridged: r.Abridged,
		Narrators: r.Narrators, NeedNarrator: r.AddVersion || r.Replace}
	if t.NeedNarrator {
		t.Have = w.Store.Held(ctx, r.BookID)
	}
	return t
}

// Search runs (and caches) an indexer search for a request.
func (w *Worker) Search(ctx context.Context, r Request) (indexer.Result, error) {
	w.init()
	res, err := w.Indexers.Find(ctx, w.target(ctx, r))
	if err != nil {
		return res, err
	}
	blocked, err := w.blocked(ctx, r.BookID)
	if err != nil {
		return res, err
	}
	for i := range res.Verdicts {
		v := &res.Verdicts[i]
		if v.Reject == "" && (blocked[v.GUID] || (v.InfoHash != "" && blocked[v.InfoHash])) {
			v.Reject, v.Score = "blocklisted: failed before", 0
		}
	}
	MarkImported(res.Verdicts, w.Store.Imported(ctx, r.BookID))
	w.mu.Lock()
	w.cache[r.ID] = cachedSearch{at: time.Now(), res: res}
	for id, c := range w.cache {
		if time.Since(c.at) > time.Hour {
			delete(w.cache, id)
		}
	}
	w.mu.Unlock()
	return res, nil
}

func (w *Worker) searchAndGrab(ctx context.Context, r Request) {
	w.Store.SetStatus(ctx, r.ID, Searching, "Searching indexers")
	res, err := w.Search(ctx, r)
	if err != nil {
		w.wait(ctx, r, err.Error())
		return
	}
	acc := res.Accepted()
	if len(acc) == 0 {
		msg := "No suitable release found yet"
		if len(res.Errors) > 0 {
			msg += " (" + res.Errors[0] + ")"
		}
		w.wait(ctx, r, msg)
		return
	}
	// A refused VIP torrent is that account's status, not a bad file. More
	// [VIP] releases fail the same way, so they don't use up the three tries
	// kept for releases from somewhere else.
	var otherErr error
	vipRefused := false
	triedOther := 0
	for _, v := range acc {
		vip := vipTagged(v.Title)
		if vip && vipRefused {
			continue
		}
		if !vip && triedOther >= 3 {
			break
		}
		if err := w.Grab(ctx, r, v.Release); err != nil {
			if vip && vipStatusFailure(err) {
				vipRefused = true
				w.Log.Info("VIP torrent refused, trying another source", "book", r.Title, "release", v.Title)
				continue
			}
			otherErr = err
			w.Log.Warn("grab failed, trying the next release", "book", r.Title, "release", v.Title, "err", err)
			if !vip {
				triedOther++
			}
			continue
		}
		return
	}
	if otherErr != nil {
		w.wait(ctx, r, "Couldn't start a download: "+otherErr.Error())
		return
	}
	w.wait(ctx, r, "No suitable release found yet (a VIP torrent was refused)")
}

// vipTagged is Prowlarr's mark on a MyAnonamouse torrent only VIP members can
// download. The site answers 406, which Prowlarr turns into a 500.
func vipTagged(title string) bool {
	return strings.Contains(strings.ToLower(title), "[vip]")
}

func vipStatusFailure(err error) bool {
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "fetching release:") && (strings.Contains(s, "500") || strings.Contains(s, "406"))
}

func (w *Worker) wait(ctx context.Context, r Request, why string) {
	next := time.Now().Add(w.retryEvery())
	w.Store.DB.Exec(ctx, "UPDATE requests SET status = ?, detail = ?, next_search_at = ?, updated_at = ? WHERE id = ?",
		Waiting, why+". Searching again "+next.Format("Jan 2 15:04"), next.Unix(), now(), r.ID)
	w.Log.Info("no release yet", "book", r.Title, "why", why)
}

// Grab sends a release to the matching download client.
func (w *Worker) Grab(ctx context.Context, r Request, rel indexer.Release) error {
	cfg, err := w.Clients.For(ctx, rel.Protocol)
	if err != nil {
		return fmt.Errorf("no %s download client set up", map[string]string{"torrent": "torrent", "usenet": "Usenet"}[rel.Protocol])
	}
	if rel.InfoHash != "" {
		if taken, _ := w.hashInUse(ctx, rel.InfoHash, r.ID); taken {
			return errors.New("that torrent is already downloading for another request")
		}
	}
	name := strings.TrimSpace(strings.Join(r.Authors[:min(1, len(r.Authors))], "") + " - " + r.Title)
	f, err := download.Fetch(ctx, rel.DownloadURL, rel.MagnetURL, rel.Protocol, rel.SourceURL, name)
	if err != nil {
		return err
	}
	if f.InfoHash != "" {
		if taken, _ := w.hashInUse(ctx, f.InfoHash, r.ID); taken {
			return errors.New("that torrent is already downloading for another request")
		}
	}
	client, _, err := w.Clients.Client(ctx, cfg.ID)
	if err != nil {
		return err
	}
	ref, err := client.Add(ctx, f.Item)
	if err != nil {
		return err
	}
	// qBittorrent's own share limits pause a torrent after an hour or at
	// ratio 1. MyAnonamouse requires each download to keep seeding, so this
	// torrent is exempt. A failure here is logged: the grab itself worked.
	if IsMam(rel.Indexer) {
		if s, ok := client.(interface {
			SeedWithoutLimit(context.Context, string) error
		}); ok {
			if err := s.SeedWithoutLimit(ctx, ref); err != nil {
				w.Log.Warn("couldn't lift the seed limit", "book", r.Title, "err", err)
			}
		}
	}
	t := now()
	if _, err := w.Store.DB.Exec(ctx, `INSERT INTO downloads
		(request_id, client_id, client_ref, title, guid, info_hash, indexer, protocol, size, status, progress, last_progress_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', 0, ?, ?, ?)`,
		r.ID, cfg.ID, ref, rel.Title, rel.GUID, f.InfoHash, rel.Indexer, rel.Protocol, rel.Size, t, t, t); err != nil {
		client.Remove(ctx, ref, true)
		return err
	}
	w.Store.SetStatus(ctx, r.ID, Downloading, "Downloading from "+rel.Indexer)
	w.Log.Info("grabbed", "book", r.Title, "release", rel.Title, "client", cfg.Name)
	return nil
}

// MamSeedFor: MyAnonamouse asks for 72 hours of seeding within 30 days. Two
// weeks leaves room for the client being off.
const MamSeedFor = 14 * 24 * time.Hour

func IsMam(indexer string) bool {
	n := strings.ToLower(indexer)
	return strings.Contains(n, "myanonamouse") || n == "mam"
}

// KeepMamSeed leaves a finished MyAnonamouse torrent in the client, since the
// site counts the download until it has been seeded even if Llibro can't use
// the files. It lifts qBittorrent's share limits, and removeSeeded takes the
// torrent out after MamSeedFor. Reports whether the torrent was kept.
func KeepMamSeed(ctx context.Context, s *Store, clients *download.Store, log *slog.Logger, d Download) bool {
	if d.Protocol != "torrent" || !IsMam(d.Indexer) || (d.Status != download.Completed && d.Progress < 1) {
		return false
	}
	if c, _, err := clients.Client(ctx, d.ClientID); err == nil {
		if q, ok := c.(interface {
			SeedWithoutLimit(context.Context, string) error
		}); ok {
			if err := q.SeedWithoutLimit(ctx, d.Ref); err != nil {
				log.Warn("couldn't lift the seed limit", "err", err)
			}
		}
	}
	if err := s.SeedUntil(ctx, d.ID, time.Now().Add(MamSeedFor)); err != nil {
		log.Warn("couldn't set when the torrent stops seeding", "title", d.Title, "err", err)
	}
	log.Info("keeping MyAnonamouse torrent seeding", "release", d.Title)
	return true
}

// RememberSearch keeps a book page's interactive search (by ASIN) for an
// hour, so Grab there finds the release that was on screen.
func (w *Worker) RememberSearch(asin string, res indexer.Result) {
	w.init()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.byBook[strings.ToUpper(asin)] = cachedSearch{at: time.Now(), res: res}
	for k, c := range w.byBook {
		if time.Since(c.at) > time.Hour {
			delete(w.byBook, k)
		}
	}
}

// GrabGUID grabs a release picked by hand: from the request's last search,
// or the search on the book's page, or (neither kept) a fresh search,
// where the release is also known by its name (title, as the page showed
// it): some indexers give a release a new id on every search.
func (w *Worker) GrabGUID(ctx context.Context, r Request, guid, title string) error {
	w.init()
	w.mu.Lock()
	var kept []indexer.Result
	if c, ok := w.cache[r.ID]; ok {
		kept = append(kept, c.res)
	}
	if c, ok := w.byBook[strings.ToUpper(r.ASIN)]; ok && time.Since(c.at) <= time.Hour {
		kept = append(kept, c.res)
	}
	w.mu.Unlock()
	grab := func(rel indexer.Release) error {
		if d := r.Download; d != nil && download.IsActive(d.Status) {
			w.dropDownload(ctx, r, *d, "replaced by a hand-picked release", false)
		}
		return w.Grab(ctx, r, rel)
	}
	for _, res := range kept {
		for _, v := range res.Verdicts {
			if v.GUID == guid {
				return grab(v.Release)
			}
		}
	}
	// Not kept: search again, and find it by id or by name.
	res, err := w.Search(ctx, r)
	if err != nil {
		return err
	}
	for _, v := range res.Verdicts {
		if v.GUID == guid {
			return grab(v.Release)
		}
	}
	for _, v := range res.Verdicts {
		if title != "" && v.Title == title {
			return grab(v.Release)
		}
	}
	return errors.New("that release isn't on the indexer any more: search again")
}

func (w *Worker) hashInUse(ctx context.Context, hash string, requestID int64) (bool, error) {
	var n int
	err := w.Store.DB.QueryRow(ctx, "SELECT count(*) FROM downloads WHERE info_hash = ? AND request_id <> ? AND status IN ("+activeDLSQL+")",
		append([]any{hash, requestID}, activeDLArgs...)...).Scan(&n)
	return n > 0, err
}

func (w *Worker) blocked(ctx context.Context, bookID int64) (map[string]bool, error) {
	rows, err := w.Store.DB.Query(ctx, "SELECT guid, info_hash FROM blocklist WHERE book_id = ?", bookID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var g, h string
		rows.Scan(&g, &h)
		if g != "" {
			out[g] = true
		}
		if h != "" {
			out[h] = true
		}
	}
	return out, rows.Err()
}

var activeDLSQL, activeDLArgs = store.In(download.Active)

// watchDownloads polls clients and moves requests along.
func (w *Worker) watchDownloads(ctx context.Context) {
	rows, err := w.Store.DB.Query(ctx, `SELECT d.id, d.request_id, d.client_id, d.client_ref, d.progress, d.last_progress_at, d.status
		FROM downloads d JOIN requests r ON r.id = d.request_id
		WHERE d.status IN (`+activeDLSQL+`) AND r.status = ?`, append(activeDLArgs, Downloading)...)
	if err != nil {
		w.Log.Warn("watch downloads", "err", err)
		return
	}
	type row struct {
		id, req, client int64
		ref, status     string
		progress        float64
		lastProgress    int64
	}
	byClient := map[int64][]row{}
	for rows.Next() {
		var x row
		rows.Scan(&x.id, &x.req, &x.client, &x.ref, &x.progress, &x.lastProgress, &x.status)
		byClient[x.client] = append(byClient[x.client], x)
	}
	rows.Close()

	for clientID, ds := range byClient {
		client, cfg, err := w.Clients.Client(ctx, clientID)
		if err != nil {
			continue
		}
		refs := make([]string, len(ds))
		for i, d := range ds {
			refs[i] = d.ref
		}
		states, err := client.States(ctx, refs)
		if err != nil {
			w.Log.Warn("download client unreachable", "client", cfg.Name, "err", err)
			continue
		}
		for _, d := range ds {
			st := states[d.ref]
			r, err := w.Store.Get(ctx, d.req)
			if err != nil {
				continue
			}
			t := now()
			last := d.lastProgress
			if st.Progress > d.progress+0.0005 {
				last = t
			}
			switch st.Status {
			case download.Completed:
				w.Store.DB.Exec(ctx, "UPDATE downloads SET status = ?, progress = 1, content_path = ?, updated_at = ? WHERE id = ?", download.Completed, st.Path, t, d.id)
				w.Store.SetStatus(ctx, r.ID, Downloaded, "Downloaded, waiting to be added to the library")
				w.Log.Info("download finished", "book", r.Title)
				if w.OnDownloaded != nil {
					w.OnDownloaded()
				}
				continue
			case download.Failed:
				w.dropDownload(ctx, r, *r.Download, "download failed: "+st.Error, true)
				continue
			case download.Missing:
				w.dropDownload(ctx, r, *r.Download, "removed from "+cfg.Name, true)
				continue
			case download.Paused, download.Queued:
				// Paused on purpose, or waiting its turn: the stall clock only
				// runs while it's actually trying to download.
				last = t
			}
			if st.Status != d.status || st.Progress != d.progress || last != d.lastProgress {
				w.Store.DB.Exec(ctx, "UPDATE downloads SET status = ?, progress = ?, last_progress_at = ?, updated_at = ? WHERE id = ?",
					st.Status, st.Progress, last, t, d.id)
			}
			// Only active transfers can stall; a job waiting its turn in the
			// client's queue isn't stuck.
			stall := w.stallAfter()
			if (st.Status == download.Downloading || st.Status == download.Stalled) && time.Since(time.Unix(last, 0)) > stall {
				mins := int(stall.Minutes())
				w.dropDownload(ctx, r, *r.Download, fmt.Sprintf("stalled: no progress for %d minutes at %.0f%%", mins, st.Progress*100), true)
			}
		}
	}
}

// dropDownload blocklists a download's release, removes it from the client,
// and sends the request back to searching (or fails it after MaxAttempts).
func (w *Worker) dropDownload(ctx context.Context, r Request, d Download, reason string, retry bool) {
	var guid, hash string
	w.Store.DB.QueryRow(ctx, "SELECT guid, info_hash FROM downloads WHERE id = ?", d.ID).Scan(&guid, &hash)
	w.Store.DB.Exec(ctx, "INSERT INTO blocklist (book_id, guid, info_hash, title, reason, created_at) VALUES (?, ?, ?, ?, ?, ?)",
		r.BookID, guid, hash, d.Title, reason, now())
	w.Store.MarkDownload(ctx, d.ID, download.Failed, reason)
	if !KeepMamSeed(ctx, w.Store, w.Clients, w.Log, d) {
		if err := w.Clients.Remove(ctx, d.ClientID, d.Ref, true); err != nil {
			w.Log.Warn("couldn't remove from download client", "err", err)
		}
	}
	w.Log.Info("download dropped", "book", r.Title, "release", d.Title, "reason", reason)
	if !retry {
		return
	}
	attempts := r.Attempts + 1
	if attempts >= w.maxAttempts() {
		w.Store.DB.Exec(ctx, "UPDATE requests SET attempts = ?, updated_at = ? WHERE id = ?", attempts, now(), r.ID)
		w.Store.SetStatus(ctx, r.ID, Failed, fmt.Sprintf("Gave up after %d releases failed. Last: %s", attempts, reason))
		return
	}
	w.Store.DB.Exec(ctx, "UPDATE requests SET status = ?, detail = ?, attempts = ?, updated_at = ? WHERE id = ?",
		Searching, "Trying another release ("+reason+")", attempts, now(), r.ID)
	w.Kick()
}

// Cancel stops a request and removes its download.
func (w *Worker) Cancel(ctx context.Context, r Request) error {
	if d := r.Download; d != nil && download.IsActive(d.Status) {
		if err := w.Clients.Remove(ctx, d.ClientID, d.Ref, true); err != nil {
			w.Log.Warn("couldn't remove from download client", "err", err)
		}
		w.Store.MarkDownload(ctx, d.ID, download.Removed, "")
	} else if d != nil && d.Status == download.Completed {
		// Finished but never added to the library: it still has to seed.
		KeepMamSeed(ctx, w.Store, w.Clients, w.Log, *d)
	}
	return w.Store.SetStatus(ctx, r.ID, Cancelled, "Cancelled")
}
