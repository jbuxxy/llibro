package auth

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/plex"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// fakePlex is plex.tv: each PIN resolves straight away to the token of the
// account named in `next`.
type fakePlex struct {
	mu       sync.Mutex
	next     string
	linkOnly bool                        // signed in by typing the code: pin 43, and pin 42 is gone
	noLink   bool                        // plex.tv gives no short code
	accounts map[string]plex.Account     // by token
	servers  map[string][]map[string]any // resources by token
}

func (f *fakePlex) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	tok := r.Header.Get("X-Plex-Token")
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/api/v2/pins":
		if r.URL.Query().Get("strong") == "true" {
			io.WriteString(w, `{"id":42,"code":"abcd"}`)
		} else if f.noLink {
			http.Error(w, "busy", http.StatusTooManyRequests)
		} else {
			io.WriteString(w, `{"id":43,"code":"WXYZ"}`)
		}
	case f.linkOnly && r.URL.Path == "/api/v2/pins/42":
		http.NotFound(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/v2/pins/"):
		json.NewEncoder(w).Encode(map[string]any{"authToken": f.next})
	case r.URL.Path == "/api/v2/user":
		json.NewEncoder(w).Encode(f.accounts[tok])
	case r.URL.Path == "/api/v2/resources":
		json.NewEncoder(w).Encode(f.servers[tok])
	default:
		http.NotFound(w, r)
	}
}

func server(name, id string, owned bool) map[string]any {
	return map[string]any{"name": name, "provides": "server", "owned": owned, "clientIdentifier": id, "accessToken": "srv-" + id}
}

type harness struct {
	svc  *Service
	t    *testing.T
	db   *store.DB
	plex *fakePlex
	srv  *httptest.Server
}

func newHarness(t *testing.T, db *store.DB) *harness {
	fp := &fakePlex{
		accounts: map[string]plex.Account{
			"owner":    {ID: 1001, Username: "owner"},
			"friend":   {ID: 2002, Username: "friend"},
			"stranger": {ID: 3003, Username: "stranger"},
			"multi":    {ID: 4004, Username: "multi"},
		},
		servers: map[string][]map[string]any{
			"owner":    {server("Home", "m1", true), {"name": "Phone", "provides": "client,player"}},
			"friend":   {server("Home", "m1", false)},
			"stranger": {server("Elsewhere", "m9", true)},
			"multi":    {server("One", "a1", true), server("Two", "a2", true)},
		},
	}
	plexSrv := httptest.NewServer(fp)
	t.Cleanup(plexSrv.Close)
	pc := plex.New()
	pc.Base = plexSrv.URL

	svc := &Service{DB: db, Box: secret.New(make([]byte, 32)), Plex: pc, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	mux := http.NewServeMux()
	svc.Register(mux)
	mux.HandleFunc("GET /api/private", func(w http.ResponseWriter, r *http.Request) {
		u, _ := UserFrom(r.Context())
		httpx.WriteJSON(w, 200, u)
	})
	mux.HandleFunc("POST /api/admin-thing", AdminOnly(func(w http.ResponseWriter, r *http.Request) { httpx.WriteJSON(w, 200, "ok") }))
	app := httptest.NewServer(svc.Guard(mux))
	t.Cleanup(app.Close)
	return &harness{svc: svc, t: t, db: db, plex: fp, srv: app}
}

func (h *harness) client() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func (h *harness) do(c *http.Client, method, path, body string) (int, map[string]any) {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.srv.URL+path, strings.NewReader(body))
	if method != http.MethodGet {
		req.Header.Set("Origin", h.srv.URL)
	}
	res, err := c.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	var out map[string]any
	json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// plexSignIn runs start + poll as the given Plex account.
func (h *harness) plexSignIn(c *http.Client, who string) (int, map[string]any) {
	h.plex.mu.Lock()
	h.plex.next = who
	h.plex.mu.Unlock()
	if code, out := h.do(c, "POST", "/api/auth/plex/start", ""); code != 200 || !strings.Contains(out["authUrl"].(string), "code=abcd") {
		h.t.Fatalf("start: %d %v", code, out)
	} else if qr, _ := out["qrUrl"].(string); !strings.Contains(qr, "code=abcd") || strings.Contains(qr, "forwardUrl") || !strings.Contains(out["authUrl"].(string), "forwardUrl") {
		h.t.Fatalf("the QR code is the same sign-in, without a way back: %v", out)
	}
	return h.do(c, "GET", "/api/auth/plex/poll", "")
}

// The short code typed at plex.tv/link signs in as well, and sign-in still
// works when Plex doesn't hand one out.
func TestPlexLinkCode(t *testing.T) {
	h := newHarness(t, storetest.DBs(t)["sqlite"])
	h.plex.next, h.plex.linkOnly = "owner", true
	c := h.client()
	if code, out := h.do(c, "POST", "/api/auth/plex/start", ""); code != 200 || out["linkCode"] != "WXYZ" {
		t.Fatalf("start: %d %v", code, out)
	}
	if code, out := h.do(c, "GET", "/api/auth/plex/poll", ""); code != 200 || out["status"] != "ok" {
		t.Fatalf("typed code: %d %v", code, out)
	}
	h.plex.linkOnly, h.plex.noLink = false, true
	c = h.client()
	if code, out := h.do(c, "POST", "/api/auth/plex/start", ""); code != 200 || out["linkCode"] != "" {
		t.Fatalf("start without a short code: %d %v", code, out)
	}
	if code, out := h.do(c, "GET", "/api/auth/plex/poll", ""); code != 200 || out["status"] != "ok" {
		t.Fatalf("without a short code: %d %v", code, out)
	}
}

func TestPlexSignIn(t *testing.T) {
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, db)

			// Not signed in: private API refused.
			if code, _ := h.do(h.client(), "GET", "/api/private", ""); code != 401 {
				t.Fatalf("anonymous private: %d", code)
			}

			// First sign-in must own a server.
			if code, out := h.plexSignIn(h.client(), "friend"); code != 403 {
				t.Fatalf("non-owner set up llibro: %d %v", code, out)
			}

			// Owner sets it up and becomes admin.
			owner := h.client()
			code, out := h.plexSignIn(owner, "owner")
			if code != 200 || out["user"].(map[string]any)["role"] != "admin" {
				t.Fatalf("owner: %d %v", code, out)
			}
			if code, _ := h.do(owner, "POST", "/api/admin-thing", ""); code != 200 {
				t.Fatalf("admin endpoint for owner: %d", code)
			}

			// A friend the server is shared with gets a normal account.
			friend := h.client()
			code, out = h.plexSignIn(friend, "friend")
			if code != 200 || out["user"].(map[string]any)["role"] != "user" {
				t.Fatalf("friend: %d %v", code, out)
			}
			if code, _ := h.do(friend, "GET", "/api/private", ""); code != 200 {
				t.Fatalf("friend private: %d", code)
			}
			if code, _ := h.do(friend, "POST", "/api/admin-thing", ""); code != 403 {
				t.Fatalf("friend reached admin endpoint: %d", code)
			}

			// Someone without access to this server is refused.
			if code, _ := h.plexSignIn(h.client(), "stranger"); code != 403 {
				t.Fatalf("stranger: %d", code)
			}

			// Signing out ends the session.
			h.do(friend, "POST", "/api/auth/logout", "")
			if code, _ := h.do(friend, "GET", "/api/private", ""); code != 401 {
				t.Fatalf("after logout: %d", code)
			}

			// The owner's server token is stored encrypted.
			var raw string
			db.QueryRow(context.Background(), "SELECT value FROM settings WHERE key = 'plex'").Scan(&raw)
			if strings.Contains(raw, "srv-m1") || !strings.Contains(raw, "v1:") {
				t.Fatalf("server token not encrypted: %s", raw)
			}
		})
	}
}

