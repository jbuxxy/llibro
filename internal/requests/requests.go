// Package requests turns "I want this book" into a finished download:
// request → (approval) → search → grab → watch → downloaded. One active
// request per book; stalled or failed downloads are blocklisted and the next
// best release is tried.
package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/jbuxxy/llibro/internal/indexer"
	"slices"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/settings"
	"github.com/jbuxxy/llibro/internal/store"
)

// Statuses.
const (
	Pending     = "pending"     // waiting for an admin to approve
	Searching   = "searching"   // looking for a release now
	Waiting     = "waiting"     // nothing suitable yet; searches again later
	Downloading = "downloading" // in the download client
	Downloaded  = "downloaded"  // finished downloading; next: processing
	Processing  = "processing"  // being merged/tagged/moved into the library
	Available   = "available"   // in the library
	Failed      = "failed"
	Cancelled   = "cancelled"
	Denied      = "denied"
)

// active statuses hold the book's one request slot; terminal ones are history.
var (
	active                = []string{Pending, Searching, Waiting, Downloading, Downloaded, Processing}
	activeSQL, activeArgs = store.In(active)
	terminal              = []string{Available, Failed, Cancelled, Denied}
)

// IsActive reports whether a request in this status is still in progress.
func IsActive(status string) bool { return slices.Contains(active, status) }

type Request struct {
	ID         int64            `json:"id"`
	BookID     int64            `json:"bookId"`
	UserID     int64            `json:"userId,omitempty"`
	Username   string           `json:"username,omitempty"`
	ASIN       string           `json:"asin"`
	Title      string           `json:"title"`
	Subtitle   string           `json:"subtitle,omitempty"`
	Authors    []string         `json:"authors"`
	Narrators  []string         `json:"narrators"`
	Series     []audible.Series `json:"series,omitempty"`
	RuntimeMin int              `json:"runtimeMin"`
	Language   string           `json:"language,omitempty"`
	Abridged   bool             `json:"abridged,omitempty"`
	CoverURL   string           `json:"coverUrl,omitempty"`
	Status     string           `json:"status"`
	Detail     string           `json:"detail,omitempty"`
	Attempts   int              `json:"attempts"`
	NextSearch int64            `json:"nextSearchAt,omitempty"` // unix seconds; waiting requests search again then
	Replace    bool             `json:"replace"`                // replaces the copy already in the library
	AddVersion bool             `json:"addVersion"`             // another narration, kept beside the copy in the library
	Note       string           `json:"note,omitempty"`         // from whoever asked: why this book or version
	// FromRequest: this book came along in a collection downloaded for that
	// request; nobody asked for it, so keeping it is a decision.
	FromRequest int64     `json:"fromRequest,omitempty"`
	CreatedAt   int64     `json:"createdAt"`
	UpdatedAt   int64     `json:"updatedAt"`
	Download    *Download `json:"download,omitempty"`
}

type Download struct {
	ID       int64   `json:"id"`
	ClientID int64   `json:"-"`
	Ref      string  `json:"-"`
	Title    string  `json:"title"`
	Indexer  string  `json:"indexer"`
	Protocol string  `json:"protocol"`
	Size     int64   `json:"size"`
	Status   string  `json:"status"`
	Progress float64 `json:"progress"`
	Path     string  `json:"-"`
	Error    string  `json:"error,omitempty"`
}

// Limits is the default request allowance (Settings → Requests).
type Limits struct {
	Count int `json:"count"` // 0 = unlimited
	Days  int `json:"days"`
}

// Quota is a user's allowance and how much of it is used.
type Quota struct {
	Limit int `json:"limit"` // 0 = unlimited
	Days  int `json:"days"`
	Used  int `json:"used"`
}

func (q Quota) Full() bool { return q.Limit > 0 && q.Used >= q.Limit }

var (
	ErrLimit     = errors.New("request limit reached")
	ErrInLibrary = errors.New("already in your library")
	ErrRequested = errors.New("already requested")
	ErrNotFound  = errors.New("no such request")
)

type Store struct {
	DB    *store.DB
	Books *books.Store
	// OnChange is called (in the background) after a request is created or
	// changes status: notifications hang off it.
	OnChange func(ctx context.Context, r Request)
}

