package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/requests"
)

// indexerView is a config as the browser sees it: never the API key itself.
type indexerView struct {
	indexer.Config
	HasKey bool `json:"hasKey"`
}

func view(c indexer.Config) indexerView {
	v := indexerView{Config: c, HasKey: c.APIKey != ""}
	v.APIKey = ""
	return v
}

func (s *Server) listIndexers(w http.ResponseWriter, r *http.Request) {
	cs, err := s.Indexers.List(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	out := make([]indexerView, len(cs))
	for i, c := range cs {
		out[i] = view(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"indexers": out})
}

func readConfig(r *http.Request) (indexer.Config, error) {
	var c indexer.Config
	err := httpx.ReadJSON(r, 64<<10, &c)
	return c, err
}

func (s *Server) saveIndexer(w http.ResponseWriter, r *http.Request) {
	c, err := readConfig(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	c.ID = 0
	if id := r.PathValue("id"); id != "" {
		if c.ID, err = strconv.ParseInt(id, 10, 64); err != nil {
			writeErr(w, http.StatusNotFound, "no such indexer")
			return
		}
	}
	saved, err := s.Indexers.Save(r.Context(), c)
	switch {
	case errors.Is(err, indexer.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no such indexer")
	case err != nil:
		writeErr(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, view(saved))
	}
}

func (s *Server) deleteIndexer(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Indexers.Delete(r.Context(), id); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// testIndexer runs a sample search with the given settings (an existing
// indexer's stored key is used when none is typed).
func (s *Server) testIndexer(w http.ResponseWriter, r *http.Request) {
	c, err := readConfig(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if c, err = s.Indexers.WithStoredSecrets(r.Context(), c); err != nil {
		writeErr(w, http.StatusNotFound, "no such indexer")
		return
	}
	if err := indexer.Validate(&c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	rs, err := indexer.Search(ctx, c, "the hobbit tolkien")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": len(rs)})
}

// targetFor turns an Audible product into what releases must match.
func targetFor(p audible.Product) indexer.Target {
	return indexer.Target{Title: p.Title, Subtitle: p.Subtitle, Authors: p.Authors, Series: audible.WorkSeries(p.Series),
		RuntimeMin: p.RuntimeMin, Language: p.Language, Abridged: p.Abridged, Narrators: p.Narrators}
}

// releases searches indexers for one Audible book (manual search).
func (s *Server) releases(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
	defer cancel()
	q := r.URL.Query()
	p, err := s.lookupProduct(ctx, r.PathValue("asin"), q.Get("title"), q["author"], q["readBy"])
	if errors.Is(err, audible.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found on Audible")
		return
	}
	if err != nil {
		audibleFail(w, err)
		return
	}
	t := targetFor(p)
	// ?narrator=1: only releases read by this edition's narrator (a version
	// of a book you have).
	t.NeedNarrator = r.URL.Query().Get("narrator") == "1"
	if t.NeedNarrator {
		if id, ok, err := s.Books.Lookup(ctx, p.Record()); err == nil && ok {
			t.Have = s.Requests.Held(ctx, id)
		}
	}
	res, err := s.Indexers.Find(ctx, t)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if id, ok, err := s.Books.Lookup(ctx, p.Record()); err == nil && ok {
		requests.MarkImported(res.Verdicts, s.Requests.Imported(ctx, id))
	}
	if res.Verdicts == nil {
		res.Verdicts = []indexer.Verdict{}
	}
	s.Worker.RememberSearch(p.ASIN, res)
	writeJSON(w, http.StatusOK, res)
}
