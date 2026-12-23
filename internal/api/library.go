package api

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/requests"
)

// SearchResult is an Audible product plus where it stands in this library.
type SearchResult struct {
	audible.Product
	BookID    int64  `json:"bookId,omitempty"`
	Status    string `json:"status"`              // "available" | "other-version" | "requested" | "downloading" | "none"
	RequestID int64  `json:"requestId,omitempty"` // the active request for this edition, if any
	Extra     bool   `json:"extra,omitempty"`     // in a series: a box set or not out yet, so Request All Missing skips it
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit == 0 {
		limit = 24
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	ps, err := s.Audible.Find(ctx, q, limit)
	if err != nil {
		s.Log.Warn("audible search failed", "err", err)
		writeErr(w, http.StatusBadGateway, "Audible search failed, try again in a moment")
		return
	}
	out, err := s.annotate(ctx, ps)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

// annotate marks each product with its book and whether the library has it.
// Lookups never create books: searching must not change the database.
func (s *Server) annotate(ctx context.Context, ps []audible.Product) ([]SearchResult, error) {
	recs := make([]books.Record, len(ps))
	for i, p := range ps {
		recs[i] = p.Record()
	}
	ids, err := s.Books.LookupMany(ctx, recs)
	if err != nil {
		return nil, err
	}
	copies, err := library.CopiesOf(ctx, s.DB, ids)
	if err != nil {
		return nil, err
	}
	reqs, err := s.Requests.ActiveByEdition(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]SearchResult, len(ps))
	for i, p := range ps {
		out[i] = SearchResult{Product: p, BookID: ids[i], Status: "none"}
		mine := copies[ids[i]]
		this := slices.ContainsFunc(mine, func(c library.CopyID) bool { return c.Is(p.ASIN, p.Narrators) })
		er := reqs[ids[i]][strings.ToUpper(p.ASIN)]
		st := er.Status
		out[i].RequestID = er.ID
		switch {
		case this:
			out[i].Status = "available" // this edition / narration
		case st == requests.Downloading || st == requests.Downloaded || st == requests.Processing:
			out[i].Status = "downloading"
		case st != "":
			out[i].Status = "requested"
		case len(mine) > 0:
			out[i].Status = "other-version" // you have the book, read by someone else
		}
	}
	return out, nil
}

func (s *Server) libraryStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Library.Status())
}

func (s *Server) libraryScan(w http.ResponseWriter, r *http.Request) {
	s.Library.Trigger()
	writeJSON(w, http.StatusAccepted, map[string]any{"queued": true})
}

func (s *Server) libraryProblems(w http.ResponseWriter, r *http.Request) {
	p, err := library.FindProblems(r.Context(), s.DB)
	if err != nil {
		s.Log.Warn("library problems", "err", err)
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, p)
}
