// Package api serves llibro's JSON API and the embedded web app.
package api

import (
	"context"
	"html"
	"io"
	"io/fs"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/discover"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/auth"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/cleanup"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/notify"
	"github.com/jbuxxy/llibro/internal/prefs"
	"github.com/jbuxxy/llibro/internal/process"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/store"
)

type Server struct {
	DB        *store.DB
	Books     *books.Store
	Audible   *audible.Client
	Library   *library.Service
	Auth      *auth.Service
	Indexers  *indexer.Store
	Clients   *download.Store
	Requests  *requests.Store
	Worker    *requests.Worker
	Processor *process.Worker
	Cleanup   *cleanup.Service
	Notifier  *notify.Notifier
	Discover  *discover.Service
	Prefs     *prefs.Live
	PublicURL func() string
	Env       EnvInfo // read-only, from the container
	Web       fs.FS   // built web app (index.html at its root)
	Version   string
	Log       *slog.Logger
	started   time.Time
}

func init() {
	// Not in Go's built-in table (or the scratch image's, which has none);
	// browsers want this type before they'll offer "Install app".
	mime.AddExtensionType(".webmanifest", "application/manifest+json")
}

func (s *Server) Handler() http.Handler {
	s.started = time.Now()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.health)
	mux.HandleFunc("GET /api/version", s.version)
	mux.HandleFunc("GET /api/search", s.search)
	mux.HandleFunc("GET /api/discover", s.discoverShelves)
	mux.HandleFunc("GET /api/recommendations", s.recommendations)
	mux.HandleFunc("GET /api/settings/api-key", auth.AdminOnly(s.getAPIKey))
	mux.HandleFunc("POST /api/settings/api-key", auth.AdminOnly(s.regenerateAPIKey))
	mux.HandleFunc("GET /api/library/books", s.libraryBooks)
	mux.HandleFunc("GET /api/library/authors", s.authorImages)
	mux.HandleFunc("GET /api/books/{id}/cover", s.bookCover)
	mux.HandleFunc("GET /api/audible/{asin}/summary", s.audibleSummary)
	mux.HandleFunc("GET /api/series/{asin}", s.seriesBooks)
	mux.HandleFunc("POST /api/library/delete", auth.AdminOnly(s.deleteFolder))
	mux.HandleFunc("POST /api/library/match", auth.AdminOnly(s.fixMatch))
	mux.HandleFunc("POST /api/library/favorite", auth.AdminOnly(s.setFavorite))
	mux.HandleFunc("POST /api/library/decide", auth.AdminOnly(s.decide))
	mux.HandleFunc("POST /api/library/right-version", auth.AdminOnly(s.rightVersion))
	mux.HandleFunc("POST /api/library/fresh-copy", auth.AdminOnly(s.freshCopy))
	mux.HandleFunc("GET /api/library/status", auth.AdminOnly(s.libraryStatus))
	mux.HandleFunc("POST /api/library/scan", auth.AdminOnly(s.libraryScan))
	mux.HandleFunc("GET /api/library/problems", auth.AdminOnly(s.libraryProblems))
	mux.HandleFunc("GET /api/indexers", auth.AdminOnly(s.listIndexers))
	mux.HandleFunc("POST /api/indexers", auth.AdminOnly(s.saveIndexer))
	mux.HandleFunc("PUT /api/indexers/{id}", auth.AdminOnly(s.saveIndexer))
	mux.HandleFunc("DELETE /api/indexers/{id}", auth.AdminOnly(s.deleteIndexer))
	mux.HandleFunc("POST /api/indexers/test", auth.AdminOnly(s.testIndexer))
	mux.HandleFunc("GET /api/releases/{asin}", auth.AdminOnly(s.releases))
	mux.HandleFunc("GET /api/requests", s.listRequests)
	mux.HandleFunc("GET /api/requests/quota", s.myQuota)
	mux.HandleFunc("GET /api/settings/limits", auth.AdminOnly(s.getLimits))
	mux.HandleFunc("PUT /api/settings/limits", auth.AdminOnly(s.putLimits))
	mux.HandleFunc("POST /api/requests", s.createRequest)
	mux.HandleFunc("POST /api/requests/search", auth.AdminOnly(s.searchRequests))
	mux.HandleFunc("POST /api/requests/{id}/{action}", s.requestAction)
	mux.HandleFunc("GET /api/requests/{id}/releases", auth.AdminOnly(s.requestReleases))
	mux.HandleFunc("POST /api/requests/{id}/grab", auth.AdminOnly(s.grabRelease))
	mux.HandleFunc("GET /api/clients", auth.AdminOnly(s.listClients))
	mux.HandleFunc("POST /api/clients", auth.AdminOnly(s.saveClient))
	mux.HandleFunc("PUT /api/clients/{id}", auth.AdminOnly(s.saveClient))
	mux.HandleFunc("DELETE /api/clients/{id}", auth.AdminOnly(s.deleteClient))
	mux.HandleFunc("POST /api/clients/test", auth.AdminOnly(s.testClient))
	mux.HandleFunc("GET /api/cleanup", auth.AdminOnly(s.cleanupPlan))
	mux.HandleFunc("GET /api/cleanup/status", auth.AdminOnly(s.cleanupStatus))
	mux.HandleFunc("POST /api/cleanup/apply", auth.AdminOnly(s.cleanupApply))
	mux.HandleFunc("POST /api/cleanup/ignore", auth.AdminOnly(s.cleanupIgnore))
	mux.HandleFunc("GET /api/cleanup/trash", auth.AdminOnly(s.cleanupTrash))
	mux.HandleFunc("POST /api/cleanup/trash/empty", auth.AdminOnly(s.cleanupEmptyTrash))
	mux.HandleFunc("GET /api/library/rename", auth.AdminOnly(s.renamePreview))
	mux.HandleFunc("POST /api/library/rename", auth.AdminOnly(s.renameApply))
	mux.HandleFunc("GET /api/library/series-missing", auth.AdminOnly(s.seriesMissing))
	mux.HandleFunc("POST /api/library/series-match", auth.AdminOnly(s.seriesMatch))
	mux.HandleFunc("POST /api/cleanup/accept-length", auth.AdminOnly(s.cleanupAcceptLength))
	mux.HandleFunc("POST /api/cleanup/trash/{batch}/restore", auth.AdminOnly(s.cleanupRestore))
	mux.HandleFunc("GET /api/settings/general", auth.AdminOnly(s.getGeneral))
	mux.HandleFunc("PUT /api/settings/general", auth.AdminOnly(s.putGeneral))
	mux.HandleFunc("POST /api/settings/general/test-abs", auth.AdminOnly(s.testABS))
	mux.HandleFunc("GET /api/settings/notifications", auth.AdminOnly(s.getNotifications))
	mux.HandleFunc("PUT /api/settings/notifications", auth.AdminOnly(s.putNotifications))
	mux.HandleFunc("POST /api/settings/notifications/test", auth.AdminOnly(s.testNotifications))
	s.Auth.Register(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "no such endpoint")
	})
	mux.Handle("/", s.spa())
	return s.logRequests(s.Auth.Guard(mux))
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if err := s.DB.PingContext(ctx); err != nil {
		writeErr(w, http.StatusServiceUnavailable, "database unreachable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) version(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version":  s.Version,
		"database": s.DB.Dialect,
		"uptime":   int(time.Since(s.started).Seconds()),
	})
}

