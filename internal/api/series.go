package api

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/httpx"
)

// seriesGap is a book Audiobookshelf has with no series.
type seriesGap struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Author string `json:"author"`
}

// seriesMissing lists the Audiobookshelf books with no series, for Match
// Missing Series. Many are standalone books; Quick Match leaves those as they are.
func (s *Server) seriesMissing(w http.ResponseWriter, r *http.Request) {
	c := s.Prefs.ABS()
	if !c.Enabled() {
		writeErr(w, http.StatusConflict, "Connect Audiobookshelf in Settings first.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	libs, err := c.BookLibraries(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	books := []seriesGap{}
	for _, l := range libs {
		items, err := c.Items(ctx, l.ID)
		if err != nil {
			writeErr(w, http.StatusBadGateway, err.Error())
			return
		}
		for _, it := range items {
			m := it.Media.Metadata
			if it.Missing || it.Invalid || strings.TrimSpace(m.SeriesName) != "" {
				continue
			}
			books = append(books, seriesGap{ID: it.ID, Title: m.Title, Author: m.AuthorName})
		}
	}
	slices.SortFunc(books, func(a, b seriesGap) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Author), strings.ToLower(b.Author)), cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)))
	})
	writeJSON(w, http.StatusOK, map[string]any{"books": books})
}

// seriesMatch runs Audiobookshelf's Quick Match on the given books, one at a
// time, streaming one JSON line per book ({"id","ok","series","error"}) and
// then {"done":true,"matched":n}, where matched counts books that now have a series.
func (s *Server) seriesMatch(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if httpx.ReadJSON(r, 256<<10, &body) != nil || len(body.IDs) == 0 {
		writeErr(w, http.StatusBadRequest, "which books?")
		return
	}
	c := s.Prefs.ABS()
	if !c.Enabled() {
		writeErr(w, http.StatusConflict, "Connect Audiobookshelf in Settings first.")
		return
	}
	provider := abs.Provider(s.Prefs.Get().AudibleRegion)
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Minute)
	defer cancel()

	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	line := func(v any) {
		enc.Encode(v)
		rc.Flush()
	}
	matched := 0
	for _, id := range body.IDs {
		if ctx.Err() != nil {
			break
		}
		ev := map[string]any{"id": id}
		series, err := c.QuickMatch(ctx, id, provider)
		if err != nil {
			ev["ok"], ev["error"] = false, err.Error()
		} else {
			ev["ok"] = true
			if len(series) > 0 && series[0].Name != "" {
				label := series[0].Name
				if series[0].Sequence != "" {
					label += " #" + series[0].Sequence
				}
				ev["series"] = label
				matched++
			}
		}
		line(ev)
	}
	line(map[string]any{"done": true, "matched": matched})
}
