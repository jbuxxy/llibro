package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/plex"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/settings"
	"github.com/jbuxxy/llibro/internal/store"
)

type Service struct {
	DB        *store.DB
	Box       *secret.Box
	Plex      *plex.Client
	ABSURL    func() string // current Audiobookshelf address for sign-in; "" = not available
	PublicURL func() string // where people reach llibro; "" = work it out per request
	// ServerID, when set, is the only Plex server llibro may be set up with.
	ServerID string
	Log      *slog.Logger

	mu       sync.Mutex
	pending  map[string]pendingSetup // first-run server choice, by cookie id
	failures map[string][]time.Time  // password sign-in failures, by IP
}

// PlexServer is the server llibro belongs to, chosen at first sign-in.
type PlexServer struct {
	MachineID  string `json:"machineId"`
	Name       string `json:"name"`
	OwnerToken string `json:"ownerToken"` // sealed; used later to ask Plex to scan
}

// Methods are the optional sign-in methods (Plex is always on).
type Methods struct {
	ABS   bool `json:"abs"`
	Local bool `json:"local"`
}

type pendingSetup struct {
	account plex.Account
	servers []plex.Server
	created time.Time
}

const (
	pinCookie   = "llibro_plex_pin"
	setupCookie = "llibro_plex_setup"
	plexPath    = "/api/auth/plex"
)

type ctxKey struct{}

func (s *Service) absURL() string {
	if s.ABSURL == nil {
		return ""
	}
	return s.ABSURL()
}

// UserFrom returns the signed-in user stored by Guard.
func UserFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(ctxKey{}).(User)
	return u, ok
}

// Guard requires a signed-in user for /api/* (except health, version and
// sign-in itself) and blocks cross-site state-changing requests.
func (s *Service) Guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if !strings.HasPrefix(p, "/api/") {
			next.ServeHTTP(w, r)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.sameOrigin(r) {
			httpx.WriteErr(w, http.StatusForbidden, "cross-site request blocked")
			return
		}
		// The recommendations feed checks its own API key (other apps call it).
		if p == "/api/health" || p == "/api/version" || strings.HasPrefix(p, "/api/auth/") || p == "/api/recommendations" {
			if u, ok := s.sessionUser(r); ok {
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, u))
			}
			next.ServeHTTP(w, r)
			return
		}
		u, ok := s.sessionUser(r)
		if !ok {
			httpx.WriteErr(w, http.StatusUnauthorized, "sign in first")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

// AdminOnly wraps a handler that only admins may use.
func AdminOnly(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if u, ok := UserFrom(r.Context()); !ok || !u.Admin() {
			httpx.WriteErr(w, http.StatusForbidden, "admins only")
			return
		}
		h(w, r)
	}
}

func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/auth/me", s.me)
	mux.HandleFunc("POST /api/auth/plex/start", s.plexStart)
	mux.HandleFunc("GET /api/auth/plex/poll", s.plexPoll)
	mux.HandleFunc("POST /api/auth/plex/server", s.plexChooseServer)
	mux.HandleFunc("POST /api/auth/abs", s.absLogin)
	mux.HandleFunc("POST /api/auth/local", s.localLogin)
	mux.HandleFunc("POST /api/auth/setup-local", s.setupLocal)
	mux.HandleFunc("POST /api/auth/logout", s.logout)

	mux.HandleFunc("GET /api/settings/auth", AdminOnly(s.getMethods))
	mux.HandleFunc("PUT /api/settings/auth", AdminOnly(s.putMethods))
	mux.HandleFunc("GET /api/users", AdminOnly(s.listUsers))
	mux.HandleFunc("POST /api/users", AdminOnly(s.createUser))
	mux.HandleFunc("PATCH /api/users/{id}", AdminOnly(s.updateUser))
}

