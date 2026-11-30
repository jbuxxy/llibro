package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/httpx"
	"github.com/jbuxxy/llibro/internal/settings"
)

// Alert events.
const (
	EventPending   = "pending"   // a request waits for approval
	EventAvailable = "available" // a book was added to the library
	EventFailed    = "failed"    // a request gave up
	EventDecision  = "decision"  // a download needs a keep-or-delete answer
)

var AllEvents = []string{EventPending, EventAvailable, EventFailed, EventDecision}

// AlertSettings are stored under "notifications". Secrets are sealed.
type AlertSettings struct {
	NtfyURL        string `json:"ntfyUrl"`        // https://ntfy.sh/my-topic or a self-hosted topic URL
	NtfyToken      string `json:"ntfyToken"`      // optional access token (sealed)
	DiscordWebhook string `json:"discordWebhook"` // sealed
	// Pushover: the application's API token and the user (or group) key to
	// deliver to. Both sealed; both needed.
	PushoverToken string `json:"pushoverToken"`
	PushoverUser  string `json:"pushoverUser"`
	// Telegram: a bot's token (sealed) and the chat it posts to.
	TelegramToken string `json:"telegramToken"`
	TelegramChat  string `json:"telegramChat"`
	// Gotify: the server's address and an application token (sealed).
	GotifyURL   string `json:"gotifyUrl"`
	GotifyToken string `json:"gotifyToken"`
	// Webhook: any address that takes a JSON POST (Home Assistant, n8n,
	// Apprise…). Sealed, since such addresses often carry a key.
	WebhookURL string `json:"webhookUrl"`
	// Slack: an incoming webhook (sealed).
	SlackWebhook string `json:"slackWebhook"`
	// Matrix: homeserver, a bot account's access token (sealed), the room.
	MatrixURL   string `json:"matrixUrl"`
	MatrixToken string `json:"matrixToken"`
	MatrixRoom  string `json:"matrixRoom"`
	// Email over SMTP. Security is "starttls" (587), "tls" (465) or "none".
	SMTPHost     string   `json:"smtpHost"`
	SMTPPort     int      `json:"smtpPort"`
	SMTPSecurity string   `json:"smtpSecurity"`
	SMTPUser     string   `json:"smtpUser"`
	SMTPPassword string   `json:"smtpPassword"` // sealed
	EmailFrom    string   `json:"emailFrom"`
	EmailTo      string   `json:"emailTo"` // one or more, comma-separated
	Events       []string `json:"events"`
}

// Services, as the settings page and Send Test name them.
const (
	ServiceNtfy     = "ntfy"
	ServiceDiscord  = "discord"
	ServicePushover = "pushover"
	ServiceTelegram = "telegram"
	ServiceGotify   = "gotify"
	ServiceWebhook  = "webhook"
	ServiceSlack    = "slack"
	ServiceMatrix   = "matrix"
	ServiceEmail    = "email"
)

// Configured lists the services that are set up.
func (a AlertSettings) Configured() []string {
	var out []string
	for _, x := range []struct {
		name string
		on   bool
	}{
		{ServiceNtfy, a.NtfyURL != ""},
		{ServiceDiscord, a.DiscordWebhook != ""},
		{ServicePushover, a.PushoverToken != "" && a.PushoverUser != ""},
		{ServiceTelegram, a.TelegramToken != "" && a.TelegramChat != ""},
		{ServiceGotify, a.GotifyURL != "" && a.GotifyToken != ""},
		{ServiceWebhook, a.WebhookURL != ""},
		{ServiceSlack, a.SlackWebhook != ""},
		{ServiceMatrix, a.MatrixURL != "" && a.MatrixToken != "" && a.MatrixRoom != ""},
		{ServiceEmail, a.SMTPHost != "" && a.EmailFrom != "" && a.EmailTo != ""},
	} {
		if x.on {
			out = append(out, x.name)
		}
	}
	return out
}

// Clear says which saved secrets to remove (a blank field keeps them).
type Clear struct {
	NtfyToken bool `json:"clearToken"`
	Discord   bool `json:"clearDiscord"`
	Pushover  bool `json:"clearPushover"`
	Telegram  bool `json:"clearTelegram"`
	Gotify    bool `json:"clearGotify"`
	Webhook   bool `json:"clearWebhook"`
	Slack     bool `json:"clearSlack"`
	Matrix    bool `json:"clearMatrix"`
	Email     bool `json:"clearEmail"`
}