func (s *Store) changed(ctx context.Context, id int64) {
	if s.OnChange == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if r, err := s.Get(ctx, id); err == nil {
			s.OnChange(ctx, r)
		}
	}()
}

func now() int64 { return time.Now().Unix() }

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func init() {
	// Book merges carry requests and blocklist entries along. If both books
	// had an active request, keep the older one and cancel the newer.
	books.OnMerge(func(ctx context.Context, tx *store.Tx, from, into int64) error {
		// A request on the merged-away book that duplicates one on the kept
		// book (same edition, or both plain requests) is cancelled.
		if _, err := tx.Exec(ctx, `UPDATE requests SET status = ?, detail = ?, updated_at = ?
			WHERE book_id = ? AND status IN (`+activeSQL+`) AND EXISTS (
				SELECT 1 FROM requests k WHERE k.book_id = ? AND k.status IN (`+activeSQL+`)
				AND (k.asin = requests.asin OR (k.add_version = 0 AND requests.add_version = 0)))`,
			append(append(append([]any{Cancelled, "duplicate of another request for the same book", now(), from}, activeArgs...), into), activeArgs...)...); err != nil {
			return err
		}
		for _, q := range []string{"UPDATE requests SET book_id = ? WHERE book_id = ?", "UPDATE blocklist SET book_id = ? WHERE book_id = ?",
			"UPDATE decisions SET book_id = ? WHERE book_id = ?"} {
			if _, err := tx.Exec(ctx, q, into, from); err != nil {
				return err
			}
		}
		return nil
	})
}

// Create requests a book. Admins and auto-approve users skip approval.
// CreateOpts adjusts a new request.
type CreateOpts struct {
	Approved   bool // skip approval
	Replace    bool // the book is in the library already: get a new copy and replace it
	AddVersion bool // the book is in the library already: add this edition beside it
	Hold       bool // don't search: a release is about to be grabbed by hand
	Note       string
	// FromRequest: an extra book in a collection downloaded for that request.
	FromRequest int64
}

func (s *Store) Create(ctx context.Context, p audible.Product, userID int64, approved bool) (Request, error) {
	return s.CreateWith(ctx, p, userID, CreateOpts{Approved: approved})
}

