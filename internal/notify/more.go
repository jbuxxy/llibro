package notify

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Slack, Matrix and email.

// checkMore validates and fills (blank secret = keep) the Slack, Matrix and
// email settings.
func (a *AlertSettings) checkMore(old AlertSettings, clear Clear) error {
	// Slack.
	a.SlackWebhook = strings.TrimSpace(a.SlackWebhook)
	if clear.Slack {
		a.SlackWebhook = ""
	} else if a.SlackWebhook == "" {
		a.SlackWebhook = old.SlackWebhook
	}
	if a.SlackWebhook != "" && !strings.HasPrefix(a.SlackWebhook, "https://") {
		return errors.New("the Slack webhook must be an https:// address (from Slack: Incoming Webhooks)")
	}

	// Matrix.
	a.MatrixURL, a.MatrixToken, a.MatrixRoom = strings.TrimRight(strings.TrimSpace(a.MatrixURL), "/"), strings.TrimSpace(a.MatrixToken), strings.TrimSpace(a.MatrixRoom)
	if clear.Matrix {
		a.MatrixURL, a.MatrixToken, a.MatrixRoom = "", "", ""
	} else if a.MatrixToken == "" {
		a.MatrixToken = old.MatrixToken
	}
	if a.MatrixURL != "" && !isHTTP(a.MatrixURL) {
		return errors.New("the Matrix homeserver must start with http:// or https://")
	}
	if a.MatrixRoom != "" && (!strings.HasPrefix(a.MatrixRoom, "!") || !strings.Contains(a.MatrixRoom, ":")) {
		return errors.New("the Matrix room is its internal ID, like !abcdef:matrix.org (Room Settings → Advanced)")
	}
	if n := countSet(a.MatrixURL, a.MatrixToken, a.MatrixRoom); n != 0 && n != 3 {
		return errors.New("Matrix needs the homeserver, an access token and the room ID")
	}

	// Email.
	a.SMTPHost, a.SMTPUser = strings.TrimSpace(a.SMTPHost), strings.TrimSpace(a.SMTPUser)
	a.EmailFrom, a.EmailTo = strings.TrimSpace(a.EmailFrom), strings.TrimSpace(a.EmailTo)
	if clear.Email {
		a.SMTPHost, a.SMTPPort, a.SMTPSecurity, a.SMTPUser, a.SMTPPassword, a.EmailFrom, a.EmailTo = "", 0, "", "", "", "", ""
		return nil
	}
	if a.SMTPPassword == "" && a.SMTPUser != "" && a.SMTPUser == old.SMTPUser {
		a.SMTPPassword = old.SMTPPassword
	}
	if a.SMTPUser == "" {
		a.SMTPPassword = ""
	}
	if a.SMTPHost == "" && a.EmailFrom == "" && a.EmailTo == "" {
		a.SMTPPort, a.SMTPSecurity, a.SMTPUser, a.SMTPPassword = 0, "", "", ""
		return nil
	}
	if a.SMTPHost == "" || a.EmailFrom == "" || a.EmailTo == "" {
		return errors.New("email needs the mail server, a From address and who to send to")
	}
	if strings.ContainsAny(a.SMTPHost, " /:") {
		return errors.New("the mail server is a host name only, like smtp.gmail.com (the port has its own box)")
	}
	switch a.SMTPSecurity {
	case "", "starttls":
		a.SMTPSecurity = "starttls"
	case "tls", "none":
	default:
		return errors.New("unknown email security setting")
	}
	if a.SMTPPort == 0 {
		a.SMTPPort = map[string]int{"starttls": 587, "tls": 465, "none": 25}[a.SMTPSecurity]
	}
	if a.SMTPPort < 1 || a.SMTPPort > 65535 {
		return errors.New("the mail server port is a number from 1 to 65535")
	}
	if _, err := mail.ParseAddress(a.EmailFrom); err != nil {
		return errors.New("the From address doesn't look like an email address")
	}
	if _, err := mail.ParseAddressList(a.EmailTo); err != nil {
		return errors.New("send-to should be email addresses, separated by commas")
	}
	if a.SMTPUser != "" && a.SMTPPassword == "" {
		return errors.New("enter the mail server password for that user")
	}
	return nil
}

func countSet(ss ...string) int {
	n := 0
	for _, s := range ss {
		if s != "" {
			n++
		}
	}
	return n
}