func (s *Service) methods(ctx context.Context) Methods {
	var m Methods
	settings.Get(ctx, s.DB, "auth", &m)
	if s.absURL() == "" {
		m.ABS = false
	}
	return m
}

func (s *Service) me(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var srv PlexServer
	settings.Get(ctx, s.DB, "plex", &srv)
	setup := s.needsSetup(ctx)
	out := map[string]any{
		"methods":    s.methods(ctx),
		"setup":      setup, // nobody can administer yet: first sign-in sets up
		"plexServer": srv.Name,
		"user":       nil,
	}
	if u, ok := UserFrom(ctx); ok {
		out["user"] = u
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (s *Service) plexStart(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	pin, err := s.Plex.CreatePin(ctx)
	if err != nil {
		s.Log.Warn("plex pin", "err", err)
		httpx.WriteErr(w, http.StatusBadGateway, "Couldn't reach Plex")
		return
	}
	ids := strconv.FormatInt(pin.ID, 10)
	link, err := s.Plex.CreateLinkPin(ctx)
	if err != nil {
		s.Log.Warn("plex link code", "err", err) // the button and QR code work without it
	} else {
		ids += "," + strconv.FormatInt(link.ID, 10)
	}
	s.setCookie(w, r, pinCookie, s.Box.Sign("pin", ids), plexPath, 600)
	// The Plex window returns to ?plexAuthWindow=1 and closes itself; the
	// original tab is polling. Browsers without popups (cars, framed apps)
	// send the whole tab (?sameTab=1) and resume polling on return.
	ret := "/?plexAuthWindow=1"
	if r.URL.Query().Get("sameTab") == "1" {
		ret = "/?plexAuthReturn=1"
	}
	// qrUrl: the same sign-in for a phone to scan while this page keeps polling.
	// linkCode: another one, to type at plex.tv/link.
	httpx.WriteJSON(w, http.StatusOK, map[string]string{
		"authUrl":  s.Plex.AuthURL(pin.Code, s.origin(r)+ret),
		"qrUrl":    s.Plex.AuthURL(pin.Code, ""),
		"linkCode": link.Code,
	})
}

// checkPins returns the token of the first pin someone signed in with, "" if
// none yet. A pin that ran out doesn't spoil the other.
func (s *Service) checkPins(ctx context.Context, ids []int64) (string, error) {
	var last error
	failed := 0
	for _, id := range ids {
		token, err := s.Plex.CheckPin(ctx, id)
		if token != "" {
			return token, nil
		}
		if err != nil {
			last = err
			failed++
		}
	}
	if failed == len(ids) {
		return "", last
	}
	return "", nil
}

func (s *Service) plexPoll(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(pinCookie)
	var pins []int64
	if err == nil {
		if ids, ok := s.Box.Verify("pin", c.Value); ok {
			for _, t := range strings.Split(ids, ",") {
				if id, err := strconv.ParseInt(t, 10, 64); err == nil {
					pins = append(pins, id)
				}
			}
		}
	}
	if len(pins) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, "No Plex sign-in in progress")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var srv PlexServer
	configured, err := settings.Get(ctx, s.DB, "plex", &srv)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "database error")
		return
	}
	// Refuse before using up the pin, so a fixed session can retry.
	if !configured && !s.mayLinkPlex(r) {
		httpx.WriteErr(w, http.StatusForbidden, "Plex isn't connected to this Llibro. An admin can connect it from Settings.")
		return
	}
	token, err := s.checkPins(ctx, pins)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, "Couldn't reach Plex")
		return
	}
	if token == "" {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "pending"})
		return
	}
	s.clearCookie(w, r, pinCookie, plexPath)

	account, err := s.Plex.Account(ctx, token)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, "Couldn't read your Plex account")
		return
	}
	servers, err := s.Plex.Servers(ctx, token)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, "Couldn't list your Plex servers")
		return
	}

	if !configured {
		s.firstPlexSignIn(w, r, account, servers)
		return
	}
	for _, sv := range servers {
		if sv.MachineID != srv.MachineID {
			continue
		}
		// Plex's owned flag, not an account-id comparison, decides admin.
		role := "user"
		if sv.Owned {
			role = "admin"
		}
		u, err := upsertExternal(ctx, s.DB, "plex", "plex_id", account.ID, account.Username, account.Email, account.Thumb, role, sv.Owned)
		if err != nil {
			s.Log.Warn("plex sign-in", "err", err)
			httpx.WriteErr(w, http.StatusInternalServerError, "database error")
			return
		}
		if sv.Owned {
			// Keep the owner's server token fresh for library scans.
			if sealed, err := s.Box.Seal(sv.AccessToken); err == nil {
				srv.OwnerToken = sealed
				settings.Set(ctx, s.DB, "plex", srv)
			}
		}
		s.finish(w, r, u)
		return
	}
	httpx.WriteErr(w, http.StatusForbidden, "This Plex account doesn't have access to "+srv.Name+". Ask the server owner to share it with you.")
}