func (s *Store) CreateWith(ctx context.Context, p audible.Product, userID int64, o CreateOpts) (Request, error) {
	bookID, err := s.Books.Resolve(ctx, p.Record())
	if err != nil {
		return Request{}, err
	}
	// An active request for this edition wins over "you have the book": a
	// release picked for it (Grab) fills that request.
	if existing, err := s.ActiveConflict(ctx, bookID, p.ASIN, o.AddVersion); err == nil {
		return existing, ErrRequested
	}
	if !o.Replace && !o.AddVersion {
		have, err := library.InLibrary(ctx, s.DB, []int64{bookID})
		if err != nil {
			return Request{}, err
		}
		if have[bookID] {
			return Request{}, ErrInLibrary
		}
	}
	status, detail := Pending, "Waiting for approval"
	switch {
	case o.Hold:
		// Waiting with no next search time: the search loop leaves it alone.
		status, detail = Waiting, "Grabbing the release you picked"
	case o.Approved:
		status, detail = Searching, "Queued for search"
	}
	if o.Replace && status != Pending {
		detail += " (will replace the copy in your library)"
	}
	if o.AddVersion && status != Pending {
		detail += " (a new version, kept beside the one you have)"
	}
	t := now()
	var id int64
	err = s.DB.QueryRow(ctx, `INSERT INTO requests
		(book_id, user_id, asin, title, subtitle, authors, narrators, series, runtime_min, language, abridged, cover_url, status, detail, replace_existing, add_version, note, from_request, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
		bookID, nullID(userID), p.ASIN, p.Title, p.Subtitle, mustJSON(p.Authors), mustJSON(p.Narrators), mustJSON(p.Series),
		p.RuntimeMin, p.Language, store.Bool(p.Abridged), p.CoverURL, status, detail, store.Bool(o.Replace), store.Bool(o.AddVersion), o.Note, o.FromRequest, t, t).Scan(&id)
	if err != nil {
		// Another request for this book got in first (the unique index).
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			if existing, e := s.ActiveConflict(ctx, bookID, p.ASIN, o.AddVersion); e == nil {
				return existing, ErrRequested
			}
		}
		return Request{}, err
	}
	if o.Hold {
		// Out of the automatic search loop for now; if the hand-picked grab
		// never happens, normal searching takes over after an hour.
		s.DB.Exec(ctx, "UPDATE requests SET next_search_at = ? WHERE id = ?", time.Now().Add(time.Hour).Unix(), id)
	}
	s.changed(ctx, id)
	return s.Get(ctx, id)
}

// selectReq reads requests with their user and latest download in one query.
const selectReq = `SELECT r.id, r.book_id, COALESCE(r.user_id, 0), COALESCE(u.username, ''), r.asin, r.title, r.subtitle, r.authors, r.narrators, r.series,
	r.runtime_min, r.language, r.abridged, r.cover_url, r.status, r.detail, r.attempts, r.created_at, r.updated_at, r.replace_existing, r.add_version, r.next_search_at, r.note, r.from_request,
	d.id, d.client_id, d.client_ref, d.title, d.indexer, d.protocol, d.size, d.status, d.progress, d.content_path, d.error
	FROM requests r
	LEFT JOIN users u ON u.id = r.user_id
	LEFT JOIN downloads d ON d.id = (SELECT max(id) FROM downloads WHERE request_id = r.id) `

func scanReq(row interface{ Scan(...any) error }) (Request, error) {
	var r Request
	var authors, narrators, series string
	var abridged, replace, version int
	var dID, dClient sql.NullInt64
	var dRef, dTitle, dIndexer, dProto, dStatus, dPath, dErr sql.NullString
	var dSize sql.NullInt64
	var dProgress sql.NullFloat64
	err := row.Scan(&r.ID, &r.BookID, &r.UserID, &r.Username, &r.ASIN, &r.Title, &r.Subtitle, &authors, &narrators, &series,
		&r.RuntimeMin, &r.Language, &abridged, &r.CoverURL, &r.Status, &r.Detail, &r.Attempts, &r.CreatedAt, &r.UpdatedAt, &replace, &version, &r.NextSearch, &r.Note, &r.FromRequest,
		&dID, &dClient, &dRef, &dTitle, &dIndexer, &dProto, &dSize, &dStatus, &dProgress, &dPath, &dErr)
	if err != nil {
		return r, err
	}
	r.Abridged, r.Replace, r.AddVersion = abridged != 0, replace != 0, version != 0
	json.Unmarshal([]byte(authors), &r.Authors)
	json.Unmarshal([]byte(narrators), &r.Narrators)
	json.Unmarshal([]byte(series), &r.Series)
	if r.Authors == nil {
		r.Authors = []string{}
	}
	if r.Narrators == nil {
		r.Narrators = []string{}
	}
	if dID.Valid {
		r.Download = &Download{ID: dID.Int64, ClientID: dClient.Int64, Ref: dRef.String, Title: dTitle.String, Indexer: dIndexer.String,
			Protocol: dProto.String, Size: dSize.Int64, Status: dStatus.String, Progress: dProgress.Float64, Path: dPath.String, Error: dErr.String}
	}
	return r, nil
}

func (s *Store) Get(ctx context.Context, id int64) (Request, error) {
	r, err := scanReq(s.DB.QueryRow(ctx, selectReq+"WHERE r.id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

// ActiveConflict finds an active request a new one would duplicate: the
// same edition, or (for a plain, non-version request) any plain request
// for the book.
func (s *Store) ActiveConflict(ctx context.Context, bookID int64, asin string, version bool) (Request, error) {
	var id int64
	err := s.DB.QueryRow(ctx, `SELECT id FROM requests WHERE book_id = ? AND status IN (`+activeSQL+`)
		AND (asin = ? OR (? = 0 AND add_version = 0)) ORDER BY id LIMIT 1`,
		append(append([]any{bookID}, activeArgs...), asin, store.Bool(version))...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	if err != nil {
		return Request{}, err
	}
	return s.Get(ctx, id)
}

// ActiveFor returns the book's active request.
func (s *Store) ActiveFor(ctx context.Context, bookID int64) (Request, error) {
	var id int64
	err := s.DB.QueryRow(ctx, "SELECT id FROM requests WHERE book_id = ? AND status IN ("+activeSQL+")",
		append([]any{bookID}, activeArgs...)...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Request{}, ErrNotFound
	}
	if err != nil {
		return Request{}, err
	}
	return s.Get(ctx, id)
}

// ActiveStatus maps book ids to their active request status (search badges).
func (s *Store) ActiveStatus(ctx context.Context, bookIDs []int64) (map[int64]string, error) {
	out := map[int64]string{}
	ids := slices.DeleteFunc(slices.Clone(bookIDs), func(id int64) bool { return id == 0 })
	if len(ids) == 0 {
		return out, nil
	}
	idSQL, args := store.In(ids)
	rows, err := s.DB.Query(ctx, "SELECT book_id, status FROM requests WHERE book_id IN ("+idSQL+") AND status IN ("+activeSQL+")",
		append(args, activeArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var st string
		if err := rows.Scan(&id, &st); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

// List returns requests newest first; userID 0 = everyone's.
func (s *Store) List(ctx context.Context, userID int64, limit int) ([]Request, error) {
	q := selectReq
	var args []any
	if userID != 0 {
		q += " WHERE r.user_id = ?"
		args = append(args, userID)
	}
	q += " ORDER BY r.created_at DESC, r.id DESC LIMIT ?"
	args = append(args, limit)
	rows, err := s.DB.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	out := []Request{}
	for rows.Next() {
		r, err := scanReq(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	rows.Close()
	return out, rows.Err()
}

// LoadLimits reads the default allowance.
func (s *Store) LoadLimits(ctx context.Context) (Limits, error) {
	l := Limits{Days: 7}
	_, err := settings.Get(ctx, s.DB, "limits", &l)
	if l.Days <= 0 {
		l.Days = 7
	}
	return l, err
}

func (s *Store) SaveLimits(ctx context.Context, l Limits) error {
	if l.Count < 0 || l.Days < 1 || l.Days > 365 {
		return errors.New("the limit must be 0 or more, over 1 to 365 days")
	}
	return settings.Set(ctx, s.DB, "limits", l)
}

// QuotaFor works out a user's allowance: their own limit if set, else the
// default; admins are never limited. Denied and cancelled requests don't count.
func (s *Store) QuotaFor(ctx context.Context, userID int64, admin bool) (Quota, error) {
	l, err := s.LoadLimits(ctx)
	if err != nil {
		return Quota{}, err
	}
	q := Quota{Limit: l.Count, Days: l.Days}
	if admin || userID == 0 {
		q.Limit = 0
		return q, nil
	}
	var own sql.NullInt64
	if err := s.DB.QueryRow(ctx, "SELECT request_limit FROM users WHERE id = ?", userID).Scan(&own); err != nil {
		return q, err
	}
	if own.Valid {
		q.Limit = int(own.Int64)
	}
	if q.Limit == 0 {
		return q, nil
	}
	since := time.Now().Add(-time.Duration(q.Days) * 24 * time.Hour).Unix()
	err = s.DB.QueryRow(ctx, "SELECT count(*) FROM requests WHERE user_id = ? AND created_at >= ? AND status NOT IN (?, ?)",
		userID, since, Denied, Cancelled).Scan(&q.Used)
	return q, err
}

// MarkDownload records a download's new state (and why, for failures).
func (s *Store) MarkDownload(ctx context.Context, downloadID int64, status, errText string) error {
	_, err := s.DB.Exec(ctx, "UPDATE downloads SET status = ?, error = ?, updated_at = ? WHERE id = ?", status, errText, now(), downloadID)
	return err
}

// ResetForSearch starts a request's search over (retry).
func (s *Store) ResetForSearch(ctx context.Context, id int64) error {
	_, err := s.DB.Exec(ctx, "UPDATE requests SET status = ?, detail = ?, attempts = 0, next_search_at = 0, finished_at = 0, updated_at = ? WHERE id = ?",
		Searching, "Searching again", now(), id)
	return err
}

// ResumeInterrupted puts requests a restart caught mid-processing back in
// the queue, and returns how many.
func (s *Store) ResumeInterrupted(ctx context.Context) (int64, error) {
	res, err := s.DB.Exec(ctx, "UPDATE requests SET status = ?, detail = ?, updated_at = ? WHERE status = ?",
		Downloaded, "Restarting after Llibro restarted", now(), Processing)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// SetStatus moves a request on, recording why.
func (s *Store) SetStatus(ctx context.Context, id int64, status, detail string) error {
	fin := int64(0)
	if slices.Contains(terminal, status) {
		fin = now()
	}
	_, err := s.DB.Exec(ctx, "UPDATE requests SET status = ?, detail = ?, updated_at = ?, finished_at = CASE WHEN ? > 0 THEN ? ELSE finished_at END WHERE id = ?",
		status, detail, now(), fin, fin, id)
	if err == nil {
		s.changed(ctx, id)
	}
	return err
}

func nullID(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// WrongVersion handles a download that turned out to be a different version
// than the request asked for (it was kept, as another version): the release
// is blocklisted and the request searches again.
func (s *Store) WrongVersion(ctx context.Context, r Request, reason string) error {
	return s.searchAgain(ctx, r, reason, "Got a different version ("+reason+"). Searching again for the one you asked for.")
}

// Discarded blocks a download that's no use (already have that copy, or
// its audio is broken) and searches again.
func (s *Store) Discarded(ctx context.Context, r Request, reason string) error {
	return s.searchAgain(ctx, r, reason, "Threw that download away: "+reason+". Searching again.")
}

func (s *Store) searchAgain(ctx context.Context, r Request, reason, status string) error {
	if d := r.Download; d != nil {
		var guid, hash string
		s.DB.QueryRow(ctx, "SELECT guid, info_hash FROM downloads WHERE id = ?", d.ID).Scan(&guid, &hash)
		if _, err := s.DB.Exec(ctx, "INSERT INTO blocklist (book_id, guid, info_hash, title, reason, created_at) VALUES (?, ?, ?, ?, ?, ?)",
			r.BookID, guid, hash, d.Title, reason, now()); err != nil {
			return err
		}
	}
	if _, err := s.DB.Exec(ctx, "UPDATE requests SET attempts = attempts + 1, updated_at = ? WHERE id = ?", now(), r.ID); err != nil {
		return err
	}
	return s.SetStatus(ctx, r.ID, Searching, status)
}

// Held lists the copies of a book already in the library, for telling a
// release of another version from one of the copy you have. The narrator is
// the one the audio's length matched, when it did.
func (s *Store) Held(ctx context.Context, bookID int64) []indexer.Held {
	rows, err := s.DB.Query(ctx, `SELECT CASE WHEN edition_match IN ('verified', 'mislabelled') AND edition_narrator <> '' THEN edition_narrator ELSE narrator END,
		CASE WHEN audio_sec > 0 THEN audio_sec ELSE duration_sec END
		FROM library_items WHERE source = 'disk' AND book_id = ? AND audio_files > 0`, bookID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []indexer.Held
	for rows.Next() {
		var h indexer.Held
		var sec int
		if rows.Scan(&h.Narrator, &sec) == nil {
			h.RuntimeMin = (sec + 30) / 60
			out = append(out, h)
		}
	}
	return out
}

// Imported are the releases a copy of this book was imported from, while
// the book still has a copy on disk: by guid, info hash and lower-cased
// title (a magnet's guid can differ between searches of the same torrent).
func (s *Store) Imported(ctx context.Context, bookID int64) map[string]bool {
	out := map[string]bool{}
	rows, err := s.DB.Query(ctx, `SELECT d.guid, d.info_hash, d.title FROM downloads d JOIN requests r ON r.id = d.request_id
		WHERE r.book_id = ? AND d.status = 'imported'
		AND EXISTS (SELECT 1 FROM library_items li WHERE li.book_id = r.book_id AND li.source = 'disk' AND li.audio_files > 0)`, bookID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var g, h, t string
		if rows.Scan(&g, &h, &t) != nil {
			continue
		}
		for _, k := range []string{g, strings.ToLower(h), "title:" + strings.ToLower(strings.TrimSpace(t))} {
			if k != "" && k != "title:" {
				out[k] = true
			}
		}
	}
	return out
}

// MarkImported rejects releases this book was already imported from: what
// they'd bring is in the library. (Grab Anyway still can.)
func MarkImported(vs []indexer.Verdict, have map[string]bool) {
	for i := range vs {
		v := &vs[i]
		if v.Reject == "" && (have[v.GUID] || (v.InfoHash != "" && have[strings.ToLower(v.InfoHash)]) || have["title:"+strings.ToLower(strings.TrimSpace(v.Title))]) {
			v.Reject, v.Score = "already in your library: imported from this release", 0
		}
	}
}

// Unblock lets a blocklisted release be grabbed again for this book.
func (s *Store) Unblock(ctx context.Context, bookID int64, guid, title string) error {
	_, err := s.DB.Exec(ctx, "DELETE FROM blocklist WHERE book_id = ? AND ((guid <> '' AND guid = ?) OR title = ?)", bookID, guid, title)
	return err
}

// EditionRequest is an active request for one edition of a book.
type EditionRequest struct {
	ID     int64
	Status string
}

// ActiveByEdition maps book → edition ASIN (upper case) → its active request.
func (s *Store) ActiveByEdition(ctx context.Context, bookIDs []int64) (map[int64]map[string]EditionRequest, error) {
	out := map[int64]map[string]EditionRequest{}
	ids := slices.DeleteFunc(slices.Clone(bookIDs), func(id int64) bool { return id == 0 })
	if len(ids) == 0 {
		return out, nil
	}
	idSQL, args := store.In(ids)
	rows, err := s.DB.Query(ctx, "SELECT id, book_id, asin, status FROM requests WHERE book_id IN ("+idSQL+") AND status IN ("+activeSQL+")",
		append(args, activeArgs...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var reqID, id int64
		var asin, st string
		if err := rows.Scan(&reqID, &id, &asin, &st); err != nil {
			return nil, err
		}
		if out[id] == nil {
			out[id] = map[string]EditionRequest{}
		}
		out[id][strings.ToUpper(asin)] = EditionRequest{ID: reqID, Status: st}
	}
	return out, rows.Err()
}

// SetUse switches a pending request for a book already in the library
// between adding a version and replacing the copy (the admin's choice when
// approving someone else's request).
func (s *Store) SetUse(ctx context.Context, id int64, replace bool) error {
	_, err := s.DB.Exec(ctx, "UPDATE requests SET replace_existing = ?, add_version = ? WHERE id = ? AND status = ?",
		store.Bool(replace), store.Bool(!replace), id, Pending)
	return err
}

// SeedUntil schedules a finished torrent's removal from its client.
func (s *Store) SeedUntil(ctx context.Context, downloadID int64, at time.Time) error {
	_, err := s.DB.Exec(ctx, "UPDATE downloads SET remove_at = ?, updated_at = ? WHERE id = ?", at.Unix(), now(), downloadID)
	return err
}

// SeedDone is a finished torrent whose seed time is up.
type SeedDone struct {
	ID       int64
	ClientID int64
	Ref      string
	Title    string
}

// SeedingDone lists finished torrents whose seed time is up.
func (s *Store) SeedingDone(ctx context.Context, at time.Time) ([]SeedDone, error) {
	rows, err := s.DB.Query(ctx, "SELECT id, client_id, client_ref, title FROM downloads WHERE remove_at > 0 AND remove_at <= ?", at.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeedDone
	for rows.Next() {
		var d SeedDone
		if err := rows.Scan(&d.ID, &d.ClientID, &d.Ref, &d.Title); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SeedingRemoved marks a torrent as removed after seeding.
func (s *Store) SeedingRemoved(ctx context.Context, downloadID int64) error {
	_, err := s.DB.Exec(ctx, "UPDATE downloads SET remove_at = 0, updated_at = ? WHERE id = ?", now(), downloadID)
	return err
}
