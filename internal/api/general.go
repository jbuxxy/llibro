package api

import (
	"context"
	"net/http"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/prefs"
)

// EnvInfo is what's set in the container (compose) and can't change while
// llibro runs. Shown read-only in Settings; secrets are never included.
type EnvInfo struct {
	Port         int    `json:"port"`
	ConfigDir    string `json:"configDir"`
	Database     string `json:"database"` // "SQLite (/config/llibro.db)" or "Postgres (host/db)"
	PUID         int    `json:"puid"`
	PGID         int    `json:"pgid"`
	PlexServerID string `json:"plexServerId"` // set = sign-in locked to that server
	SecretKeyEnv bool   `json:"secretKeyEnv"` // encryption key from LLIBRO_SECRET_KEY
}

// generalView is every runtime setting, never the ABS key itself.
type generalView struct {
	prefs.Prefs
	HasABSKey bool     `json:"hasAbsKey"`
	Regions   []string `json:"regions"`
	LogLevels []string `json:"logLevels"`
	Env       EnvInfo  `json:"env"`
}

func (s *Server) generalView() generalView {
	p := s.Prefs.Get()
	regions := make([]string, 0, len(audible.Regions))
	for _, r := range []string{"us", "uk", "ca", "au", "in", "de", "fr", "it", "es", "jp"} {
		if _, ok := audible.Regions[r]; ok {
			regions = append(regions, r)
		}
	}
	has := p.ABSAPIKey != ""
	p.ABSAPIKey = ""
	return generalView{Prefs: p, HasABSKey: has, Regions: regions, LogLevels: prefs.LogLevels, Env: s.Env}
}

func (s *Server) getGeneral(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.generalView())
}

func (s *Server) putGeneral(w http.ResponseWriter, r *http.Request) {
	var body struct {
		prefs.Prefs
		ClearABSKey bool `json:"clearAbsKey"`
	}
	if httpx.ReadJSON(r, 16<<10, &body) != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if _, err := s.Prefs.Save(r.Context(), body.Prefs, body.ClearABSKey); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.generalView())
}

// testABS checks an Audiobookshelf address and key (a blank key uses the
// saved one) without saving anything.
func (s *Server) testABS(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL    string `json:"absUrl"`
		APIKey string `json:"absApiKey"`
	}
	if httpx.ReadJSON(r, 16<<10, &body) != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if body.APIKey == "" {
		body.APIKey = s.Prefs.Get().ABSAPIKey
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	libs, err := abs.New(body.URL, body.APIKey).BookLibraries(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "libraries": len(libs)})
}
