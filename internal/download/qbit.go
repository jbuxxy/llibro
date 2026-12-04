package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"time"
)

type qbit struct {
	cfg        Config
	http       *http.Client
	mu         sync.Mutex
	loggedIn   bool
	skipOrigin bool // Referer/Origin didn't match the host qBittorrent saw
	catOK      bool // the category exists (checked once)
}

// errCrossSite is a login rejected before credentials were checked.
// qBittorrent 5 compares Origin/Referer to the Host it received; a reverse
// proxy that rewrites Host makes a correct Referer look like a different site.
var errCrossSite = errors.New("qBittorrent rejected the request before checking the password")

func newQbit(c Config) *qbit {
	jar, _ := cookiejar.New(nil)
	return &qbit{cfg: c, http: &http.Client{Timeout: 30 * time.Second, Jar: jar}}
}

// call runs an API request, logging in first (and once more on 403) when a
// username is configured. Without one, qBittorrent must allow this network
// to skip authentication.
func (q *qbit) call(ctx context.Context, method, path string, form url.Values, body io.Reader, ctype string) ([]byte, error) {
	for attempt := 0; attempt < 2; attempt++ {
		if q.cfg.Username != "" {
			if err := q.login(ctx, attempt > 0); err != nil {
				return nil, err
			}
		}
		var rdr io.Reader
		switch {
		case body != nil:
			rdr = body
		case form != nil:
			rdr = strings.NewReader(form.Encode())
			ctype = "application/x-www-form-urlencoded"
		}
		req, err := http.NewRequestWithContext(ctx, method, q.cfg.URL+"/api/v2"+path, rdr)
		if err != nil {
			return nil, err
		}
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		q.mu.Lock()
		skipOrigin := q.skipOrigin
		q.mu.Unlock()
		if !skipOrigin {
			setOrigin(req, q.cfg.URL)
		}
		res, err := q.http.Do(req)
		if err != nil {
			return nil, fmt.Errorf("qBittorrent: %w", err)
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
		res.Body.Close()
		if res.StatusCode == http.StatusForbidden && attempt == 0 {
			// Session expired, or the proxy rewrote Host so Referer no longer
			// matches. The next try logs in again and omits Origin/Referer,
			// which qBittorrent accepts.
			q.mu.Lock()
			q.skipOrigin = true
			q.loggedIn = false
			q.mu.Unlock()
			continue
		}
		if res.StatusCode == http.StatusForbidden {
			return nil, errors.New("qBittorrent refused the request: add a username and password, or allow this network to skip authentication")
		}
		if res.StatusCode/100 != 2 {
			return nil, fmt.Errorf("qBittorrent %s: %s %s", path, res.Status, strings.TrimSpace(string(b)))
		}
		return b, nil
	}
	return nil, errors.New("qBittorrent: not authorized")
}

func (q *qbit) login(ctx context.Context, force bool) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.loggedIn && !force {
		return nil
	}
	err := q.postLogin(ctx, !q.skipOrigin)
	if errors.Is(err, errCrossSite) && !q.skipOrigin {
		q.skipOrigin = true
		err = q.postLogin(ctx, false)
	}
	if err != nil {
		q.loggedIn = false
		if errors.Is(err, errCrossSite) {
			return errors.New("qBittorrent refused the login. Check the username and password, and that this URL's host is allowed.")
		}
		return err
	}
	q.loggedIn = true
	return nil
}

func (q *qbit) postLogin(ctx context.Context, origin bool) error {
	form := url.Values{"username": {q.cfg.Username}, "password": {q.cfg.Password}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, q.cfg.URL+"/api/v2/auth/login", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if origin {
		setOrigin(req, q.cfg.URL)
	}
	res, err := q.http.Do(req)
	if err != nil {
		return fmt.Errorf("qBittorrent: %w", err)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1024))
	res.Body.Close()
	return loginError(res.StatusCode, string(b))
}

// setOrigin stamps the configured WebUI origin. qBittorrent compares it to
// the Host header it actually received.
func setOrigin(req *http.Request, raw string) {
	origin := originOf(raw)
	req.Header.Set("Origin", origin)
	req.Header.Set("Referer", origin+"/")
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	return u.Scheme + "://" + u.Host
}

func loginError(status int, body string) error {
	b := strings.TrimSpace(body)
	switch {
	case status == http.StatusOK && b == "Ok.":
		return nil
	case b == "Fails.":
		return errors.New("qBittorrent: wrong username or password")
	case strings.Contains(strings.ToLower(b), "banned"):
		return errors.New("qBittorrent: " + b)
	case status == http.StatusForbidden:
		return errCrossSite
	default:
		if b == "" {
			b = http.StatusText(status)
		}
		return fmt.Errorf("qBittorrent: login failed (%s)", b)
	}
}

