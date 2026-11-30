package download

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store"
)

// Store keeps client configs; passwords and API keys are encrypted at rest.
type Store struct {
	DB  *store.DB
	Box *secret.Box

	mu      sync.Mutex
	clients map[int64]cachedClient
}

type cachedClient struct {
	cfg    Config
	client Client
}

const cols = "id, name, kind, url, username, password, api_key, category, enabled"

func (s *Store) List(ctx context.Context) ([]Config, error) {
	return s.query(ctx, "ORDER BY kind, name")
}

func (s *Store) query(ctx context.Context, where string, args ...any) ([]Config, error) {
	rows, err := s.DB.Query(ctx, "SELECT "+cols+" FROM download_clients "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Config{}
	for rows.Next() {
		var c Config
		var pw, key string
		var en int
		if err := rows.Scan(&c.ID, &c.Name, &c.Kind, &c.URL, &c.Username, &pw, &key, &c.Category, &en); err != nil {
			return nil, err
		}
		c.Enabled = en != 0
		if c.Password, err = s.Box.Open(pw); err != nil {
			return nil, err
		}
		if c.APIKey, err = s.Box.Open(key); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) Get(ctx context.Context, id int64) (Config, error) {
	cs, err := s.query(ctx, "WHERE id = ?", id)
	if err != nil {
		return Config{}, err
	}
	if len(cs) == 0 {
		return Config{}, ErrNoClient
	}
	return cs[0], nil
}

// For returns the first enabled client for a protocol (torrent | usenet).
func (s *Store) For(ctx context.Context, protocol string) (Config, error) {
	kind := "qbittorrent"
	if protocol == "usenet" {
		kind = "sabnzbd"
	}
	cs, err := s.query(ctx, "WHERE enabled = 1 AND kind = ? ORDER BY id LIMIT 1", kind)
	if err != nil {
		return Config{}, err
	}
	if len(cs) == 0 {
		return Config{}, ErrNoClient
	}
	return cs[0], nil
}

// Client returns a ready client for a config id. Clients are kept between
// calls (qBittorrent stays logged in, connections are reused) and rebuilt
// when the config is saved or removed.
func (s *Store) Client(ctx context.Context, id int64) (Client, Config, error) {
	s.mu.Lock()
	c, ok := s.clients[id]
	s.mu.Unlock()
	if ok {
		return c.client, c.cfg, nil
	}
	cfg, err := s.Get(ctx, id)
	if err != nil {
		return nil, cfg, err
	}
	cl, err := New(cfg)
	if err != nil {
		return nil, cfg, err
	}
	s.mu.Lock()
	if s.clients == nil {
		s.clients = map[int64]cachedClient{}
	}
	s.clients[id] = cachedClient{cfg, cl}
	s.mu.Unlock()
	return cl, cfg, nil
}

// Remove takes a download out of its client.
func (s *Store) Remove(ctx context.Context, clientID int64, ref string, deleteFiles bool) error {
	c, _, err := s.Client(ctx, clientID)
	if err != nil {
		return err
	}
	return c.Remove(ctx, ref, deleteFiles)
}

func (s *Store) forget(id int64) {
	s.mu.Lock()
	delete(s.clients, id)
	s.mu.Unlock()
}

var ErrNoClient = errors.New("no download client for this kind of release")

func Validate(c *Config) error {
	c.Name = strings.TrimSpace(c.Name)
	c.URL = strings.TrimRight(strings.TrimSpace(c.URL), "/")
	c.Category = strings.TrimSpace(c.Category)
	if c.Category == "" {
		c.Category = "llibro"
	}
	if c.Kind != "qbittorrent" && c.Kind != "sabnzbd" {
		return errors.New("type must be qBittorrent or SABnzbd")
	}
	if !strings.HasPrefix(c.URL, "http://") && !strings.HasPrefix(c.URL, "https://") {
		return errors.New("URL must start with http:// or https://")
	}
	if c.Name == "" {
		c.Name = map[string]string{"qbittorrent": "qBittorrent", "sabnzbd": "SABnzbd"}[c.Kind]
	}
	return nil
}

// WithStoredSecrets fills blank password/API key from the saved config, so
// forms can leave secrets unchanged without the browser ever seeing them.
func (s *Store) WithStoredSecrets(ctx context.Context, c Config) (Config, error) {
	if c.ID == 0 {
		return c, nil
	}
	old, err := s.Get(ctx, c.ID)
	if err != nil {
		return c, err
	}
	if c.Password == "" {
		c.Password = old.Password
	}
	if c.APIKey == "" {
		c.APIKey = old.APIKey
	}
	return c, nil
}

// Save inserts (ID 0) or updates; empty secrets on update keep the old ones.
func (s *Store) Save(ctx context.Context, c Config) (Config, error) {
	if err := Validate(&c); err != nil {
		return c, err
	}
	c, err := s.WithStoredSecrets(ctx, c)
	if err != nil {
		return c, err
	}
	pw, err := s.Box.Seal(c.Password)
	if err != nil {
		return c, err
	}
	key, err := s.Box.Seal(c.APIKey)
	if err != nil {
		return c, err
	}
	en := store.Bool(c.Enabled)
	if c.ID == 0 {
		err = s.DB.QueryRow(ctx, "INSERT INTO download_clients (name, kind, url, username, password, api_key, category, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id",
			c.Name, c.Kind, c.URL, c.Username, pw, key, c.Category, en).Scan(&c.ID)
	} else {
		_, err = s.DB.Exec(ctx, "UPDATE download_clients SET name = ?, kind = ?, url = ?, username = ?, password = ?, api_key = ?, category = ?, enabled = ? WHERE id = ?",
			c.Name, c.Kind, c.URL, c.Username, pw, key, c.Category, en, c.ID)
		// (A missing id already failed in WithStoredSecrets.)
		s.forget(c.ID)
	}
	return c, err
}

func (s *Store) Delete(ctx context.Context, id int64) error {
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM downloads WHERE client_id = ?", id).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return errors.New("Llibro has downloads recorded with this client: turn it off instead of removing it")
	}
	_, err := s.DB.Exec(ctx, "DELETE FROM download_clients WHERE id = ?", id)
	s.forget(id)
	return err
}
