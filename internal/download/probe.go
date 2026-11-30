package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Prober is a torrent client that can look up a magnet link's details
// (its total size) without downloading it.
type Prober interface {
	Probe(ctx context.Context, magnet string) (int64, error)
}

const probeTag = "llibro-probe"

// Probe adds the magnet to qBittorrent with "stop once metadata is
// received", waits for that metadata (fetched from peers, so through the
// client's VPN), reads the size and removes the torrent again. A torrent
// that's already in qBittorrent is only read, never touched.
func (q *qbit) Probe(ctx context.Context, magnet string) (int64, error) {
	hash := MagnetHash(magnet)
	if hash == "" {
		return 0, errors.New("couldn't tell the magnet's infohash")
	}
	if n, found, err := q.totalSize(ctx, hash); err != nil || found {
		if err == nil && n <= 0 {
			err = errors.New("already in qBittorrent, still fetching its details")
		}
		return n, err
	}

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	mw.WriteField("urls", magnet)
	mw.WriteField("tags", probeTag)
	mw.WriteField("category", q.cfg.Category)
	mw.WriteField("stopCondition", "MetadataReceived")
	mw.WriteField("addToTopOfQueue", "true")
	mw.Close()
	if err := q.ensureCategory(ctx); err != nil {
		return 0, err
	}
	if _, err := q.call(ctx, http.MethodPost, "/torrents/add", nil, &buf, mw.FormDataContentType()); err != nil {
		return 0, err
	}
	defer func() {
		// Its own context: the probe is removed even when the search gave up.
		dctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		q.Remove(dctx, hash, true)
	}()
	// Queueing limits would otherwise hold it back from fetching anything.
	q.call(ctx, http.MethodPost, "/torrents/setForceStart", url.Values{"hashes": {hash}, "value": {"true"}}, nil, "")

	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-tick.C:
		}
		if n, _, err := q.totalSize(ctx, hash); err == nil && n > 0 {
			return n, nil
		}
	}
}

// totalSize is a torrent's full size as qBittorrent knows it (0 or less
// until it has the metadata); found says whether qBittorrent has it at all.
func (q *qbit) totalSize(ctx context.Context, hash string) (int64, bool, error) {
	b, err := q.call(ctx, http.MethodGet, "/torrents/info?hashes="+url.QueryEscape(hash), nil, nil, "")
	if err != nil {
		return 0, false, err
	}
	var ts []struct {
		TotalSize int64 `json:"total_size"`
		Size      int64 `json:"size"`
	}
	if err := json.Unmarshal(b, &ts); err != nil {
		return 0, false, err
	}
	if len(ts) == 0 {
		return 0, false, nil
	}
	return max(ts[0].TotalSize, ts[0].Size), true, nil
}

// Sizer looks up magnet sizes through the first enabled torrent client,
// remembering each answer by infohash. A healthy torrent answers in a
// second or two; one with no seeds never does, so a lookup gives up after
// 20 seconds and that magnet isn't tried again for an hour.
type Sizer struct {
	Clients *Store

	mu    sync.Mutex
	sizes map[string]int64
	dead  map[string]time.Time
}

// ErrNoPeers means no peer sent the torrent's details in time.
var ErrNoPeers = errors.New("no peers sent the torrent's details")

// MagnetSize returns the size of the torrent a magnet link points to.
func (s *Sizer) MagnetSize(ctx context.Context, magnet string) (int64, error) {
	hash := MagnetHash(magnet)
	if hash == "" {
		return 0, errors.New("couldn't tell the magnet's infohash")
	}
	s.mu.Lock()
	n, ok := s.sizes[hash]
	deadAt, dead := s.dead[hash]
	s.mu.Unlock()
	if ok {
		return n, nil
	}
	if dead && time.Since(deadAt) < time.Hour {
		return 0, ErrNoPeers
	}
	cfg, err := s.Clients.For(ctx, "torrent")
	if err != nil {
		return 0, err
	}
	cl, _, err := s.Clients.Client(ctx, cfg.ID)
	if err != nil {
		return 0, err
	}
	p, ok := cl.(Prober)
	if !ok {
		return 0, errors.New("this torrent client can't look up magnets")
	}
	pctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	n, err = p.Probe(pctx, magnet)
	if err != nil {
		// Our own limit ran out, not the caller's: nobody had it.
		if pctx.Err() != nil && ctx.Err() == nil {
			s.mu.Lock()
			if s.dead == nil {
				s.dead = map[string]time.Time{}
			}
			s.dead[hash] = time.Now()
			s.mu.Unlock()
			return 0, ErrNoPeers
		}
		return 0, err
	}
	s.mu.Lock()
	if s.sizes == nil {
		s.sizes = map[string]int64{}
	}
	s.sizes[hash] = n
	s.mu.Unlock()
	return n, nil
}
