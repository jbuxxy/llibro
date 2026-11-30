package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/notify"
	"github.com/jbuxxy/llibro/internal/requests"
)

// alertView never sends secrets back, only whether they're set.
type alertView struct {
	NtfyURL      string   `json:"ntfyUrl"`
	HasNtfyToken bool     `json:"hasNtfyToken"`
	HasDiscord   bool     `json:"hasDiscord"`
	HasPushover  bool     `json:"hasPushover"`
	HasTelegram  bool     `json:"hasTelegram"` // the bot token
	TelegramChat string   `json:"telegramChat"`
	GotifyURL    string   `json:"gotifyUrl"`
	HasGotify    bool     `json:"hasGotify"` // the app token
	HasWebhook   bool     `json:"hasWebhook"`
	HasSlack     bool     `json:"hasSlack"`
	MatrixURL    string   `json:"matrixUrl"`
	MatrixRoom   string   `json:"matrixRoom"`
	HasMatrix    bool     `json:"hasMatrix"` // the access token
	SMTPHost     string   `json:"smtpHost"`
	SMTPPort     int      `json:"smtpPort"`
	SMTPSecurity string   `json:"smtpSecurity"`
	SMTPUser     string   `json:"smtpUser"`
	HasSMTPPass  bool     `json:"hasSmtpPassword"`
	EmailFrom    string   `json:"emailFrom"`
	EmailTo      string   `json:"emailTo"`
	Configured   []string `json:"configured"` // services ready to send
	Events       []string `json:"events"`
}

func (s *Server) getNotifications(w http.ResponseWriter, r *http.Request) {
	a, err := s.Notifier.LoadAlerts(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "couldn't read the settings")
		return
	}
	writeJSON(w, http.StatusOK, alertView{NtfyURL: a.NtfyURL, HasNtfyToken: a.NtfyToken != "", HasDiscord: a.DiscordWebhook != "",
		HasPushover: a.PushoverToken != "" && a.PushoverUser != "", HasTelegram: a.TelegramToken != "", TelegramChat: a.TelegramChat,
		GotifyURL: a.GotifyURL, HasGotify: a.GotifyToken != "", HasWebhook: a.WebhookURL != "",
		HasSlack: a.SlackWebhook != "", MatrixURL: a.MatrixURL, MatrixRoom: a.MatrixRoom, HasMatrix: a.MatrixToken != "",
		SMTPHost: a.SMTPHost, SMTPPort: a.SMTPPort, SMTPSecurity: a.SMTPSecurity, SMTPUser: a.SMTPUser, HasSMTPPass: a.SMTPPassword != "",
		EmailFrom: a.EmailFrom, EmailTo: a.EmailTo, Configured: a.Configured(), Events: a.Events})
}

func (s *Server) putNotifications(w http.ResponseWriter, r *http.Request) {
	var body struct {
		notify.AlertSettings
		notify.Clear
	}
	if httpx.ReadJSON(r, 16<<10, &body) != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return
	}
	if err := s.Notifier.SaveAlerts(r.Context(), body.AlertSettings, body.Clear); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.getNotifications(w, r)
}

func (s *Server) testNotifications(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Service string `json:"service"` // "" = every one that's set up
	}
	httpx.ReadJSON(r, 1024, &body) // an empty body tests them all
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	err := s.Notifier.SendTo(ctx, notify.Alert{Event: "test", Title: "Llibro test", Body: "Notifications from Llibro are working.", URL: s.PublicURL()}, body.Service)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// RequestAlert turns a request status change into an alert (or nothing).
func RequestAlert(publicURL string, r requests.Request) (notify.Alert, bool) {
	who := r.Username
	if who == "" {
		who = "Someone"
	}
	by := strings.Join(r.Authors, ", ")
	link := ""
	if publicURL != "" {
		link = publicURL + "/#/requests"
	}
	switch r.Status {
	case requests.Pending:
		body := who + " requested " + r.Title + " by " + by
		if r.AddVersion && len(r.Narrators) > 0 {
			body += ", read by " + r.Narrators[0] + " (another version of a book you have)"
		}
		body += "."
		if r.Note != "" {
			body += " Note: “" + r.Note + "”"
		}
		return notify.Alert{Event: notify.EventPending, Title: "Approval needed: " + r.Title, Body: body, URL: link}, true
	case requests.Available:
		return notify.Alert{Event: notify.EventAvailable, Title: "Added: " + r.Title, Body: r.Title + " by " + by + " is in the library.", URL: link}, true
	case requests.Failed:
		return notify.Alert{Event: notify.EventFailed, Title: "Couldn't get " + r.Title, Body: r.Detail, URL: link}, true
	}
	return notify.Alert{}, false
}