// sealed are the secret fields, sealed at rest.
func (a *AlertSettings) sealed() []*string {
	return []*string{&a.NtfyToken, &a.DiscordWebhook, &a.PushoverToken, &a.PushoverUser, &a.TelegramToken, &a.GotifyToken, &a.WebhookURL,
		&a.SlackWebhook, &a.MatrixToken, &a.SMTPPassword}
}

func (a AlertSettings) wants(event string) bool { return slices.Contains(a.Events, event) }

// Alert is one message.
type Alert struct {
	Event string
	Title string
	Body  string
	URL   string // where to look (llibro page), optional
}

// LoadAlerts reads the settings with secrets opened.
func (n *Notifier) LoadAlerts(ctx context.Context) (AlertSettings, error) {
	a := AlertSettings{Events: AllEvents}
	if _, err := settings.Get(ctx, n.DB, "notifications", &a); err != nil {
		return a, err
	}
	var err error
	if a.NtfyToken, err = n.Box.Open(a.NtfyToken); err != nil {
		return a, err
	}
	for _, f := range a.sealed() {
		if f == &a.NtfyToken {
			continue // opened above
		}
		if *f, err = n.Box.Open(*f); err != nil {
			return a, err
		}
	}
	return a, nil
}

// SaveAlerts stores settings. A blank secret keeps the saved one, unless the
// matching clear flag is set.
func (n *Notifier) SaveAlerts(ctx context.Context, a AlertSettings, clear Clear) error {
	a.NtfyURL = strings.TrimSpace(a.NtfyURL)
	if a.NtfyURL != "" && !isHTTP(a.NtfyURL) {
		return errors.New("the ntfy address must start with http:// or https://")
	}
	if a.DiscordWebhook != "" && !strings.HasPrefix(a.DiscordWebhook, "https://") {
		return errors.New("the Discord webhook must be an https:// address")
	}
	var events []string
	for _, e := range a.Events {
		if slices.Contains(AllEvents, e) && !slices.Contains(events, e) {
			events = append(events, e)
		}
	}
	a.Events = events
	old, err := n.LoadAlerts(ctx)
	if err != nil {
		return err
	}
	if a.NtfyToken == "" && !clear.NtfyToken {
		a.NtfyToken = old.NtfyToken
	}
	if a.DiscordWebhook == "" && !clear.Discord {
		a.DiscordWebhook = old.DiscordWebhook
	}
	a.PushoverToken, a.PushoverUser = strings.TrimSpace(a.PushoverToken), strings.TrimSpace(a.PushoverUser)
	if clear.Pushover {
		a.PushoverToken, a.PushoverUser = "", ""
	} else {
		if a.PushoverToken == "" {
			a.PushoverToken = old.PushoverToken
		}
		if a.PushoverUser == "" {
			a.PushoverUser = old.PushoverUser
		}
	}
	for _, k := range []string{a.PushoverToken, a.PushoverUser} {
		if k != "" && !pushoverKey.MatchString(k) {
			return errors.New("Pushover keys are 30 letters and numbers; check the application token and user key")
		}
	}
	if (a.PushoverToken == "") != (a.PushoverUser == "") {
		return errors.New("Pushover needs both the application's API token and your user key")
	}

	// Telegram: the chat isn't secret, so it's saved as typed (blank = off).
	a.TelegramToken, a.TelegramChat = strings.TrimSpace(a.TelegramToken), strings.TrimSpace(a.TelegramChat)
	if clear.Telegram {
		a.TelegramToken, a.TelegramChat = "", ""
	} else if a.TelegramToken == "" {
		a.TelegramToken = old.TelegramToken
	}
	if a.TelegramToken != "" && !telegramToken.MatchString(a.TelegramToken) {
		return errors.New("that doesn't look like a Telegram bot token (from @BotFather, like 123456:ABC-…)")
	}
	if a.TelegramChat != "" && !telegramChat.MatchString(a.TelegramChat) {
		return errors.New("the Telegram chat is a number (like 123456789 or -100…) or a @channelname")
	}
	if (a.TelegramToken == "") != (a.TelegramChat == "") {
		return errors.New("Telegram needs both the bot token and the chat ID")
	}

	// Gotify.
	a.GotifyURL, a.GotifyToken = strings.TrimRight(strings.TrimSpace(a.GotifyURL), "/"), strings.TrimSpace(a.GotifyToken)
	if clear.Gotify {
		a.GotifyURL, a.GotifyToken = "", ""
	} else if a.GotifyToken == "" {
		a.GotifyToken = old.GotifyToken
	}
	if a.GotifyURL != "" && !isHTTP(a.GotifyURL) {
		return errors.New("the Gotify address must start with http:// or https://")
	}
	if (a.GotifyURL == "") != (a.GotifyToken == "") {
		return errors.New("Gotify needs both the server address and an application token")
	}

	// Webhook.
	a.WebhookURL = strings.TrimSpace(a.WebhookURL)
	if clear.Webhook {
		a.WebhookURL = ""
	} else if a.WebhookURL == "" {
		a.WebhookURL = old.WebhookURL
	}
	if a.WebhookURL != "" && !isHTTP(a.WebhookURL) {
		return errors.New("the webhook address must start with http:// or https://")
	}

	if err := a.checkMore(old, clear); err != nil {
		return err
	}

	for _, f := range a.sealed() {
		if *f, err = n.Box.Seal(*f); err != nil {
			return err
		}
	}
	return settings.Set(ctx, n.DB, "notifications", a)
}