// firstPlexSignIn sets llibro up: the account must own a Plex server.
func (s *Service) firstPlexSignIn(w http.ResponseWriter, r *http.Request, account plex.Account, servers []plex.Server) {
	var owned []plex.Server
	for _, sv := range servers {
		if sv.Owned && (s.ServerID == "" || sv.MachineID == s.ServerID) {
			owned = append(owned, sv)
		}
	}
	if s.ServerID != "" && len(owned) == 0 {
		httpx.WriteErr(w, http.StatusForbidden, "Llibro can only be set up by the owner of its Plex server.")
		return
	}
	switch len(owned) {
	case 0:
		httpx.WriteErr(w, http.StatusForbidden, "To set up Llibro, sign in with the Plex account that owns your Plex server.")
	case 1:
		s.claimServer(w, r, account, owned[0])
	default:
		id := randomID()
		s.mu.Lock()
		if s.pending == nil {
			s.pending = map[string]pendingSetup{}
		}
		for k, p := range s.pending {
			if time.Since(p.created) > 10*time.Minute {
				delete(s.pending, k)
			}
		}
		s.pending[id] = pendingSetup{account: account, servers: owned, created: time.Now()}
		s.mu.Unlock()
		s.setCookie(w, r, setupCookie, s.Box.Sign("setup", id), plexPath, 600)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "select-server", "servers": owned})
	}
}

