package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jbuxxy/llibro/internal/cleanup"
	"github.com/jbuxxy/llibro/internal/httpx"
)

func (s *Server) cleanupPlan(w http.ResponseWriter, r *http.Request) {
	plan, err := s.Cleanup.Plan(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	if plan == nil {
		plan = []cleanup.Action{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"actions": plan, "status": s.Cleanup.Status(r.Context())})
}

func (s *Server) cleanupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Cleanup.Status(r.Context()))
}

func (s *Server) cleanupApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
	}
	if httpx.ReadJSON(r, 64<<10, &body) != nil || len(body.IDs) == 0 {
		writeErr(w, http.StatusBadRequest, "nothing selected")
		return
	}
	if err := s.Cleanup.Start(body.IDs); errors.Is(err, cleanup.ErrBusy) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, s.Cleanup.Status(r.Context()))
}

// cleanupIgnore hides actions from Cleanup, or brings them back (on: false).
func (s *Server) cleanupIgnore(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs []string `json:"ids"`
		On  bool     `json:"on"`
	}
	if httpx.ReadJSON(r, 64<<10, &body) != nil || len(body.IDs) == 0 {
		writeErr(w, http.StatusBadRequest, "nothing selected")
		return
	}
	if err := s.Cleanup.Ignore(r.Context(), body.IDs, body.On); err != nil {
		writeErr(w, http.StatusInternalServerError, "database error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) cleanupTrash(w http.ResponseWriter, r *http.Request) {
	t, err := s.Cleanup.Trash()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trash": t})
}

func (s *Server) cleanupRestore(w http.ResponseWriter, r *http.Request) {
	restored, skipped, err := s.Cleanup.Restore(r.Context(), r.PathValue("batch"))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": restored, "skipped": skipped})
}

func (s *Server) cleanupEmptyTrash(w http.ResponseWriter, r *http.Request) {
	n, err := s.Cleanup.EmptyTrash(r.Context())
	if errors.Is(err, cleanup.ErrBusy) {
		writeErr(w, http.StatusConflict, "A clean-up is running. Empty the trash when it's done.")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"emptied": n})
}

func (s *Server) cleanupAcceptLength(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref string `json:"ref"`
	}
	if httpx.ReadJSON(r, 4096, &body) != nil || body.Ref == "" {
		writeErr(w, http.StatusBadRequest, "which folder?")
		return
	}
	if err := s.Cleanup.AcceptLength(r.Context(), body.Ref); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// renamePreview lists library folders and files that Preview Rename would
// change.
func (s *Server) renamePreview(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	rs, err := s.Cleanup.PreviewRename(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rs == nil {
		rs = []cleanup.Rename{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"renames": rs})
}

func (s *Server) renameApply(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Folders []string `json:"folders"`
	}
	if httpx.ReadJSON(r, 256<<10, &body) != nil || len(body.Folders) == 0 {
		writeErr(w, http.StatusBadRequest, "which folders?")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()

	// The result streams as one JSON line per book, as each is renamed, then
	// a last {"done":true,…} line, so the page can show progress live. A
	// refusal before anything is renamed is a plain JSON error instead.
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	started := false
	line := func(v any) {
		if !started {
			started = true
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
		}
		enc.Encode(v)
		rc.Flush()
	}
	n, err := s.Cleanup.ApplyRename(ctx, body.Folders, func(rn cleanup.Rename, err error) {
		ev := map[string]any{"folder": rn.Folder, "ok": err == nil}
		if err != nil {
			ev["error"] = err.Error()
		}
		line(ev)
	})
	if !started {
		switch {
		case errors.Is(err, cleanup.ErrBusy):
			writeErr(w, http.StatusConflict, "A clean-up is running. Rename when it's done.")
			return
		case err != nil && n == 0:
			writeErr(w, http.StatusConflict, err.Error())
			return
		}
	}
	end := map[string]any{"done": true, "renamed": n}
	if err != nil {
		end["error"] = err.Error()
	}
	line(end)
}
