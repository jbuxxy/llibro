package api

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/cleanup"
	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/work"
)

// LibraryBook is one book on the Library page: in the library, requested,
// or both (a replacement on its way).
type LibraryBook struct {
	ID          int64              `json:"id"`
	Title       string             `json:"title"`
	Author      string             `json:"author"`
	Series      string             `json:"series,omitempty"`
	SeriesSeq   string             `json:"seriesSeq,omitempty"`
	ASIN        string             `json:"asin,omitempty"`
	CoverURL    string             `json:"coverUrl,omitempty"`
	DurationSec int                `json:"durationSec,omitempty"`
	AddedAt     string             `json:"addedAt"`
	InLibrary   bool               `json:"inLibrary"`
	Folder      string             `json:"folder,omitempty"`  // admins only
	Versions    []Version          `json:"versions"`          // every copy on disk (folders for admins only)
	Requests    []requests.Request `json:"requests"`          // active requests: the book, or more versions of it
	Decisions   []library.Decision `json:"decisions"`         // admins: copies waiting for a keep-or-delete answer
	Request     *requests.Request  `json:"request,omitempty"` // latest that isn't cancelled or denied

	favRef, favCover string // the starred copy and its edition's cover
}

// Version is one copy of a book in the library (a narration).
type Version struct {
	Folder   string `json:"folder,omitempty"`
	Narrator string `json:"narrator,omitempty"` // who reads it (matched by length when possible)
	Label    string `json:"label,omitempty"`    // what the files say, when that differs
	ASIN     string `json:"asin,omitempty"`     // the matched Audible edition
	Seconds  int    `json:"seconds,omitempty"`
	Match    string `json:"match,omitempty"`    // verified | mislabelled | ambiguous | unmatched | noeditions | ""
	Favorite bool   `json:"favorite,omitempty"` // starred: the book shows its cover
	Edition  string `json:"edition,omitempty"`  // "Full Cast", "Dramatized", "Abridged"; "" for a plain narration
	Item     int64  `json:"item,omitempty"`     // the copy, for its own cover: /api/books/{id}/cover?item=
}

