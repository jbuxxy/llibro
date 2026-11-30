package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

func TestAlertsDelivery(t *testing.T) {
	var mu sync.Mutex
	got := map[string]*http.Request{}
	bodies := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got[r.URL.Path], bodies[r.URL.Path] = r, string(b)
		mu.Unlock()
	}))
	defer srv.Close()
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	n := &Notifier{DB: db, Box: secret.New(make([]byte, 32))}

	// Nothing configured: sending is a no-op.
	if err := n.Send(ctx, Alert{Event: EventAvailable, Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := n.SaveAlerts(ctx, AlertSettings{NtfyURL: srv.URL + "/llibro", NtfyToken: "tk_secret", DiscordWebhook: "https://discord.example/x",
		Events: []string{EventAvailable, "bogus"}}, Clear{}); err != nil {
		t.Fatal(err)
	}
	var raw string
	db.QueryRow(ctx, "SELECT value FROM settings WHERE key = 'notifications'").Scan(&raw)
	if strings.Contains(raw, "tk_secret") || strings.Contains(raw, "discord.example") {
		t.Fatal("secrets stored in plain text")
	}
	a, _ := n.LoadAlerts(ctx)
	if len(a.Events) != 1 || a.NtfyToken != "tk_secret" {
		t.Fatalf("%+v", a)
	}
	// Discord points nowhere reachable in tests; use only ntfy from here.
	if err := n.SaveAlerts(ctx, AlertSettings{NtfyURL: srv.URL + "/llibro", Events: []string{EventAvailable}}, Clear{Discord: true}); err != nil {
		t.Fatal(err)
	}
	if a, _ = n.LoadAlerts(ctx); a.DiscordWebhook != "" || a.NtfyToken != "tk_secret" {
		t.Fatalf("clear discord / keep token: %+v", a)
	}
	// Unwanted events aren't sent; wanted ones are, with title and token.
	n.Send(ctx, Alert{Event: EventFailed, Title: "nope"})
	if len(got) != 0 {
		t.Fatal("sent an event that isn't turned on")
	}
	if err := n.Send(ctx, Alert{Event: EventAvailable, Title: "Added: Holes", Body: "Holes is in the library."}); err != nil {
		t.Fatal(err)
	}
	r := got["/llibro"]
	if r == nil || r.Header.Get("Title") != "Added: Holes" || r.Header.Get("Authorization") != "Bearer tk_secret" || bodies["/llibro"] != "Holes is in the library." {
		t.Fatalf("ntfy request: %+v %q", r, bodies["/llibro"])
	}
	// Discord payload shape.
	if err := n.SaveAlerts(ctx, AlertSettings{DiscordWebhook: srv.URL + "/hook", Events: AllEvents}, Clear{NtfyToken: true}); err == nil {
		t.Fatal("accepted an http:// Discord webhook")
	}
}

func TestPushover(t *testing.T) {
	var form url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form = r.PostForm
		if r.PostForm.Get("token") != strings.Repeat("a", 30) {
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"token":"invalid","errors":["application token is invalid"],"status":0}`)
			return
		}
		io.WriteString(w, `{"status":1}`)
	}))
	defer srv.Close()
	old := pushoverURL
	pushoverURL = srv.URL
	defer func() { pushoverURL = old }()
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	n := &Notifier{DB: db, Box: secret.New(make([]byte, 32))}
	tok, user := strings.Repeat("a", 30), strings.Repeat("u", 30)

	if err := n.SaveAlerts(ctx, AlertSettings{PushoverToken: tok, Events: AllEvents}, Clear{}); err == nil {
		t.Fatal("saved a token without a user key")
	}
	if err := n.SaveAlerts(ctx, AlertSettings{PushoverToken: "short", PushoverUser: user, Events: AllEvents}, Clear{}); err == nil {
		t.Fatal("saved a malformed token")
	}
	if err := n.SaveAlerts(ctx, AlertSettings{PushoverToken: tok, PushoverUser: user, Events: AllEvents}, Clear{}); err != nil {
		t.Fatal(err)
	}
	var raw string
	db.QueryRow(ctx, "SELECT value FROM settings WHERE key = 'notifications'").Scan(&raw)
	if strings.Contains(raw, tok) || strings.Contains(raw, user) {
		t.Fatal("Pushover keys stored in plain text")
	}
	// Blank fields keep the saved keys.
	n.SaveAlerts(ctx, AlertSettings{Events: AllEvents}, Clear{})
	if err := n.Send(ctx, Alert{Event: EventAvailable, Title: "Added: Holes", Body: "Holes is in the library.", URL: "https://llibro.example/#/requests"}); err != nil {
		t.Fatal(err)
	}
	if form.Get("user") != user || form.Get("title") != "Added: Holes" || form.Get("priority") != "-1" || form.Get("url_title") != "Open Llibro" {
		t.Fatalf("form: %v", form)
	}
	// Pushover's own reason comes back.
	n.SaveAlerts(ctx, AlertSettings{PushoverToken: strings.Repeat("b", 30), Events: AllEvents}, Clear{})
	if err := n.Send(ctx, Alert{Event: "test", Title: "t", Body: "b"}); err == nil || !strings.Contains(err.Error(), "application token is invalid") {
		t.Fatalf("refusal: %v", err)
	}
	n.SaveAlerts(ctx, AlertSettings{Events: AllEvents}, Clear{Pushover: true})
	if a, _ := n.LoadAlerts(ctx); a.PushoverToken != "" || a.PushoverUser != "" {
		t.Fatalf("not cleared: %+v", a)
	}
}

// Telegram, Gotify and the webhook: shapes on the wire, validation, and Send
// Test reaching one service only.
func TestTelegramGotifyWebhook(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]map[string]any{}
	keys := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		hits[r.URL.Path], keys[r.URL.Path] = m, r.Header.Get("X-Gotify-Key")
		mu.Unlock()
	}))
	defer srv.Close()
	old := telegramAPI
	telegramAPI = srv.URL
	defer func() { telegramAPI = old }()
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	n := &Notifier{DB: db, Box: secret.New(make([]byte, 32))}
	bot := "123456789:" + strings.Repeat("A", 35)

	for _, bad := range []AlertSettings{
		{TelegramToken: bot},                           // no chat
		{TelegramToken: "nope", TelegramChat: "12345"}, // malformed token
		{TelegramToken: bot, TelegramChat: "my chat"},  // malformed chat
		{GotifyURL: "gotify.local", GotifyToken: "x"},  // no scheme
		{GotifyURL: srv.URL},                           // no token
		{WebhookURL: "ftp://x"},                        // not http
	} {
		bad.Events = AllEvents
		if err := n.SaveAlerts(ctx, bad, Clear{}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if err := n.SaveAlerts(ctx, AlertSettings{TelegramToken: bot, TelegramChat: "-1001234567", GotifyURL: srv.URL + "/", GotifyToken: "AppTok",
		WebhookURL: srv.URL + "/hook", Events: AllEvents}, Clear{}); err != nil {
		t.Fatal(err)
	}
	var raw string
	db.QueryRow(ctx, "SELECT value FROM settings WHERE key = 'notifications'").Scan(&raw)
	if strings.Contains(raw, bot) || strings.Contains(raw, "AppTok") || strings.Contains(raw, "/hook") {
		t.Fatal("secrets stored in plain text")
	}
	if err := n.Send(ctx, Alert{Event: EventAvailable, Title: "Added: <Holes>", Body: "Holes is in the library.", URL: "https://llibro.example/#/requests"}); err != nil {
		t.Fatal(err)
	}
	tg := hits["/bot"+bot+"/sendMessage"]
	if tg == nil || tg["chat_id"] != "-1001234567" || tg["disable_notification"] != true || !strings.Contains(tg["text"].(string), "<b>Added: &lt;Holes&gt;</b>") {
		t.Fatalf("telegram: %v", tg)
	}
	if g := hits["/message"]; g == nil || keys["/message"] != "AppTok" || g["priority"].(float64) != 2 || g["title"] != "Added: <Holes>" {
		t.Fatalf("gotify: %v key %q", g, keys["/message"])
	}
	if h := hits["/hook"]; h == nil || h["event"] != EventAvailable || h["url"] != "https://llibro.example/#/requests" {
		t.Fatalf("webhook: %v", h)
	}
	// Send Test to one service reaches only it; an unset one says so.
	hits = map[string]map[string]any{}
	if err := n.SendTo(ctx, Alert{Event: "test", Title: "t", Body: "b"}, ServiceWebhook); err != nil || len(hits) != 1 || hits["/hook"] == nil {
		t.Fatalf("send test to the webhook: %v %v", err, hits)
	}
	if err := n.SendTo(ctx, Alert{Event: "test", Title: "t"}, ServicePushover); err == nil {
		t.Fatal("tested a service that isn't set up")
	}
	// Clearing Telegram and Gotify leaves the webhook.
	n.SaveAlerts(ctx, AlertSettings{Events: AllEvents}, Clear{Telegram: true, Gotify: true})
	if a, _ := n.LoadAlerts(ctx); !slices.Equal(a.Configured(), []string{ServiceWebhook}) {
		t.Fatalf("configured after clearing: %v", a.Configured())
	}
}