func (q *qbit) Test(ctx context.Context) error {
	if _, err := q.call(ctx, http.MethodGet, "/app/version", nil, nil, ""); err != nil {
		return err
	}
	return q.ensureCategory(ctx)
}

func (q *qbit) ensureCategory(ctx context.Context) error {
	q.mu.Lock()
	ok := q.catOK
	q.mu.Unlock()
	if ok {
		return nil
	}
	if err := q.makeCategory(ctx); err != nil {
		return err
	}
	q.mu.Lock()
	q.catOK = true
	q.mu.Unlock()
	return nil
}

func (q *qbit) makeCategory(ctx context.Context) error {
	b, err := q.call(ctx, http.MethodGet, "/torrents/categories", nil, nil, "")
	if err != nil {
		return err
	}
	var cats map[string]any
	json.Unmarshal(b, &cats)
	if _, ok := cats[q.cfg.Category]; ok {
		return nil
	}
	_, err = q.call(ctx, http.MethodPost, "/torrents/createCategory", url.Values{"category": {q.cfg.Category}, "savePath": {""}}, nil, "")
	return err
}

func (q *qbit) Add(ctx context.Context, it Item) (string, error) {
	if err := q.ensureCategory(ctx); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("category", q.cfg.Category)
	mw.WriteField("tags", "llibro")
	hash := ""
	switch {
	case len(it.Torrent) > 0:
		h, err := InfoHash(it.Torrent)
		if err != nil {
			return "", err
		}
		hash = h
		fw, _ := mw.CreateFormFile("torrents", "release.torrent")
		fw.Write(it.Torrent)
	case it.Magnet != "":
		hash = MagnetHash(it.Magnet)
		mw.WriteField("urls", it.Magnet)
	default:
		return "", errors.New("nothing to add")
	}
	if hash == "" {
		return "", errors.New("couldn't tell the torrent's infohash")
	}
	mw.Close()
	b, err := q.call(ctx, http.MethodPost, "/torrents/add", nil, &buf, mw.FormDataContentType())
	if err != nil {
		return "", err
	}
	if s := strings.TrimSpace(string(b)); s == "Fails." {
		return "", errors.New("qBittorrent rejected the torrent (already added?)")
	}
	return hash, nil
}

func (q *qbit) States(ctx context.Context, refs []string) (map[string]State, error) {
	out := map[string]State{}
	if len(refs) == 0 {
		return out, nil
	}
	b, err := q.call(ctx, http.MethodGet, "/torrents/info?hashes="+url.QueryEscape(strings.Join(refs, "|")), nil, nil, "")
	if err != nil {
		return nil, err
	}
	var ts []struct {
		Hash        string  `json:"hash"`
		State       string  `json:"state"`
		Progress    float64 `json:"progress"`
		Size        int64   `json:"size"`
		NumSeeds    int     `json:"num_seeds"`
		NumComplete int     `json:"num_complete"`
		ETA         int     `json:"eta"`
		ContentPath string  `json:"content_path"`
	}
	if err := json.Unmarshal(b, &ts); err != nil {
		return nil, err
	}
	for _, t := range ts {
		st := State{Progress: t.Progress, Path: t.ContentPath}
		switch t.State {
		case "uploading", "stalledUP", "pausedUP", "stoppedUP", "queuedUP", "forcedUP", "checkingUP":
			st.Status = Completed
		case "stalledDL":
			st.Status = Stalled
		case "pausedDL", "stoppedDL":
			st.Status = Paused
		case "queuedDL", "checkingDL", "checkingResumeData", "allocating":
			st.Status = Queued
		case "error", "missingFiles":
			st.Status, st.Error = Failed, "qBittorrent reports "+t.State
		default: // downloading, metaDL, forcedDL, moving
			st.Status = Downloading
		}
		if st.Status != Completed && t.Progress >= 1 {
			st.Status = Completed
		}
		out[t.Hash] = st
	}
	for _, r := range refs {
		if _, ok := out[r]; !ok {
			out[r] = State{Status: Missing}
		}
	}
	return out, nil
}

func (q *qbit) Remove(ctx context.Context, ref string, deleteFiles bool) error {
	_, err := q.call(ctx, http.MethodPost, "/torrents/delete", url.Values{"hashes": {ref}, "deleteFiles": {fmt.Sprint(deleteFiles)}}, nil, "")
	return err
}