func (s *Service) plexChooseServer(w http.ResponseWriter, r *http.Request) {
	c, err := r.Cookie(setupCookie)
	id, ok := "", false
	if err == nil {
		id, ok = s.Box.Verify("setup", c.Value)
	}
	s.mu.Lock()
	p, found := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if !ok || !found || time.Since(p.created) > 10*time.Minute {
		httpx.WriteErr(w, http.StatusBadRequest, "Setup timed out, sign in with Plex again")
		return
	}
	var body struct {
		MachineID string `json:"machineId"`
	}
	if err := httpx.ReadJSON(r, 64<<10, &body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	s.clearCookie(w, r, setupCookie, plexPath)
	for _, sv := range p.servers {
		if sv.MachineID == body.MachineID {
			s.claimServer(w, r, p.account, sv)
			return
		}
	}
	httpx.WriteErr(w, http.StatusBadRequest, "That isn't one of your servers")
}

// mayLinkPlex decides who may bind llibro to a Plex server: anyone on a
// brand-new install (first sign-in sets it up), otherwise only an admin who
// is already signed in (an install first set up with a password). Without
// this, any Plex server owner could claim an install set up locally.
func (s *Service) mayLinkPlex(r *http.Request) bool {
	if u, ok := UserFrom(r.Context()); ok && u.Admin() {
		return true
	}
	return s.needsSetup(r.Context())
}

// needsSetup is the one test for "nobody can administer llibro yet", used by
// /me (which shows the setup screen), password setup and Plex setup.
func (s *Service) needsSetup(ctx context.Context) bool {
	has, err := AdminExists(ctx, s.DB)
	return err == nil && !has
}

func (s *Service) claimServer(w http.ResponseWriter, r *http.Request, account plex.Account, sv plex.Server) {
	ctx := r.Context()
	// Checked again here: the server choice step comes back later, and
	// someone may have set llibro up in between.
	if !s.mayLinkPlex(r) {
		httpx.WriteErr(w, http.StatusForbidden, "Plex isn't connected to this Llibro. An admin can connect it from a signed-in session.")
		return
	}
	sealed, err := s.Box.Seal(sv.AccessToken)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "couldn't store the server token")
		return
	}
	// Re-check inside the write: two first sign-ins at once must not both win.
	var existing PlexServer
	if ok, _ := settings.Get(ctx, s.DB, "plex", &existing); ok && existing.MachineID != sv.MachineID {
		httpx.WriteErr(w, http.StatusConflict, "Llibro was just set up with another server, sign in again")
		return
	}
	if err := settings.Set(ctx, s.DB, "plex", PlexServer{MachineID: sv.MachineID, Name: sv.Name, OwnerToken: sealed}); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "database error")
		return
	}
	// An admin who is already signed in (an install first set up with a
	// password) is linking Plex: attach the Plex account to them and keep
	// their session, rather than making a second admin and switching to it.
	if cur, ok := UserFrom(ctx); ok && cur.Admin() {
		if err := linkPlex(ctx, s.DB, cur.ID, account); err != nil {
			httpx.WriteErr(w, http.StatusConflict, err.Error())
			return
		}
		u, _ := UserByID(ctx, s.DB, cur.ID)
		s.Log.Info("Plex connected", "server", sv.Name, "admin", cur.Username, "plex", account.Username)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "user": u})
		return
	}
	u, err := upsertExternal(ctx, s.DB, "plex", "plex_id", account.ID, account.Username, account.Email, account.Thumb, "admin", true)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.Log.Info("llibro set up with Plex", "server", sv.Name, "admin", account.Username)
	s.finish(w, r, u)
}

func (s *Service) finish(w http.ResponseWriter, r *http.Request, u User) {
	if u.Disabled {
		httpx.WriteErr(w, http.StatusForbidden, "This account has been turned off. Ask the admin.")
		return
	}
	if err := s.startSession(w, r, u.ID); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "couldn't start a session")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "user": u})
}

type credentials struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Service) localLogin(w http.ResponseWriter, r *http.Request) {
	if !s.methods(r.Context()).Local {
		httpx.WriteErr(w, http.StatusForbidden, "Local accounts are turned off")
		return
	}
	var c credentials
	if httpx.ReadJSON(r, 64<<10, &c) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.allowAttempt(r) {
		httpx.WriteErr(w, http.StatusTooManyRequests, "Too many failed sign-ins, try again in a few minutes")
		return
	}
	u, ok := checkLocal(r.Context(), s.DB, c.Username, c.Password)
	if !ok {
		s.recordFailure(r)
		httpx.WriteErr(w, http.StatusUnauthorized, "Wrong username or password")
		return
	}
	s.finish(w, r, u)
}

// setupLocal creates the first admin with a password, for installs without
// Plex. Only works while nobody is set up yet.
func (s *Service) setupLocal(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var c credentials
	if httpx.ReadJSON(r, 64<<10, &c) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.needsSetup(ctx) {
		httpx.WriteErr(w, http.StatusForbidden, "Llibro is already set up")
		return
	}
	u, err := CreateLocal(ctx, s.DB, c.Username, c.Password, "admin")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	settings.Set(ctx, s.DB, "auth", Methods{Local: true})
	s.finish(w, r, u)
}

