// Package plex talks to plex.tv for sign-in (the PIN flow Seerr and DJ Llama
// use) and to work out which servers an account owns or can reach.
package plex

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/httpx"
)

const (
	clientID = "llibro"
	product  = "Llibro"
)

type Client struct {
	Base    string // https://plex.tv
	AuthApp string // https://app.plex.tv/auth
	HTTP    *http.Client
}

func New() *Client {
	return &Client{Base: "https://plex.tv", AuthApp: "https://app.plex.tv/auth", HTTP: &http.Client{Timeout: 10 * time.Second}}
}

func (c *Client) do(ctx context.Context, method, path, token string, out any) error {
	return c.request(ctx, method, c.Base+path, token, out)
}

// ServerGet calls a Plex Media Server (base is its URL, e.g. from
// BestConnection). out may be nil to discard the body.
func (c *Client) ServerGet(ctx context.Context, base, path, token string, out any) error {
	return c.request(ctx, http.MethodGet, strings.TrimRight(base, "/")+path, token, out)
}

func (c *Client) request(ctx context.Context, method, u, token string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Plex-Client-Identifier", clientID)
	req.Header.Set("X-Plex-Product", product)
	if token != "" {
		req.Header.Set("X-Plex-Token", token)
	}
	res, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("plex: %w", httpx.Redact(err))
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 300))
		return fmt.Errorf("plex %s: %s %s", strings.SplitN(req.URL.Path, "?", 2)[0], res.Status, strings.TrimSpace(string(b)))
	}
	if out == nil {
		io.Copy(io.Discard, res.Body)
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, 8<<20)).Decode(out)
}

type Pin struct {
	ID   int64  `json:"id"`
	Code string `json:"code"`
}

// CreatePin starts a sign-in with a long code, for Plex's sign-in page.
func (c *Client) CreatePin(ctx context.Context) (Pin, error) {
	var p Pin
	err := c.do(ctx, http.MethodPost, "/api/v2/pins?strong=true", "", &p)
	return p, err
}

// CreateLinkPin starts one with a 4-character code to type at plex.tv/link.
func (c *Client) CreateLinkPin(ctx context.Context) (Pin, error) {
	var p Pin
	err := c.do(ctx, http.MethodPost, "/api/v2/pins", "", &p)
	return p, err
}

// AuthURL is the app.plex.tv page the user signs in on; Plex sends the
// browser to forwardURL afterwards ("": it stays on Plex, for a phone that
// scanned the QR code).
func (c *Client) AuthURL(code, forwardURL string) string {
	q := url.Values{
		"clientID":                 {clientID},
		"code":                     {code},
		"context[device][product]": {product},
	}
	if forwardURL != "" {
		q.Set("forwardUrl", forwardURL)
	}
	return c.AuthApp + "#?" + q.Encode()
}

// CheckPin returns the account token once the user has signed in, "" before.
func (c *Client) CheckPin(ctx context.Context, id int64) (string, error) {
	var r struct {
		AuthToken *string `json:"authToken"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v2/pins/"+strconv.FormatInt(id, 10), "", &r); err != nil {
		return "", err
	}
	if r.AuthToken == nil {
		return "", nil
	}
	return *r.AuthToken, nil
}

type Account struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Email    string `json:"email"`
	Thumb    string `json:"thumb"`
}

func (c *Client) Account(ctx context.Context, token string) (Account, error) {
	var a Account
	err := c.do(ctx, http.MethodGet, "/api/v2/user", token, &a)
	return a, err
}

// Server is a Plex Media Server the account can reach.
type Server struct {
	Name        string       `json:"name"`
	MachineID   string       `json:"machineId"`
	Owned       bool         `json:"owned"`
	AccessToken string       `json:"-"`
	Connections []Connection `json:"-"`
}

type Connection struct {
	URI   string `json:"uri"`
	Local bool   `json:"local"`
	Relay bool   `json:"relay"`
}

// Servers lists the servers this account owns or has been shared.
func (c *Client) Servers(ctx context.Context, token string) ([]Server, error) {
	var rs []struct {
		Name             string       `json:"name"`
		Provides         string       `json:"provides"`
		Owned            bool         `json:"owned"`
		ClientIdentifier string       `json:"clientIdentifier"`
		AccessToken      string       `json:"accessToken"`
		Connections      []Connection `json:"connections"`
	}
	if err := c.do(ctx, http.MethodGet, "/api/v2/resources?includeHttps=1&includeRelay=1", token, &rs); err != nil {
		return nil, err
	}
	var out []Server
	for _, r := range rs {
		if !hasWord(r.Provides, "server") {
			continue
		}
		out = append(out, Server{Name: r.Name, MachineID: r.ClientIdentifier, Owned: r.Owned, AccessToken: r.AccessToken, Connections: r.Connections})
	}
	return out, nil
}

func hasWord(csv, w string) bool {
	for _, p := range strings.Split(csv, ",") {
		if strings.TrimSpace(p) == w {
			return true
		}
	}
	return false
}

// BestConnection returns the first connection that answers, preferring local,
// then direct remote, then Plex's relay.
func (c *Client) BestConnection(ctx context.Context, s Server) (string, error) {
	rank := func(x Connection) int {
		switch {
		case x.Local:
			return 0
		case x.Relay:
			return 2
		}
		return 1
	}
	conns := append([]Connection(nil), s.Connections...)
	for i := 1; i < len(conns); i++ { // tiny insertion sort, stable
		for j := i; j > 0 && rank(conns[j]) < rank(conns[j-1]); j-- {
			conns[j], conns[j-1] = conns[j-1], conns[j]
		}
	}
	probe := &http.Client{Timeout: 4 * time.Second}
	for _, conn := range conns {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, conn.URI+"/identity", nil)
		if err != nil {
			continue
		}
		req.Header.Set("X-Plex-Token", s.AccessToken)
		res, err := probe.Do(req)
		if err != nil {
			continue
		}
		res.Body.Close()
		if res.StatusCode == http.StatusOK {
			return conn.URI, nil
		}
	}
	return "", fmt.Errorf("no reachable connection to %s", s.Name)
}
