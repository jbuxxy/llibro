package notify

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

func TestSlackMatrix(t *testing.T) {
	var mu sync.Mutex
	hits := map[string]map[string]any{}
	methods, auths := map[string]string{}, map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		json.NewDecoder(r.Body).Decode(&m)
		key := r.URL.Path
		if strings.Contains(key, "/_matrix/") {
			key = "matrix"
		}
		mu.Lock()
		hits[key], methods[key], auths[key] = m, r.Method, r.Header.Get("Authorization")
		mu.Unlock()
	}))
	defer srv.Close()
	ctx := context.Background()
	n := &Notifier{DB: storetest.DBs(t)["sqlite"], Box: secret.New(make([]byte, 32))}

	for _, bad := range []AlertSettings{
		{SlackWebhook: "http://hooks.slack.com/x"},
		{MatrixURL: srv.URL, MatrixToken: "t"},                         // no room
		{MatrixURL: srv.URL, MatrixToken: "t", MatrixRoom: "#general"}, // alias, not ID
	} {
		bad.Events = AllEvents
		if err := n.SaveAlerts(ctx, bad, Clear{}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	// Slack must be https; the test server isn't, so Slack is checked by shape
	// only and Matrix carries the delivery test.
	if err := n.SaveAlerts(ctx, AlertSettings{MatrixURL: srv.URL + "/", MatrixToken: "syt_tok", MatrixRoom: "!abc:example.org", Events: AllEvents}, Clear{}); err != nil {
		t.Fatal(err)
	}
	if err := n.Send(ctx, Alert{Event: EventAvailable, Title: "Added: <Holes>", Body: "In the library.", URL: "https://llibro.example/"}); err != nil {
		t.Fatal(err)
	}
	m := hits["matrix"]
	if m == nil || methods["matrix"] != "PUT" || auths["matrix"] != "Bearer syt_tok" || m["msgtype"] != "m.notice" ||
		!strings.Contains(m["formatted_body"].(string), "<b>Added: &lt;Holes&gt;</b>") {
		t.Fatalf("matrix: %v %s %s", m, methods["matrix"], auths["matrix"])
	}
	// The Slack sender's payload, called directly.
	sendSlack(ctx, AlertSettings{SlackWebhook: srv.URL + "/slack"}, Alert{Title: "A & B", Body: "x < y", URL: "https://l.example"})
	if s := hits["/slack"]; s == nil || s["text"] != "*A &amp; B*\nx &lt; y\n<https://l.example|Open Llibro>" {
		t.Fatalf("slack: %v", s)
	}
}

// fakeSMTP accepts one message without TLS or sign-in and hands it back.
func fakeSMTP(t *testing.T) (port int, got <-chan string) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { c.Write([]byte(s + "\r\n")) }
		say("220 fake")
		var data strings.Builder
		var log []string
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			log = append(log, strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "MAIL"), strings.HasPrefix(cmd, "RCPT"):
				say("250 ok")
			case cmd == "DATA":
				say("354 go")
				for {
					l, err := r.ReadString('\n')
					if err != nil || l == ".\r\n" {
						break
					}
					data.WriteString(l)
				}
				say("250 queued")
			case cmd == "QUIT":
				say("221 bye")
				ch <- strings.Join(log, "\n") + "\n--\n" + data.String()
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port, ch
}

func TestEmail(t *testing.T) {
	ctx := context.Background()
	n := &Notifier{DB: storetest.DBs(t)["sqlite"], Box: secret.New(make([]byte, 32))}
	for _, bad := range []AlertSettings{
		{SMTPHost: "smtp.example.com"}, // no addresses
		{SMTPHost: "smtp.example.com:587", EmailFrom: "a@example.com", EmailTo: "b@example.com"}, // port in host
		{SMTPHost: "smtp.example.com", EmailFrom: "nope", EmailTo: "b@example.com"},
		{SMTPHost: "smtp.example.com", EmailFrom: "a@example.com", EmailTo: "b@example.com", SMTPUser: "a"}, // no password
	} {
		bad.Events = AllEvents
		if err := n.SaveAlerts(ctx, bad, Clear{}); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	// Defaults: STARTTLS on 587; the password is kept while the user stays.
	if err := n.SaveAlerts(ctx, AlertSettings{SMTPHost: "smtp.example.com", SMTPUser: "me", SMTPPassword: "pw", EmailFrom: "Llibro <a@example.com>", EmailTo: "b@example.com", Events: AllEvents}, Clear{}); err != nil {
		t.Fatal(err)
	}
	n.SaveAlerts(ctx, AlertSettings{SMTPHost: "smtp.example.com", SMTPUser: "me", EmailFrom: "Llibro <a@example.com>", EmailTo: "b@example.com", Events: AllEvents}, Clear{})
	if a, _ := n.LoadAlerts(ctx); a.SMTPPort != 587 || a.SMTPSecurity != "starttls" || a.SMTPPassword != "pw" {
		t.Fatalf("defaults / kept password: %+v", a)
	}
	port, got := fakeSMTP(t)
	if err := n.SaveAlerts(ctx, AlertSettings{SMTPHost: "127.0.0.1", SMTPPort: port, SMTPSecurity: "none", EmailFrom: "Llibro <a@example.com>",
		EmailTo: "b@example.com, c@example.com", Events: AllEvents}, Clear{}); err != nil {
		t.Fatal(err)
	}
	if err := n.Send(ctx, Alert{Event: EventAvailable, Title: "Added: Holes\r\nBcc: evil@example.com", Body: "Holes is in.", URL: "https://l.example/"}); err != nil {
		t.Fatal(err)
	}
	msg := <-got
	for _, want := range []string{"MAIL FROM:<a@example.com>", "RCPT TO:<b@example.com>", "RCPT TO:<c@example.com>", "Subject: Added: Holes  Bcc: evil@example.com", "Holes is in.", "Open Llibro: https://l.example/"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing %q in\n%s", want, msg)
		}
	}
	if strings.Contains(msg, "\nBcc:") {
		t.Fatal("header injection")
	}
}