// absLogin checks the username and password against Audiobookshelf.
func (s *Service) absLogin(w http.ResponseWriter, r *http.Request) {
	if !s.methods(r.Context()).ABS {
		httpx.WriteErr(w, http.StatusForbidden, "Audiobookshelf sign-in is turned off")
		return
	}
	var c credentials
	if httpx.ReadJSON(r, 64<<10, &c) != nil || c.Username == "" {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if !s.allowAttempt(r) {
		httpx.WriteErr(w, http.StatusTooManyRequests, "Too many failed sign-ins, try again in a few minutes")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	au, err := abs.New(s.absURL(), "").Login(ctx, c.Username, c.Password)
	switch {
	case errors.Is(err, abs.ErrBadLogin):
		s.recordFailure(r)
		httpx.WriteErr(w, http.StatusUnauthorized, "Wrong username or password")
		return
	case err != nil:
		httpx.WriteErr(w, http.StatusBadGateway, "Couldn't reach Audiobookshelf")
		return
	case !au.IsActive:
		httpx.WriteErr(w, http.StatusForbidden, "This Audiobookshelf account is turned off")
		return
	}
	// ABS root is the person who runs it: make them an admin here too.
	root := au.Type == "root"
	role := "user"
	if root {
		role = "admin"
	}
	u, err := upsertExternal(r.Context(), s.DB, "abs", "abs_id", au.ID, au.Username, "", "", role, false)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "database error")
		return
	}
	s.finish(w, r, u)
}

func (s *Service) logout(w http.ResponseWriter, r *http.Request) {
	s.endSession(w, r)
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Service) getMethods(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"methods": s.methods(r.Context()), "absAvailable": s.absURL() != ""})
}

func (s *Service) putMethods(w http.ResponseWriter, r *http.Request) {
	var m Methods
	if httpx.ReadJSON(r, 64<<10, &m) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if m.ABS && s.absURL() == "" {
		httpx.WriteErr(w, http.StatusBadRequest, "Connect Audiobookshelf first")
		return
	}
	if err := settings.Set(r.Context(), s.DB, "auth", m); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "database error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"methods": m})
}

func (s *Service) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := ListUsers(r.Context(), s.DB)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, "database error")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"users": us})
}

func (s *Service) createUser(w http.ResponseWriter, r *http.Request) {
	var b struct {
		credentials
		Role string `json:"role"`
	}
	if httpx.ReadJSON(r, 64<<10, &b) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	u, err := CreateLocal(r.Context(), s.DB, b.Username, b.Password, b.Role)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, u)
}

func (s *Service) updateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, "no such user")
		return
	}
	var b struct {
		Role         string `json:"role"`
		AutoApprove  bool   `json:"autoApprove"`
		Disabled     bool   `json:"disabled"`
		RequestLimit *int   `json:"requestLimit"`
	}
	if httpx.ReadJSON(r, 64<<10, &b) != nil {
		httpx.WriteErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := UpdateUser(r.Context(), s.DB, id, b.Role, b.AutoApprove, b.Disabled, b.RequestLimit); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err.Error())
		return
	}
	u, err := UserByID(r.Context(), s.DB, id)
	if errors.Is(err, ErrNoUser) {
		httpx.WriteErr(w, http.StatusNotFound, "no such user")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, u)
}

// Password attempts: 10 failures per IP per 15 minutes.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (s *Service) allowAttempt(r *http.Request) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ip := clientIP(r)
	var keep []time.Time
	for _, t := range s.failures[ip] {
		if time.Since(t) < 15*time.Minute {
			keep = append(keep, t)
		}
	}
	if s.failures == nil {
		s.failures = map[string][]time.Time{}
	}
	s.failures[ip] = keep
	return len(keep) < 10
}

func (s *Service) recordFailure(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failures == nil {
		s.failures = map[string][]time.Time{}
	}
	ip := clientIP(r)
	s.failures[ip] = append(s.failures[ip], time.Now())
}

func randomID() string {
	b := make([]byte, 18)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