// Send delivers an alert to every configured service that wants its event.
// Errors are returned joined (callers usually just log them).
func (n *Notifier) Send(ctx context.Context, al Alert) error {
	return n.SendTo(ctx, al, "")
}

var senders = map[string]func(context.Context, AlertSettings, Alert) error{
	ServiceNtfy: sendNtfy, ServiceDiscord: sendDiscord, ServicePushover: sendPushover,
	ServiceTelegram: sendTelegram, ServiceGotify: sendGotify, ServiceWebhook: sendWebhook,
	ServiceSlack: sendSlack, ServiceMatrix: sendMatrix, ServiceEmail: sendEmail,
}

// SendTo is Send limited to one service ("" = all of them); Send Test uses
// it to try the service on screen. An unset service is an error.
func (n *Notifier) SendTo(ctx context.Context, al Alert, only string) error {
	a, err := n.LoadAlerts(ctx)
	if err != nil {
		return err
	}
	if al.Event != "test" && !a.wants(al.Event) {
		return nil
	}
	on := a.Configured()
	if only != "" {
		if !slices.Contains(on, only) {
			return errors.New("save it first: it isn't set up yet")
		}
		on = []string{only}
	}
	var errs []error
	for _, name := range on {
		errs = append(errs, senders[name](ctx, a, al))
	}
	return errors.Join(errs...)
}

func isHTTP(u string) bool {
	return strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")
}

var alertHTTP = &http.Client{Timeout: 15 * time.Second}

func post(ctx context.Context, u string, body []byte, header map[string]string) error {
	return send(ctx, http.MethodPost, u, body, header)
}

func send(ctx context.Context, method, u string, body []byte, header map[string]string) error {
	req, err := http.NewRequestWithContext(ctx, method, u, bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	res, err := alertHTTP.Do(req)
	if err != nil {
		return httpx.Redact(err)
	}
	defer res.Body.Close()
	io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s", hostOf(u), res.Status)
	}
	return nil
}

func hostOf(u string) string {
	u = strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	host, _, _ := strings.Cut(u, "/")
	return host
}

var ntfyTags = map[string]string{EventDecision: "question", EventPending: "hourglass_flowing_sand", EventAvailable: "books", EventFailed: "warning", "test": "llama"}

func sendNtfy(ctx context.Context, a AlertSettings, al Alert) error {
	h := map[string]string{"Title": al.Title, "Tags": ntfyTags[al.Event]}
	if al.URL != "" {
		h["Click"] = al.URL
	}
	if a.NtfyToken != "" {
		h["Authorization"] = "Bearer " + a.NtfyToken
	}
	return post(ctx, a.NtfyURL, []byte(al.Body), h)
}

var discordColors = map[string]int{EventDecision: 0xFBBF24, EventPending: 0xFBBF24, EventAvailable: 0x10B981, EventFailed: 0xEF4444, "test": 0xF59E0B}