// libraryBooks lists every book that's in the library or has a request.
func (s *Server) libraryBooks(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	const have = "EXISTS (SELECT 1 FROM library_items li WHERE li.book_id = b.id AND li.audio_files > 0)"
	rows, err := s.DB.Query(ctx, `SELECT b.id, b.title, b.author, b.series, b.series_seq, b.asin, b.cover_url, b.duration_sec, b.created_at, b.favorite_ref, b.favorite_cover,
		CASE WHEN `+have+` THEN 1 ELSE 0 END,
		COALESCE((SELECT min(li.ref) FROM library_items li WHERE li.book_id = b.id AND li.source = 'disk' AND li.audio_files > 0), '')
		FROM books b
		WHERE `+have+` OR EXISTS (SELECT 1 FROM requests r WHERE r.book_id = b.id AND r.status NOT IN (?, ?))
		ORDER BY lower(b.title)`, requests.Cancelled, requests.Denied)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	defer rows.Close()
	out := []LibraryBook{}
	for rows.Next() {
		var b LibraryBook
		var in int
		if err := rows.Scan(&b.ID, &b.Title, &b.Author, &b.Series, &b.SeriesSeq, &b.ASIN, &b.CoverURL, &b.DurationSec, &b.AddedAt, &b.favRef, &b.favCover, &in, &b.Folder); err != nil {
			writeErr(w, http.StatusInternalServerError, "database error")
			return
		}
		b.InLibrary = in == 1
		if b.CoverURL == "" && b.Folder != "" {
			b.CoverURL = "/api/books/" + strconv.FormatInt(b.ID, 10) + "/cover"
		}
		out = append(out, b)
	}
	if err := rows.Err(); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}

	admin := me(r).Admin()
	idx := map[int64]int{}
	for i := range out {
		idx[out[i].ID] = i
		out[i].Versions, out[i].Requests = []Version{}, []requests.Request{}
	}
	reqs, err := s.Requests.List(ctx, 0, 10000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	latest := map[int64]*requests.Request{}
	for i := range reqs { // newest first
		q := &reqs[i]
		if q.Status == requests.Cancelled || q.Status == requests.Denied {
			continue
		}
		if i, ok := idx[q.BookID]; ok && requests.IsActive(q.Status) {
			c := *q
			if !admin {
				c.Username, c.Detail, c.Download = "", "", nil
			}
			out[i].Requests = append(out[i].Requests, c)
		}
		if latest[q.BookID] == nil {
			latest[q.BookID] = q
		}
	}
	vrows, err := s.DB.Query(ctx, `SELECT book_id, id, ref, title, narrator, asin, CASE WHEN audio_sec > 0 THEN audio_sec ELSE duration_sec END,
		edition_asin, edition_narrator, edition_match
		FROM library_items WHERE source = 'disk' AND audio_files > 0 AND book_id IS NOT NULL ORDER BY ref`)
	if err == nil {
		for vrows.Next() {
			var id int64
			var v Version
			var edASIN, edNarr, title string
			if vrows.Scan(&id, &v.Item, &v.Folder, &title, &v.Narrator, &v.ASIN, &v.Seconds, &edASIN, &edNarr, &v.Match) != nil {
				continue
			}
			v.Edition = work.EditionLabel(work.CopyEdition(title, v.Folder))
			if (v.Match == library.MatchVerified || v.Match == library.MatchMislabelled) && edNarr != "" {
				if !strings.EqualFold(edNarr, v.Narrator) {
					v.Label = v.Narrator
				}
				v.Narrator, v.ASIN = edNarr, edASIN
			}
			i, ok := idx[id]
			if !ok {
				continue
			}
			v.Favorite = out[i].favRef != "" && v.Folder == out[i].favRef
			if !admin {
				v.Folder, v.Label, v.Match = "", "", "" // admins only: where it lives and how it was matched
			}
			if v.Favorite { // first in the list
				out[i].Versions = append([]Version{v}, out[i].Versions...)
			} else {
				out[i].Versions = append(out[i].Versions, v)
			}
		}
		vrows.Close()
	}
	for i := range out {
		out[i].Decisions = []library.Decision{}
		// The starred copy's cover, while that copy is still there: its
		// edition's Audible cover, or else the image in its folder.
		if vs := out[i].Versions; len(vs) > 0 && vs[0].Favorite {
			if out[i].favCover != "" {
				out[i].CoverURL = out[i].favCover
			} else {
				out[i].CoverURL = "/api/books/" + strconv.FormatInt(out[i].ID, 10) + "/cover?v=" + strconv.Itoa(len(out[i].favRef))
			}
		}
	}
	if admin {
		if ds, err := library.OpenDecisions(ctx, s.DB); err == nil {
			for _, d := range ds {
				if i, ok := idx[d.BookID]; ok {
					out[i].Decisions = append(out[i].Decisions, d)
				}
			}
		}
	}
	for i := range out {
		out[i].Request = latest[out[i].ID]
		if !admin {
			out[i].Folder = ""
			if q := out[i].Request; q != nil {
				c := *q
				c.Username, c.Detail, c.Download = "", "", nil
				out[i].Request = &c
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": out})
}

// favoriteCovers swaps in the starred copy's cover for books that still
// have it in the library: its edition's Audible cover, or its folder's image.
func (s *Server) favoriteCovers(ctx context.Context, rs []SearchResult) error {
	for i := range rs {
		if rs[i].BookID == 0 || (rs[i].Status != "available" && rs[i].Status != "other-version") {
			continue
		}
		var cover, ref string
		err := s.DB.QueryRow(ctx, `SELECT b.favorite_cover, b.favorite_ref FROM books b
			WHERE b.id = ? AND b.favorite_ref <> '' AND EXISTS (SELECT 1 FROM library_items li
				WHERE li.book_id = b.id AND li.ref = b.favorite_ref AND li.source = 'disk' AND li.audio_files > 0)`, rs[i].BookID).Scan(&cover, &ref)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if cover != "" {
			rs[i].CoverURL = cover
		} else {
			rs[i].CoverURL = "/api/books/" + strconv.FormatInt(rs[i].BookID, 10) + "/cover?v=" + strconv.Itoa(len(ref))
		}
	}
	return nil
}

// bookCover serves the cover image from a book's library folder, for books
// that have no Audible cover.
func (s *Server) bookCover(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var ref string
	var err error
	if item, _ := strconv.ParseInt(r.URL.Query().Get("item"), 10, 64); item > 0 {
		// One copy's own cover (a version in the library panel)
		err = s.DB.QueryRow(r.Context(), "SELECT ref FROM library_items WHERE id = ? AND book_id = ? AND source = 'disk'", item, id).Scan(&ref)
	} else {
		// The starred copy's folder if it's still there, else the first.
		err = s.DB.QueryRow(r.Context(), `SELECT COALESCE(
		(SELECT li.ref FROM library_items li JOIN books b ON b.id = li.book_id
			WHERE li.book_id = ? AND li.ref = b.favorite_ref AND li.source = 'disk' AND li.audio_files > 0),
		(SELECT min(ref) FROM library_items WHERE book_id = ? AND source = 'disk' AND audio_files > 0), '')`, id, id).Scan(&ref)
	}
	if err != nil || ref == "" {
		http.NotFound(w, r)
		return
	}
	root := filepath.Clean(s.Prefs.Get().MediaDir)
	dir := filepath.Clean(filepath.Join(root, ref))
	if !strings.HasPrefix(dir, root+string(filepath.Separator)) {
		http.NotFound(w, r)
		return
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// cover.* first, then any image.
	pick := ""
	for _, e := range ents {
		name := strings.ToLower(e.Name())
		if e.IsDir() || !files.IsImage(name) {
			continue
		}
		if strings.HasPrefix(name, "cover.") || strings.HasPrefix(name, "folder.") {
			pick = e.Name()
			break
		}
		if pick == "" {
			pick = e.Name()
		}
	}
	if pick == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeFile(w, r, filepath.Join(dir, pick))
}

// deleteFolder moves a book folder (one version) to the trash.
func (s *Server) deleteFolder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder string `json:"folder"`
	}
	if httpx.ReadJSON(r, 4096, &body) != nil || body.Folder == "" {
		writeErr(w, http.StatusBadRequest, "which folder?")
		return
	}
	err := s.Cleanup.TrashFolder(r.Context(), body.Folder)
	if errors.Is(err, cleanup.ErrBusy) {
		writeErr(w, http.StatusConflict, "A clean-up is running. Try again when it's done.")
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.Log.Info("deleted", "folder", body.Folder, "by", me(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// fixMatch makes a library copy a chosen Audible edition (wrong book or
// wrong version).
func (s *Server) fixMatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder string `json:"folder"`
		ASIN   string `json:"asin"`
	}
	if httpx.ReadJSON(r, 4096, &body) != nil || body.Folder == "" || body.ASIN == "" {
		writeErr(w, http.StatusBadRequest, "which folder and which edition?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := s.Audible.Product(ctx, body.ASIN)
	if errors.Is(err, audible.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "Audible doesn't know "+body.ASIN)
		return
	}
	if err != nil {
		audibleFail(w, err)
		return
	}
	if err := s.Cleanup.Relabel(ctx, body.Folder, p); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// A starred copy now shows its new edition's cover.
	s.DB.Exec(ctx, "UPDATE books SET favorite_cover = ? WHERE favorite_ref = ?", p.CoverURL, body.Folder)
	s.Log.Info("fix match", "folder", body.Folder, "asin", p.ASIN, "by", me(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "title": p.Title})
}

// decide answers a keep-or-delete question about a copy.
func (s *Server) decide(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ID   int64 `json:"id"`
		Keep bool  `json:"keep"`
	}
	if httpx.ReadJSON(r, 1024, &body) != nil || body.ID == 0 {
		writeErr(w, http.StatusBadRequest, "which question?")
		return
	}
	ctx := r.Context()
	d, err := library.GetDecision(ctx, s.DB, body.ID)
	if err != nil {
		writeErr(w, http.StatusNotFound, "already answered")
		return
	}
	if !body.Keep {
		if err := s.Cleanup.TrashFolder(ctx, d.Folder); err != nil && !strings.Contains(err.Error(), "isn't a book folder") {
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
	}
	if err := library.ResolveDecision(ctx, s.DB, d.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.Log.Info("decision", "folder", d.Folder, "keep", body.Keep, "by", me(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// rightVersion starts a search for the edition a flagged copy should be (a
// new version beside it) and asks whether to keep the copy.
func (s *Server) rightVersion(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder string `json:"folder"`
	}
	if httpx.ReadJSON(r, 4096, &body) != nil || body.Folder == "" {
		writeErr(w, http.StatusBadRequest, "which folder?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var bookID int64
	var asin, bookASIN string
	if err := s.DB.QueryRow(ctx, `SELECT li.book_id, li.asin, b.asin FROM library_items li JOIN books b ON b.id = li.book_id
		WHERE li.source = 'disk' AND li.ref = ?`, body.Folder).Scan(&bookID, &asin, &bookASIN); err != nil {
		writeErr(w, http.StatusNotFound, "that folder isn't in the library")
		return
	}
	if asin == "" {
		asin = bookASIN
	}
	if asin == "" {
		writeErr(w, http.StatusBadRequest, "Llibro doesn't know which edition this should be. Use Fix Match first.")
		return
	}
	p, err := s.Audible.Product(ctx, asin)
	if err != nil {
		audibleFail(w, err)
		return
	}
	req, err := s.Requests.CreateWith(ctx, p, me(r).ID, requests.CreateOpts{Approved: true, AddVersion: true})
	if err != nil && !errors.Is(err, requests.ErrRequested) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	reason := fmt.Sprintf("This copy doesn't match %s (%s). Llibro is getting that edition. Keep this one as well?", p.Title, runtimeText(p.RuntimeMin))
	if err := library.AddDecision(ctx, s.DB, bookID, req.ID, body.Folder, library.DecisionLength, reason); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.Worker.Kick()
	writeJSON(w, http.StatusOK, req)
}

// freshCopy gets a new copy of the edition a damaged copy is. When it's
// the book's only copy, the request replaces it (the damaged one goes to
// the trash once the new one is in); beside other versions, the new copy
// comes in on its own and the book then asks about the damaged one, so the
// good versions are never touched.
func (s *Server) freshCopy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder string `json:"folder"`
	}
	if httpx.ReadJSON(r, 4096, &body) != nil || body.Folder == "" {
		writeErr(w, http.StatusBadRequest, "which folder?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	var bookID int64
	var asin, editionASIN, bookASIN string
	var damage, copies int
	if err := s.DB.QueryRow(ctx, `SELECT li.book_id, li.asin, li.edition_asin, b.asin, li.audio_damage,
		(SELECT count(*) FROM library_items o WHERE o.book_id = li.book_id AND o.source = 'disk' AND o.audio_files > 0)
		FROM library_items li JOIN books b ON b.id = li.book_id
		WHERE li.source = 'disk' AND li.ref = ?`, body.Folder).Scan(&bookID, &asin, &editionASIN, &bookASIN, &damage, &copies); err != nil {
		writeErr(w, http.StatusNotFound, "that folder isn't in the library")
		return
	}
	// The edition the audio is (when its length matched one), else its label.
	for _, a := range []string{editionASIN, asin, bookASIN} {
		if a != "" {
			asin = a
			break
		}
	}
	if asin == "" {
		writeErr(w, http.StatusBadRequest, "Llibro doesn't know which edition this is. Use Fix Match first.")
		return
	}
	p, err := s.Audible.Product(ctx, asin)
	if err != nil {
		audibleFail(w, err)
		return
	}
	only := copies <= 1
	req, err := s.Requests.CreateWith(ctx, p, me(r).ID, requests.CreateOpts{Approved: true, Replace: only, AddVersion: !only})
	if err != nil && !errors.Is(err, requests.ErrRequested) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !only {
		where := ""
		if damage > 0 {
			where = " (by " + clock(damage) + ")"
		}
		reason := fmt.Sprintf("This copy's audio is damaged%s, and Llibro is getting a fresh one. Keep the damaged copy as well?", where)
		if err := library.AddDecision(ctx, s.DB, bookID, req.ID, body.Folder, library.DecisionLength, reason); err != nil {
			writeErr(w, http.StatusInternalServerError, "database error")
			return
		}
	}
	s.Log.Info("fresh copy", "folder", body.Folder, "asin", asin, "replace", only, "by", me(r).Username)
	s.Worker.Kick()
	writeJSON(w, http.StatusOK, req)
}

func clock(sec int) string { return fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60) }

func runtimeText(min int) string { return fmt.Sprintf("%dh %02dm", min/60, min%60) }

// authorImages returns author photos by author key (lowercased name).
func (s *Server) authorImages(w http.ResponseWriter, r *http.Request) {
	m, err := library.AuthorImages(r.Context(), s.DB)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"images": m})
}

// setFavorite stars a copy of a book (or, with favorite false, unstars
// it): the book then shows that copy's cover.
func (s *Server) setFavorite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folder   string `json:"folder"`
		Favorite bool   `json:"favorite"`
	}
	if httpx.ReadJSON(r, 4096, &body) != nil || body.Folder == "" {
		writeErr(w, http.StatusBadRequest, "which copy?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var bookID int64
	var asin, edASIN, match, edRegion string
	err := s.DB.QueryRow(ctx, `SELECT book_id, asin, edition_asin, edition_match, edition_region FROM library_items
		WHERE source = 'disk' AND ref = ? AND audio_files > 0 AND book_id IS NOT NULL`, body.Folder).Scan(&bookID, &asin, &edASIN, &match, &edRegion)
	if err != nil {
		writeErr(w, http.StatusNotFound, "That copy isn't in the library any more.")
		return
	}
	if !body.Favorite {
		if _, err := s.DB.Exec(ctx, "UPDATE books SET favorite_ref = '', favorite_cover = '' WHERE id = ? AND favorite_ref = ?", bookID, body.Folder); err != nil {
			writeErr(w, http.StatusInternalServerError, "database error")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	// (An edition from another store isn't in this one: keep the label's.)
	if (match == library.MatchVerified || match == library.MatchMislabelled) && edASIN != "" && edRegion == "" {
		asin = edASIN
	}
	// The edition's Audible cover; without one, the folder's own image.
	cover := ""
	if asin != "" {
		if p, err := s.Audible.Product(ctx, asin); err == nil {
			cover = p.CoverURL
		}
	}
	if _, err := s.DB.Exec(ctx, "UPDATE books SET favorite_ref = ?, favorite_cover = ? WHERE id = ?", body.Folder, cover, bookID); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.Log.Info("favorite", "folder", body.Folder, "by", me(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// audibleSummary is an edition's description from Audible, for the book
// panel ("what is this book?"). Cached by the Audible client.
func (s *Server) audibleSummary(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	p, err := s.Audible.Product(ctx, r.PathValue("asin"))
	if errors.Is(err, audible.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not on Audible")
		return
	}
	if err != nil {
		audibleFail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": p.Summary, "releaseDate": p.ReleaseDate, "series": p.Series})
}

// seriesBooks lists a series' books in order (by its Audible series ASIN),
// each marked as in the library (any edition), requested, downloading or
// missing. Audible lists some books twice (another narration, a dramatized
// edition): one entry per book, the one you have if any.
func (s *Server) seriesBooks(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	ps, err := s.Audible.SeriesBooks(ctx, r.PathValue("asin"))
	if err != nil && errors.Is(err, audible.ErrUnavailable) {
		if name != "" {
			ps, err = s.Audible.SeriesByName(ctx, name)
		}
	}
	if err != nil {
		audibleFail(w, err)
		return
	}
	all, err := s.annotate(ctx, ps)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	// One entry per book, shown by its best status (in the library >
	// downloading > requested > missing). Audible lists each edition
	// separately (The Silmarillion read by Andy Serkis, and by Martin Shaw),
	// and an edition not in the library has no book id yet, so the same
	// place in the series with the same title (subtitles aside) counts as
	// the same book too.
	seriesASIN := r.PathValue("asin")
	current := r.URL.Query().Get("current") // the book on screen, when there is one
	rank := map[string]int{"available": 5, "other-version": 4, "downloading": 3, "requested": 2, "none": 1}
	out := []SearchResult{}
	at := map[string]int{} // a key of the book → its entry in out
	for _, b := range all {
		seq := ""
		for _, x := range b.Series {
			if strings.EqualFold(x.ASIN, seriesASIN) || (seq == "" && name != "" && strings.EqualFold(x.Name, name)) {
				seq = x.Sequence
			}
		}
		b.Extra = isBoxSet(b.Title, seq) || b.ReleaseDate > time.Now().Format(time.DateOnly)
		// "The Lost World: A Novel" (abridged) and "The Lost World".
		core, _ := work.TitleKey(b.Title, "")
		keys := []string{seq + "|" + core}
		if b.BookID != 0 {
			keys = append(keys, "id:"+strconv.FormatInt(b.BookID, 10))
		}
		i := -1
		for _, k := range keys {
			if j, ok := at[k]; ok {
				i = j
				break
			}
		}
		if i < 0 {
			i = len(out)
			out = append(out, b)
		} else if !strings.EqualFold(out[i].ASIN, current) && (strings.EqualFold(b.ASIN, current) || rank[b.Status] > rank[out[i].Status]) {
			// The edition on screen keeps its place (it's the one marked);
			// otherwise the best status shows.
			out[i] = b
		}
		for _, k := range keys {
			at[k] = i
		}
	}
	// Books in the library show the starred version's cover, as elsewhere.
	if err := s.favoriteCovers(ctx, out); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"books": out})
}

var reBoxSet = regexp.MustCompile(`(?i)\bbox(ed)? ?set\b|\bomnibus\b|\bbooks? \d+ ?(-|–|to|&|and) ?\d+\b`)

// isBoxSet: several of a series' books sold as one ("1-3" is its place in
// the series, or its title says so).
func isBoxSet(title, seq string) bool {
	return strings.ContainsAny(seq, "-–,&") || reBoxSet.MatchString(title)
}

// lookupProduct reads one edition. When this region's Audible store is down
// and the ASIN isn't in a store that is up, title and author (from the book
// already on screen) find the same edition there. The caller's ASIN is kept,
// so the request stays tied to the book they clicked.
func (s *Server) lookupProduct(ctx context.Context, asin, title string, authors, narrators []string) (audible.Product, error) {
	p, err := s.Audible.Product(ctx, asin)
	if err == nil || !errors.Is(err, audible.ErrUnavailable) {
		return p, err
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return p, err
	}
	s.Log.Warn("audible catalog unavailable, matching by title", "asin", asin, "title", title, "err", err)
	m, merr := s.Audible.Match(ctx, title, authors, narrators)
	if merr != nil {
		return p, err
	}
	m.ASIN = strings.ToUpper(strings.TrimSpace(asin))
	return m, nil
}

// audibleFail answers a catalog error and logs the part Audible actually said.
func audibleFail(w http.ResponseWriter, err error) {
	slog.Warn("audible", "err", err)
	if errors.Is(err, audible.ErrUnavailable) {
		writeErr(w, http.StatusBadGateway, "Audible is unavailable right now")
		return
	}
	writeErr(w, http.StatusBadGateway, "Audible lookup failed")
}