func TestPlexOwnerOfSeveralServersChooses(t *testing.T) {
	h := newHarness(t, storetest.DBs(t)["sqlite"])
	c := h.client()
	code, out := h.plexSignIn(c, "multi")
	if code != 200 || out["status"] != "select-server" || len(out["servers"].([]any)) != 2 {
		t.Fatalf("%d %v", code, out)
	}
	if code, _ := h.do(c, "POST", "/api/auth/plex/server", `{"machineId":"zzz"}`); code != 400 {
		t.Fatalf("unknown server accepted: %d", code)
	}
	// The choice is single-use; start again and pick a real one.
	h.plexSignIn(c, "multi")
	code, out = h.do(c, "POST", "/api/auth/plex/server", `{"machineId":"a2"}`)
	if code != 200 || out["user"].(map[string]any)["role"] != "admin" {
		t.Fatalf("%d %v", code, out)
	}
	_, me := h.do(c, "GET", "/api/auth/me", "")
	if me["plexServer"] != "Two" || me["setup"] != false {
		t.Fatalf("me: %v", me)
	}
}

func TestLocalAccounts(t *testing.T) {
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, db)
			admin := h.client()
			if code, out := h.do(admin, "POST", "/api/auth/setup-local", `{"username":"Admin","password":"correct horse"}`); code != 200 {
				t.Fatalf("setup-local: %d %v", code, out)
			}
			// Only once.
			if code, _ := h.do(h.client(), "POST", "/api/auth/setup-local", `{"username":"x2","password":"correct horse"}`); code != 403 {
				t.Fatalf("second setup allowed: %d", code)
			}
			if code, out := h.do(admin, "POST", "/api/users", `{"username":"kid","password":"short"}`); code != 400 {
				t.Fatalf("short password accepted: %d %v", code, out)
			}
			if code, out := h.do(admin, "POST", "/api/users", `{"username":"kid","password":"long enough"}`); code != 201 {
				t.Fatalf("create: %d %v", code, out)
			}
			kid := h.client()
			if code, _ := h.do(kid, "POST", "/api/auth/local", `{"username":"KID","password":"wrong one!"}`); code != 401 {
				t.Fatalf("wrong password: %d", code)
			}
			if code, out := h.do(kid, "POST", "/api/auth/local", `{"username":"KID","password":"long enough"}`); code != 200 || out["user"].(map[string]any)["role"] != "user" {
				t.Fatalf("login: %d %v", code, out)
			}
			// The last admin can't be demoted.
			_, me := h.do(admin, "GET", "/api/auth/me", "")
			id := int(me["user"].(map[string]any)["id"].(float64))
			if code, _ := h.do(admin, "PATCH", "/api/users/"+strconv.Itoa(id), `{"role":"user"}`); code != 400 {
				t.Fatalf("demoted last admin: %d", code)
			}
		})
	}
}

