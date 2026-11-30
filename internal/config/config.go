// Package config reads llibro's settings from the environment. Everything an
// admin changes at runtime lives in the database's settings table instead; this
// is only what the process needs before it can open the database.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Port      int
	ConfigDir string
	PublicURL string
	LogLevel  slog.Level

	// Postgres when Host is set; otherwise SQLite at ConfigDir/llibro.db.
	DB DB

	// Drop root to this user/group at startup (0 = stay as started).
	PUID, PGID int

	// Library: the audiobook folder llibro manages, and how often to rescan it.
	MediaDir     string
	ScanInterval time.Duration

	// Audible catalog region for search and metadata (us, uk, ca, au, …).
	AudibleRegion string

	// Audiobookshelf, optional. These move into Settings once that page exists.
	ABSURL, ABSAPIKey string

	// Optional: keeps the encryption key out of the database (base64, 32 bytes).
	SecretKey string

	// A download with no progress for this long is dropped and the next
	// release is tried.
	StallAfter time.Duration

	// Scratch space for building .m4b files; best on the downloads disk.
	WorkDir string

	// Lock llibro to one Plex server (its machine identifier, from
	// http://<plex>:32400/identity): only that server's owner can set llibro
	// up, and only people with access to it can sign in.
	PlexServerID string

	// First-start prefill: services created once if none are set up yet.
	Prefill Prefill
}

type Prefill struct {
	ProwlarrURL, ProwlarrKey              string
	QbitURL, QbitUser, QbitPass, Category string
	SabURL, SabKey                        string
}

type DB struct {
	Host, User, Pass, Name, SSLMode string
	Port                            int
}

// Postgres reports whether a Postgres database is configured.
func (d DB) Postgres() bool { return d.Host != "" }

func Load() (Config, error) {
	c := Config{
		Port:      envInt("PORT", 3040),
		ConfigDir: env("CONFIG_DIR", "/config"),
		PublicURL: strings.TrimRight(env("PUBLIC_URL", ""), "/"),
		PUID:      envInt("PUID", 0),
		PGID:      envInt("PGID", 0),

		MediaDir:      env("MEDIA_DIR", "/media"),
		AudibleRegion: strings.ToLower(env("AUDIBLE_REGION", "us")),
		ABSURL:        strings.TrimRight(env("ABS_URL", ""), "/"),
		ABSAPIKey:     env("ABS_API_KEY", ""),
		SecretKey:     env("LLIBRO_SECRET_KEY", ""),
		WorkDir:       env("WORK_DIR", "/downloads/.llibro-work"),
		PlexServerID:  strings.TrimSpace(env("PLEX_SERVER_ID", "")),
		Prefill: Prefill{
			ProwlarrURL: env("PROWLARR_URL", ""), ProwlarrKey: env("PROWLARR_API_KEY", ""),
			QbitURL: env("QBITTORRENT_URL", ""), QbitUser: env("QBITTORRENT_USERNAME", ""), QbitPass: env("QBITTORRENT_PASSWORD", ""),
			SabURL: env("SABNZBD_URL", ""), SabKey: env("SABNZBD_API_KEY", ""), Category: env("DOWNLOAD_CATEGORY", "llibro"),
		},
		// Postgres is opt-in, like Sonarr/Radarr: set the host and llibro uses
		// it instead of SQLite. The *arr-style names (LLIBRO__POSTGRES__HOST, …)
		// and the short DB_* names both work; the *arr-style ones win.
		DB: DB{
			Host:    env("LLIBRO__POSTGRES__HOST", env("DB_HOST", "")),
			Port:    envInt("LLIBRO__POSTGRES__PORT", envInt("DB_PORT", 5432)),
			User:    env("LLIBRO__POSTGRES__USER", env("DB_USER", "llibro")),
			Pass:    env("LLIBRO__POSTGRES__PASSWORD", env("DB_PASS", "")),
			Name:    env("LLIBRO__POSTGRES__MAINDB", env("DB_NAME", "llibro")),
			SSLMode: env("LLIBRO__POSTGRES__SSLMODE", env("DB_SSLMODE", "disable")),
		},
	}
	if err := c.LogLevel.UnmarshalText([]byte(env("LOG_LEVEL", "info"))); err != nil {
		return c, fmt.Errorf("LOG_LEVEL: %w", err)
	}
	if c.Port < 1 || c.Port > 65535 {
		return c, fmt.Errorf("PORT %d out of range", c.Port)
	}
	iv, err := time.ParseDuration(env("LIBRARY_SCAN_INTERVAL", "6h"))
	if err != nil || iv < time.Minute {
		return c, fmt.Errorf("LIBRARY_SCAN_INTERVAL: want a duration of at least 1m, like 6h")
	}
	c.ScanInterval = iv
	stall, err := time.ParseDuration(env("STALL_TIMEOUT", "60m"))
	if err != nil || stall < 5*time.Minute {
		return c, fmt.Errorf("STALL_TIMEOUT: want a duration of at least 5m, like 60m")
	}
	c.StallAfter = stall
	abs, err := filepath.Abs(c.ConfigDir)
	if err != nil {
		return c, fmt.Errorf("CONFIG_DIR: %w", err)
	}
	c.ConfigDir = abs
	return c, nil
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	v := env(k, "")
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}
