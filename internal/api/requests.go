package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/auth"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/requests"
)

func me(r *http.Request) auth.User {
	u, _ := auth.UserFrom(r.Context())
	return u
}

func (s *Server) listRequests(w http.ResponseWriter, r *http.Request) {
	u := me(r)
	who := u.ID
	if u.Admin() && r.URL.Query().Get("scope") != "mine" {
		who = 0
	}
	rs, err := s.Requests.List(r.Context(), who, 300)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": rs})
}

func (s *Server) createRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ASIN      string   `json:"asin"`
		Replace   bool     `json:"replace"` // admins: get a new copy of a book already in the library
		Version   bool     `json:"version"` // add this edition beside the copy in the library (others: an admin decides how)
		GUID      string   `json:"guid"`    // admins: grab this release (from an interactive search)
		Unblock   bool     `json:"unblock"` // admins: the release was blocklisted; allow it again
		Title     string   `json:"title"`
		Note      string   `json:"note"` // why this book or version, for the admin
		BookTitle string   `json:"bookTitle"`
		Authors   []string `json:"authors"`
		Narrators []string `json:"narrators"`
	}
	if httpx.ReadJSON(r, 8192, &body) != nil || body.ASIN == "" {
		writeErr(w, http.StatusBadRequest, "which book?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := s.lookupProduct(ctx, body.ASIN, body.BookTitle, body.Authors, body.Narrators)
	if errors.Is(err, audible.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found on Audible")
		return
	}
	if err != nil {
		audibleFail(w, err)
		return
	}
	u := me(r)
	if body.Replace && body.Version {
		writeErr(w, http.StatusBadRequest, "replace or add a version, not both")
		return
	}
	if (body.Replace || body.GUID != "") && !u.Admin() {
		writeErr(w, http.StatusForbidden, "admins only")
		return
	}
	q, err := s.Requests.QuotaFor(ctx, u.ID, u.Admin())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if q.Full() {
		writeErr(w, http.StatusTooManyRequests, fmt.Sprintf("You've used your %d requests for the last %d days.", q.Limit, q.Days))
		return
	}
	req, err := s.Requests.CreateWith(ctx, p, u.ID, requests.CreateOpts{
		// Another version from a non-admin always waits: the admin decides
		// whether it goes beside the copy or replaces it.
		Approved:   u.Admin() || (!body.Version && (u.AutoApprove || s.Prefs.Get().ApproveAll)),
		Note:       cleanNote(body.Note),
		Replace:    body.Replace,
		AddVersion: body.Version,
		Hold:       body.GUID != "",
	})
	if body.Unblock && body.GUID != "" && (err == nil || errors.Is(err, requests.ErrRequested)) {
		s.Requests.Unblock(ctx, req.BookID, body.GUID, body.Title)
	}
	if body.GUID != "" && (err == nil || errors.Is(err, requests.ErrRequested)) {
		// Interactive search: grab the picked release for the new (or the
		// existing) request.
		if gerr := s.Worker.GrabGUID(ctx, req, body.GUID, body.Title); gerr != nil {
			if err == nil {
				s.Worker.Cancel(ctx, req)
			}
			writeErr(w, http.StatusBadGateway, gerr.Error())
			return
		}
		req, _ = s.Requests.Get(ctx, req.ID)
		s.Log.Info("grabbed by hand", "book", req.Title, "by", u.Username, "replace", body.Replace)
		writeJSON(w, http.StatusCreated, req)
		return
	}
	switch {
	case errors.Is(err, requests.ErrInLibrary):
		writeErr(w, http.StatusConflict, "You already have this book")
		return
	case errors.Is(err, requests.ErrRequested):
		writeJSON(w, http.StatusConflict, map[string]any{"error": "Already requested", "request": req})
	case err != nil:
		s.Log.Warn("create request", "err", err)
		writeErr(w, http.StatusInternalServerError, "couldn't save the request")
	default:
		s.Log.Info("requested", "book", req.Title, "by", u.Username, "status", req.Status)
		s.Worker.Kick()
		writeJSON(w, http.StatusCreated, req)
	}
}

// requestAction handles approve, deny, cancel and retry.
func (s *Server) requestAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	req, err := s.Requests.Get(ctx, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such request")
		return
	}
	u := me(r)
	action := r.PathValue("action")
	own := req.UserID == u.ID
	if !u.Admin() && !(own && action == "cancel" && req.Status == requests.Pending) {
		writeErr(w, http.StatusForbidden, "admins only")
		return
	}
	switch action {
	case "approve":
		if req.Status != requests.Pending {
			writeErr(w, http.StatusConflict, "not waiting for approval")
			return
		}
		// For a book already in the library: add it as a version, or
		// replace the copy.
		var opt struct {
			As string `json:"as"` // version | replace
		}
		httpx.ReadJSON(r, 1024, &opt)
		if (opt.As == "version" || opt.As == "replace") && (req.AddVersion || req.Replace) {
			if err = s.Requests.SetUse(ctx, id, opt.As == "replace"); err != nil {
				break
			}
		}
		err = s.Requests.SetStatus(ctx, id, requests.Searching, "Approved, queued for search")
	case "deny":
		if req.Status != requests.Pending {
			writeErr(w, http.StatusConflict, "not waiting for approval")
			return
		}
		err = s.Requests.SetStatus(ctx, id, requests.Denied, "Denied by "+u.Username)
	case "cancel":
		err = s.Worker.Cancel(ctx, req)
	case "retry":
		if req.Status != requests.Failed && req.Status != requests.Waiting {
			writeErr(w, http.StatusConflict, "only waiting or failed requests can be retried")
			return
		}
		var skipped bool
		skipped, err = s.retryRequest(ctx, req)
		if skipped {
			writeErr(w, http.StatusConflict, "this book has a newer request")
			return
		}
	default:
		writeErr(w, http.StatusNotFound, "unknown action")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.Worker.Kick()
	req, _ = s.Requests.Get(ctx, id)
	writeJSON(w, http.StatusOK, req)
}

// retryRequest queues one waiting or failed request again. A failed request
// whose file already downloaded is processed again instead of searched for.
// skipped means a newer request already holds the book.
func (s *Server) retryRequest(ctx context.Context, req requests.Request) (skipped bool, err error) {
	if req.Status == requests.Failed {
		if other, e := s.Requests.ActiveConflict(ctx, req.BookID, req.ASIN, req.AddVersion); e == nil && other.ID != req.ID {
			return true, nil
		}
	}
	if req.Status == requests.Failed && req.Download != nil && req.Download.Status == download.Completed {
		err = s.Requests.SetStatus(ctx, req.ID, requests.Downloaded, "Trying to add it to the library again")
		if err == nil {
			s.Processor.Kick()
		}
		return false, err
	}
	return false, s.Requests.ResetForSearch(ctx, req.ID)
}

// searchRequests queues every waiting or failed request in the current scope.
// The worker searches them one at a time.
func (s *Server) searchRequests(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	u := me(r)
	who := int64(0)
	if r.URL.Query().Get("scope") == "mine" {
		who = u.ID
	}
	rs, err := s.Requests.List(ctx, who, 1000)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	n := 0
	for _, req := range rs {
		if req.Status != requests.Waiting && req.Status != requests.Failed {
			continue
		}
		skipped, err := s.retryRequest(ctx, req)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if !skipped {
			n++
		}
	}
	if n > 0 {
		s.Worker.Kick()
	}
	s.Log.Info("search all", "by", u.Username, "count", n)
	writeJSON(w, http.StatusOK, map[string]any{"searched": n})
}

func (s *Server) requestReleases(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	req, err := s.Requests.Get(ctx, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such request")
		return
	}
	res, err := s.Worker.Search(ctx, req)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if res.Verdicts == nil {
		res.Verdicts = []indexer.Verdict{}
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) grabRelease(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	req, err := s.Requests.Get(ctx, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no such request")
		return
	}
	var body struct {
		GUID    string `json:"guid"`
		Title   string `json:"title"`
		Unblock bool   `json:"unblock"` // a blocklisted release: allow it again, then grab
	}
	if httpx.ReadJSON(r, 8192, &body) != nil || body.GUID == "" {
		writeErr(w, http.StatusBadRequest, "which release?")
		return
	}
	if body.Unblock {
		if err := s.Requests.Unblock(ctx, req.BookID, body.GUID, body.Title); err != nil {
			writeErr(w, http.StatusInternalServerError, "database error")
			return
		}
		s.Log.Info("unblocked a release", "book", req.Title, "release", body.Title, "by", me(r).Username)
	}
	switch req.Status {
	case requests.Available, requests.Cancelled, requests.Denied, requests.Downloaded, requests.Processing:
		writeErr(w, http.StatusConflict, "this request is "+req.Status)
		return
	}
	if err := s.Worker.GrabGUID(ctx, req, body.GUID, body.Title); err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	req, _ = s.Requests.Get(ctx, id)
	writeJSON(w, http.StatusOK, req)
}

func (s *Server) myQuota(w http.ResponseWriter, r *http.Request) {
	u := me(r)
	q, err := s.Requests.QuotaFor(r.Context(), u.ID, u.Admin())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, q)
}

func (s *Server) getLimits(w http.ResponseWriter, r *http.Request) {
	l, err := s.Requests.LoadLimits(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, l)
}

func (s *Server) putLimits(w http.ResponseWriter, r *http.Request) {
	var l requests.Limits
	if httpx.ReadJSON(r, 4096, &l) != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.Requests.SaveLimits(r.Context(), l); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, l)
}

// cleanNote trims a request note to one tidy paragraph of at most 500
// characters.
func cleanNote(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 500 {
		s = string(r[:500])
	}
	return s
}