func TestCrossSiteBlocked(t *testing.T) {
	h := newHarness(t, storetest.DBs(t)["sqlite"])
	req, _ := http.NewRequest("POST", h.srv.URL+"/api/auth/logout", nil)
	req.Header.Set("Origin", "https://evil.example")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 403 {
		t.Fatalf("cross-site POST: %d", res.StatusCode)
	}
}

func TestPasswordHash(t *testing.T) {
	h, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !CheckPassword(h, "correct horse") || CheckPassword(h, "correct horsE") {
		t.Fatal("password check wrong")
	}
}

func TestLockedToOneServer(t *testing.T) {
	h := newHarness(t, storetest.DBs(t)["sqlite"])
	h.svc.ServerID = "m1"
	// The stranger owns a server, but not this one.
	if code, _ := h.plexSignIn(h.client(), "stranger"); code != 403 {
		t.Fatalf("other server's owner set up llibro: %d", code)
	}
	if code, out := h.plexSignIn(h.client(), "owner"); code != 200 || out["user"].(map[string]any)["role"] != "admin" {
		t.Fatalf("owner: %d %v", code, out)
	}
}

// After a password setup, a random Plex server owner must not be able to
// claim llibro; the signed-in admin can connect their own Plex.
func TestPlexCantClaimLocalInstall(t *testing.T) {
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, db)
			admin := h.client()
			if code, _ := h.do(admin, "POST", "/api/auth/setup-local", `{"username":"Admin","password":"correct horse"}`); code != 200 {
				t.Fatalf("setup-local: %d", code)
			}
			// Attacker owns their own Plex server.
			if code, out := h.plexSignIn(h.client(), "stranger"); code != 403 {
				t.Fatalf("stranger claimed a locally set up llibro: %d %v", code, out)
			}
			// Also through the several-servers choice step.
			if code, _ := h.plexSignIn(h.client(), "multi"); code != 403 {
				t.Fatalf("multi-server owner got the choice step: %d", code)
			}
			var n int
			db.QueryRow(context.Background(), "SELECT count(*) FROM settings WHERE key = 'plex'").Scan(&n)
			if n != 0 {
				t.Fatal("plex server was bound")
			}
			// The signed-in admin links their own Plex: allowed, same user,
			// same session, no second admin.
			_, before := h.do(admin, "GET", "/api/auth/me", "")
			code, out := h.plexSignIn(admin, "owner")
			if code != 200 {
				t.Fatalf("admin linking Plex: %d %v", code, out)
			}
			_, after := h.do(admin, "GET", "/api/auth/me", "")
			if after["user"].(map[string]any)["id"] != before["user"].(map[string]any)["id"] {
				t.Fatalf("session switched users: %v → %v", before["user"], after["user"])
			}
			var users int
			db.QueryRow(context.Background(), "SELECT count(*) FROM users").Scan(&users)
			if users != 1 {
				t.Fatalf("users = %d, want 1", users)
			}
			// Signing in with that Plex account later reaches the same user.
			code, out = h.plexSignIn(h.client(), "owner")
			if code != 200 || out["user"].(map[string]any)["id"] != before["user"].(map[string]any)["id"] {
				t.Fatalf("plex sign-in after linking: %d %v", code, out)
			}
			// Now Plex is set up for the right server; the stranger still can't get in.
			if code, _ := h.plexSignIn(h.client(), "stranger"); code != 403 {
				t.Fatalf("stranger after linking: %d", code)
			}
		})
	}
}

// An install whose only user isn't an admin is still "not set up" for both
// the sign-in page and the server: the Plex server owner can set it up.
func TestSetupWhenNoAdmin(t *testing.T) {
	db := storetest.DBs(t)["sqlite"]
	h := newHarness(t, db)
	if _, err := CreateLocal(context.Background(), db, "reader", "long enough", "user"); err != nil {
		t.Fatal(err)
	}
	_, me := h.do(h.client(), "GET", "/api/auth/me", "")
	if me["setup"] != true {
		t.Fatalf("me.setup = %v", me["setup"])
	}
	if code, out := h.plexSignIn(h.client(), "owner"); code != 200 || out["user"].(map[string]any)["role"] != "admin" {
		t.Fatalf("owner setting up: %d %v", code, out)
	}
}