func sendDiscord(ctx context.Context, a AlertSettings, al Alert) error {
	embed := map[string]any{"title": al.Title, "description": al.Body, "color": discordColors[al.Event]}
	if al.URL != "" {
		embed["url"] = al.URL
	}
	b, _ := json.Marshal(map[string]any{"username": "Llibro", "embeds": []any{embed}})
	return post(ctx, a.DiscordWebhook, b, map[string]string{"Content-Type": "application/json"})
}

var pushoverKey = regexp.MustCompile(`^[A-Za-z0-9]{30}$`)

// pushoverURL is Pushover's message API (a variable for tests).
var pushoverURL = "https://api.pushover.net/1/messages.json"

// Pushover priorities: a request waiting on you or a failure is worth a
// normal alert; a book arriving is quiet (no sound or vibration).
var pushoverPriority = map[string]string{EventAvailable: "-1"}

func sendPushover(ctx context.Context, a AlertSettings, al Alert) error {
	form := url.Values{"token": {a.PushoverToken}, "user": {a.PushoverUser}, "title": {al.Title}, "message": {al.Body}}
	if form.Get("message") == "" {
		form.Set("message", al.Title) // Pushover refuses an empty message
	}
	if p := pushoverPriority[al.Event]; p != "" {
		form.Set("priority", p)
	}
	if al.URL != "" {
		form.Set("url", al.URL)
		form.Set("url_title", "Open Llibro")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, pushoverURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := alertHTTP.Do(req)
	if err != nil {
		return httpx.Redact(err)
	}
	defer res.Body.Close()
	// Pushover explains a refusal ("application token is invalid").
	var r struct {
		Errors []string `json:"errors"`
	}
	json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&r)
	if res.StatusCode/100 != 2 {
		if len(r.Errors) > 0 {
			return fmt.Errorf("Pushover: %s", strings.Join(r.Errors, "; "))
		}
		return fmt.Errorf("Pushover answered %s", res.Status)
	}
	return nil
}

var (
	telegramToken = regexp.MustCompile(`^\d{5,}:[A-Za-z0-9_-]{30,}$`)
	telegramChat  = regexp.MustCompile(`^(-?\d{3,}|@[A-Za-z][A-Za-z0-9_]{3,})$`)
)

// telegramAPI is Telegram's Bot API (a variable for tests).
var telegramAPI = "https://api.telegram.org"

func sendTelegram(ctx context.Context, a AlertSettings, al Alert) error {
	esc := html.EscapeString
	text := "<b>" + esc(al.Title) + "</b>"
	if al.Body != "" {
		text += "\n" + esc(al.Body)
	}
	if al.URL != "" {
		text += "\n<a href=\"" + esc(al.URL) + "\">Open Llibro</a>"
	}
	b, _ := json.Marshal(map[string]any{"chat_id": a.TelegramChat, "text": text, "parse_mode": "HTML",
		"disable_notification": al.Event == EventAvailable, "link_preview_options": map[string]bool{"is_disabled": true}})
	err := post(ctx, telegramAPI+"/bot"+a.TelegramToken+"/sendMessage", b, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		// The token is in the address: never echo it back.
		return errors.New(strings.ReplaceAll(err.Error(), a.TelegramToken, "…"))
	}
	return nil
}

// Gotify priorities: 0-3 is quiet on Android, 4-7 makes a sound.
var gotifyPriority = map[string]int{EventAvailable: 2}

func sendGotify(ctx context.Context, a AlertSettings, al Alert) error {
	p, ok := gotifyPriority[al.Event]
	if !ok {
		p = 5
	}
	msg := map[string]any{"title": al.Title, "message": al.Body, "priority": p}
	if al.URL != "" {
		msg["extras"] = map[string]any{"client::notification": map[string]any{"click": map[string]string{"url": al.URL}}}
	}
	b, _ := json.Marshal(msg)
	return post(ctx, a.GotifyURL+"/message", b, map[string]string{"Content-Type": "application/json", "X-Gotify-Key": a.GotifyToken})
}

func sendWebhook(ctx context.Context, a AlertSettings, al Alert) error {
	b, _ := json.Marshal(map[string]string{"event": al.Event, "title": al.Title, "body": al.Body, "url": al.URL, "app": "llibro"})
	err := post(ctx, a.WebhookURL, b, map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	return nil
}
