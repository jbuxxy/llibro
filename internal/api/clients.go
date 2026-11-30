package api

import (
	"context"
	"net/http"
	"strconv"
	"time"

	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/httpx"
)

// Download clients (admin).

type clientView struct {
	download.Config
	HasPassword bool `json:"hasPassword"`
	HasKey      bool `json:"hasKey"`
}

func cview(c download.Config) clientView {
	v := clientView{Config: c, HasPassword: c.Password != "", HasKey: c.APIKey != ""}
	v.Password, v.APIKey = "", ""
	return v
}

func (s *Server) listClients(w http.ResponseWriter, r *http.Request) {
	cs, err := s.Clients.List(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	out := make([]clientView, len(cs))
	for i, c := range cs {
		out[i] = cview(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": out})
}

func readClient(r *http.Request) (download.Config, error) {
	var c download.Config
	err := httpx.ReadJSON(r, 64<<10, &c)
	return c, err
}

func (s *Server) saveClient(w http.ResponseWriter, r *http.Request) {
	c, err := readClient(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	c.ID = 0
	if id := r.PathValue("id"); id != "" {
		if c.ID, err = strconv.ParseInt(id, 10, 64); err != nil {
			writeErr(w, http.StatusNotFound, "no such client")
			return
		}
	}
	saved, err := s.Clients.Save(r.Context(), c)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, cview(saved))
}

func (s *Server) deleteClient(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.Clients.Delete(r.Context(), id); err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) testClient(w http.ResponseWriter, r *http.Request) {
	c, err := readClient(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if c, err = s.Clients.WithStoredSecrets(r.Context(), c); err != nil {
		writeErr(w, http.StatusNotFound, "no such client")
		return
	}
	if err := download.Validate(&c); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	cl, err := download.New(c)
	if err == nil {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		err = cl.Test(ctx)
	}
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