// Slack's mrkdwn wants &, < and > escaped.
var slackEsc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func sendSlack(ctx context.Context, a AlertSettings, al Alert) error {
	text := "*" + slackEsc.Replace(al.Title) + "*"
	if al.Body != "" {
		text += "\n" + slackEsc.Replace(al.Body)
	}
	if al.URL != "" {
		text += "\n<" + al.URL + "|Open Llibro>"
	}
	b, _ := json.Marshal(map[string]any{"text": text, "unfurl_links": false})
	if err := post(ctx, a.SlackWebhook, b, map[string]string{"Content-Type": "application/json"}); err != nil {
		return fmt.Errorf("Slack: %w", err)
	}
	return nil
}

func sendMatrix(ctx context.Context, a AlertSettings, al Alert) error {
	plain, rich := al.Title, "<b>"+html.EscapeString(al.Title)+"</b>"
	if al.Body != "" {
		plain += "\n" + al.Body
		rich += "<br>" + html.EscapeString(al.Body)
	}
	if al.URL != "" {
		plain += "\n" + al.URL
		rich += `<br><a href="` + html.EscapeString(al.URL) + `">Open Llibro</a>`
	}
	// m.notice: a bot's message, which clients don't treat as a reply-worthy chat line.
	b, _ := json.Marshal(map[string]string{"msgtype": "m.notice", "body": plain, "format": "org.matrix.custom.html", "formatted_body": rich})
	txn := make([]byte, 8)
	rand.Read(txn)
	u := a.MatrixURL + "/_matrix/client/v3/rooms/" + url.PathEscape(a.MatrixRoom) + "/send/m.room.message/llibro-" + hex.EncodeToString(txn)
	err := send(ctx, "PUT", u, b, map[string]string{"Content-Type": "application/json", "Authorization": "Bearer " + a.MatrixToken})
	if err != nil {
		return fmt.Errorf("Matrix: %w", err)
	}
	return nil
}

// noCRLF keeps a header value on one line (no header injection).
func noCRLF(s string) string { return strings.NewReplacer("\r", " ", "\n", " ").Replace(s) }

func sendEmail(ctx context.Context, a AlertSettings, al Alert) error {
	from, _ := mail.ParseAddress(a.EmailFrom)
	to, _ := mail.ParseAddressList(a.EmailTo)
	if from == nil || len(to) == 0 {
		return errors.New("email: the addresses aren't valid")
	}
	body := al.Body
	if al.URL != "" {
		body += "\r\n\r\nOpen Llibro: " + al.URL
	}
	var rcpt []string
	var toHdr []string
	for _, t := range to {
		rcpt = append(rcpt, t.Address)
		toHdr = append(toHdr, t.String())
	}
	id := make([]byte, 12)
	rand.Read(id)
	msg := "From: " + noCRLF(from.String()) + "\r\n" +
		"To: " + noCRLF(strings.Join(toHdr, ", ")) + "\r\n" +
		"Subject: " + mime.QEncoding.Encode("utf-8", noCRLF(al.Title)) + "\r\n" +
		"Date: " + time.Now().Format(time.RFC1123Z) + "\r\n" +
		"Message-ID: <" + hex.EncodeToString(id) + "@llibro>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
		strings.ReplaceAll(strings.ReplaceAll(body, "\r\n", "\n"), "\n", "\r\n") + "\r\n"
	if err := smtpSend(ctx, a, from.Address, rcpt, []byte(msg)); err != nil {
		return fmt.Errorf("email: %w", err)
	}
	return nil
}

func smtpSend(ctx context.Context, a AlertSettings, from string, to []string, msg []byte) error {
	addr := net.JoinHostPort(a.SMTPHost, strconv.Itoa(a.SMTPPort))
	deadline := time.Now().Add(20 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	dialer := &net.Dialer{Deadline: deadline}
	var conn net.Conn
	var err error
	tlsConf := &tls.Config{ServerName: a.SMTPHost, MinVersion: tls.VersionTLS12}
	if a.SMTPSecurity == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsConf)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("couldn't reach %s: %w", addr, err)
	}
	conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, a.SMTPHost)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if a.SMTPSecurity == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("the mail server doesn't offer STARTTLS; try SSL/TLS (port 465)")
		}
		if err := c.StartTLS(tlsConf); err != nil {
			return err
		}
	}
	if a.SMTPUser != "" {
		// PlainAuth refuses to send a password unencrypted (except to localhost).
		if err := c.Auth(smtp.PlainAuth("", a.SMTPUser, a.SMTPPassword, a.SMTPHost)); err != nil {
			return fmt.Errorf("sign-in refused: %w", err)
		}
	}
	if err := c.Mail(from); err != nil {
		return err
	}
	for _, t := range to {
		if err := c.Rcpt(t); err != nil {
			return fmt.Errorf("%s refused: %w", t, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(msg); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
