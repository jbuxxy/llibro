package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/store"
)

const (
	sessionCookie = "llibro_session"
	sessionTTL    = 30 * 24 * time.Hour
	// A session is pushed forward at most once a day, not on every request.
	renewAfter = 24 * time.Hour
)

func nowText() string { return time.Now().UTC().Format(time.RFC3339) }

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// startSession signs the user in on this browser.
func (s *Service) startSession(w http.ResponseWriter, r *http.Request, userID int64) error {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	tok := base64.RawURLEncoding.EncodeToString(b)
	now := time.Now()
	ua := r.UserAgent()
	if len(ua) > 200 {
		ua = ua[:200]
	}
	if _, err := s.DB.Exec(r.Context(), "INSERT INTO sessions (token_hash, user_id, created_at, expires_at, user_agent) VALUES (?, ?, ?, ?, ?)",
		hashToken(tok), userID, now.Unix(), now.Add(sessionTTL).Unix(), ua); err != nil {
		return err
	}
	s.setCookie(w, r, sessionCookie, tok, "/", int(sessionTTL.Seconds()))
	return nil
}

func (s *Service) endSession(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.DB.Exec(r.Context(), "DELETE FROM sessions WHERE token_hash = ?", hashToken(c.Value))
	}
	s.clearCookie(w, r, sessionCookie, "/")
}

// sessionUser returns the signed-in user, or false.
func (s *Service) sessionUser(r *http.Request) (User, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return User{}, false
	}
	ctx := r.Context()
	h := hashToken(c.Value)
	var expires int64
	u, err := scanUser(s.DB.QueryRow(ctx, "SELECT "+userColsU+", s.expires_at FROM sessions s JOIN users u ON u.id = s.user_id WHERE s.token_hash = ?", h), &expires)
	if err != nil {
		return User{}, false
	}
	now := time.Now()
	if now.Unix() >= expires {
		s.DB.Exec(ctx, "DELETE FROM sessions WHERE token_hash = ?", h)
		return User{}, false
	}
	if u.Disabled {
		return User{}, false
	}
	if time.Unix(expires, 0).Sub(now) < sessionTTL-renewAfter {
		s.DB.Exec(ctx, "UPDATE sessions SET expires_at = ? WHERE token_hash = ?", now.Add(sessionTTL).Unix(), h)
	}
	return u, true
}

// PurgeExpired deletes old sessions (called now and then).
func PurgeExpired(ctx context.Context, db *store.DB) {
	db.Exec(ctx, "DELETE FROM sessions WHERE expires_at < ?", time.Now().Unix())
}

// setCookie and clearCookie are the only places cookies are made, so set
// and clear always match (HttpOnly, SameSite=Lax, Secure when on https).
func (s *Service) setCookie(w http.ResponseWriter, r *http.Request, name, value, path string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: name, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: s.secure(r)})
}

func (s *Service) clearCookie(w http.ResponseWriter, r *http.Request, name, path string) {
	s.setCookie(w, r, name, "", path, -1)
}

func (s *Service) publicURL() string {
	if s.PublicURL == nil {
		return ""
	}
	return s.PublicURL()
}

// secure decides the cookie Secure flag: on when the public URL is https or
// the request arrived over https (directly or via the reverse proxy).
func (s *Service) secure(r *http.Request) bool {
	if strings.HasPrefix(s.publicURL(), "https://") {
		return true
	}
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// origin is where the browser reaches llibro, for Plex's return link.
func (s *Service) origin(r *http.Request) string {
	if u := s.publicURL(); u != "" {
		return u
	}
	scheme := "http"
	if s.secure(r) {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// sameOrigin rejects cross-site state-changing requests (CSRF). SameSite=Lax
// cookies already stop most; this also covers older browsers.
func (s *Service) sameOrigin(r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		// Not a browser form/fetch from another site (curl, same-origin
		// navigations in some browsers): fall back to Referer when present.
		ref := r.Header.Get("Referer")
		if ref == "" {
			return true
		}
		u, err := url.Parse(ref)
		if err != nil {
			return false
		}
		o = u.Scheme + "://" + u.Host
	}
	if u := s.publicURL(); u != "" && strings.EqualFold(o, u) {
		return true
	}
	u, err := url.Parse(o)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}