// spa serves the built web app; unknown paths get index.html so client-side
// routes work on reload. Hashed assets are cached for a year.
func (s *Server) spa() http.Handler {
	files := http.FileServerFS(s.Web)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(s.Web, p); err != nil {
			r = r.Clone(r.Context())
			r.URL.Path = "/"
			p = "index.html"
		}
		if p == "index.html" {
			s.serveIndex(w, r)
			return
		}
		switch {
		case strings.HasPrefix(p, "assets/"):
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		default:
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// serveIndex sends the app shell with absolute link-preview URLs: iMessage
// and other unfurlers need og:image and og:url as full addresses.
func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request) {
	page, err := fs.ReadFile(s.Web, "index.html")
	if err != nil {
		http.Error(w, "missing web app", http.StatusInternalServerError)
		return
	}
	origin := s.origin(r)
	esc := html.EscapeString(origin)
	out := strings.Replace(string(page), `content="/og-image.png"`, `content="`+esc+`/og-image.png"`, 1)
	out = strings.Replace(out, "</head>", `<meta property="og:url" content="`+esc+`/" />`+"\n  </head>", 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	io.WriteString(w, out)
}

// origin is where people reach llibro: the App URL setting, else this
// request's own scheme and host.
func (s *Server) origin(r *http.Request) string {
	if s.PublicURL != nil {
		if u := s.PublicURL(); u != "" {
			return u
		}
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// logRequests logs API calls at debug level and failures at warn, so a
// healthy idle instance writes nothing.
func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: 200}
		next.ServeHTTP(rec, r)
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/health" {
			return
		}
		lvl := slog.LevelDebug
		if rec.status >= 500 {
			lvl = slog.LevelWarn
		}
		s.Log.Log(r.Context(), lvl, "http", "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

// Unwrap lets http.ResponseController reach the real writer (to flush a
// streamed response).
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

var (
	writeJSON = httpx.WriteJSON
	writeErr  = httpx.WriteErr
)
