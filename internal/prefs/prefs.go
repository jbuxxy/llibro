// Package prefs holds the settings an admin can change at runtime. Environment
// variables (or built-in defaults) are the starting values; values saved in
// Settings override them and take effect immediately, without a restart.
//
// On/off settings are named so that false is the default (KeepSeeding,
// SkipAudnexus, ApproveAll): a saved false never hides a default.
package prefs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/settings"
	"github.com/jbuxxy/llibro/internal/store"
)

type Prefs struct {
	// General
	PublicURL string `json:"publicUrl"` // where people reach llibro (sign-in return links, notification links)
	LogLevel  string `json:"logLevel"`  // debug | info | warn | error

	// Library
	MediaDir      string `json:"mediaDir"`
	AudibleRegion string `json:"audibleRegion"`
	ScanHours     int    `json:"scanHours"` // full rescan interval
	TrashDays     int    `json:"trashDays"` // Cleanup trash retention
	// CheckAudio spot-checks every book's audio for damage (decoding a few
	// seconds at points across it), once per book and again when its files
	// change. Imports are always checked.
	CheckAudio bool `json:"checkAudio"`

	// Audiobookshelf
	ABSURL    string `json:"absUrl"`
	ABSAPIKey string `json:"absApiKey"` // sealed when stored

	// Downloads
	StallMinutes int  `json:"stallMinutes"` // no progress this long: next release
	RetryHours   int  `json:"retryHours"`   // nothing found: search again after
	MaxAttempts  int  `json:"maxAttempts"`  // failed releases before a request fails
	KeepSeeding  bool `json:"keepSeeding"`  // leave torrents in the client after import
	// SeedMinutes: unless KeepSeeding, a torrent seeds this long after
	// import, then Llibro removes it and its files. Saved as -1 for "right
	// away" (0 means not set, so the default applies).
	SeedMinutes int `json:"seedMinutes"`

	// Processing
	WorkDir string `json:"workDir"` // scratch space for building .m4b files
	MaxKbps int    `json:"maxKbps"` // AAC bitrate cap when re-encoding
	// CompressKbps re-encodes narration above this bitrate down to it, on
	// import and from Cleanup (full-cast and dramatized editions, and
	// surround audio, are left alone). 0 = off.
	CompressKbps int  `json:"compressKbps"`
	SkipAudnexus bool `json:"skipAudnexus"` // don't fetch chapter names from Audnexus

	// Requests
	ApproveAll bool `json:"approveAll"` // nobody's requests need approval
}

// LogLevels in the order shown in Settings.
var LogLevels = []string{"debug", "info", "warn", "error"}

// Live is the current settings, safe to read from any goroutine.
type Live struct {
	db  *store.DB
	box *secret.Box

	mu   sync.RWMutex
	cur  Prefs
	absC *abs.Client
	subs []func(Prefs)
}

const key = "prefs"

// Load starts from defaults (the environment) and applies saved values.
func Load(ctx context.Context, db *store.DB, box *secret.Box, defaults Prefs) (*Live, error) {
	l := &Live{db: db, box: box, cur: defaults}
	var saved Prefs
	ok, err := settings.Get(ctx, db, key, &saved)
	if err != nil {
		return nil, err
	}
	if ok {
		if saved.ABSAPIKey, err = box.Open(saved.ABSAPIKey); err != nil {
			return nil, err
		}
		l.cur = merge(defaults, saved)
	}
	l.absC = absClient(l.cur)
	return l, nil
}

// Static is fixed settings, for tests and one-off commands.
func Static(p Prefs) *Live { return &Live{cur: p, absC: absClient(p)} }

func merge(def, saved Prefs) Prefs {
	out := def
	str := func(dst *string, v string) {
		if v != "" {
			*dst = v
		}
	}
	num := func(dst *int, v int) {
		if v > 0 {
			*dst = v
		}
	}
	str(&out.PublicURL, saved.PublicURL)
	str(&out.LogLevel, saved.LogLevel)
	str(&out.WorkDir, saved.WorkDir)
	num(&out.ScanHours, saved.ScanHours)
	num(&out.TrashDays, saved.TrashDays)
	num(&out.RetryHours, saved.RetryHours)
	num(&out.MaxAttempts, saved.MaxAttempts)
	num(&out.MaxKbps, saved.MaxKbps)
	out.KeepSeeding, out.SkipAudnexus, out.ApproveAll = saved.KeepSeeding, saved.SkipAudnexus, saved.ApproveAll
	out.CompressKbps = saved.CompressKbps // 0 is off, not "unset"
	out.CheckAudio = saved.CheckAudio
	if saved.MediaDir != "" {
		out.MediaDir = saved.MediaDir
	}
	if saved.AudibleRegion != "" {
		out.AudibleRegion = saved.AudibleRegion
	}
	// ABS is all-or-nothing: a saved URL (even with an empty key) wins, so
	// it can be switched off in Settings.
	if saved.ABSURL != "" || saved.ABSAPIKey != "" {
		out.ABSURL, out.ABSAPIKey = saved.ABSURL, saved.ABSAPIKey
	}
	if saved.SeedMinutes != 0 {
		out.SeedMinutes = saved.SeedMinutes
	}
	if saved.StallMinutes > 0 {
		out.StallMinutes = saved.StallMinutes
	}
	return out
}

func absClient(p Prefs) *abs.Client {
	if p.ABSURL == "" || p.ABSAPIKey == "" {
		return nil
	}
	return abs.New(p.ABSURL, p.ABSAPIKey)
}

func (l *Live) Get() Prefs {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.cur
}

// ABS returns the Audiobookshelf client for the current settings, or nil.
func (l *Live) ABS() *abs.Client {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.absC
}

// OnChange registers fn to run after every save (with the new settings).
func (l *Live) OnChange(fn func(Prefs)) {
	l.mu.Lock()
	l.subs = append(l.subs, fn)
	l.mu.Unlock()
}

// Validate normalizes p and reports what's wrong with it.
func Validate(p *Prefs) error {
	p.MediaDir = filepath.Clean(strings.TrimSpace(p.MediaDir))
	if !filepath.IsAbs(p.MediaDir) {
		return errors.New("the library folder must be an absolute path (inside the container, e.g. /media)")
	}
	if st, err := os.Stat(p.MediaDir); err != nil || !st.IsDir() {
		return fmt.Errorf("Llibro can't see a folder at %s", p.MediaDir)
	}
	p.AudibleRegion = strings.ToLower(strings.TrimSpace(p.AudibleRegion))
	if _, ok := audible.Regions[p.AudibleRegion]; !ok {
		return fmt.Errorf("unknown Audible region %q", p.AudibleRegion)
	}
	p.ABSURL = strings.TrimRight(strings.TrimSpace(p.ABSURL), "/")
	if p.ABSURL != "" && !strings.HasPrefix(p.ABSURL, "http://") && !strings.HasPrefix(p.ABSURL, "https://") {
		return errors.New("the Audiobookshelf address must start with http:// or https://")
	}
	if p.StallMinutes < 5 || p.StallMinutes > 24*60 {
		return errors.New("the stall timeout must be between 5 minutes and 24 hours")
	}
	if p.SeedMinutes < -1 || p.SeedMinutes > 7*24*60 {
		return errors.New("seed time must be between 0 minutes and 7 days")
	}
	p.PublicURL = strings.TrimRight(strings.TrimSpace(p.PublicURL), "/")
	if p.PublicURL != "" && !strings.HasPrefix(p.PublicURL, "http://") && !strings.HasPrefix(p.PublicURL, "https://") {
		return errors.New("the app URL must start with http:// or https://")
	}
	p.LogLevel = strings.ToLower(strings.TrimSpace(p.LogLevel))
	if !slices.Contains(LogLevels, p.LogLevel) {
		return fmt.Errorf("unknown log level %q", p.LogLevel)
	}
	p.WorkDir = filepath.Clean(strings.TrimSpace(p.WorkDir))
	if !filepath.IsAbs(p.WorkDir) {
		return errors.New("the work folder must be an absolute path (inside the container)")
	}
	if err := os.MkdirAll(p.WorkDir, 0o755); err != nil {
		return fmt.Errorf("Llibro can't use %s as its work folder: %v", p.WorkDir, err)
	}
	for _, r := range []struct {
		v      int
		lo, hi int
		what   string
	}{
		{p.ScanHours, 1, 168, "the library scan interval must be between 1 and 168 hours"},
		{p.TrashDays, 1, 90, "the trash must keep items between 1 and 90 days"},
		{p.RetryHours, 1, 168, "the search retry interval must be between 1 and 168 hours"},
		{p.MaxAttempts, 1, 10, "attempts must be between 1 and 10"},
		{p.MaxKbps, 32, 320, "the maximum bitrate must be between 32 and 320 kbps"},
	} {
		if r.v < r.lo || r.v > r.hi {
			return errors.New(r.what)
		}
	}
	if p.CompressKbps != 0 && (p.CompressKbps < 32 || p.CompressKbps > 128) {
		return errors.New("compression must be off or between 32 and 128 kbps")
	}
	return nil
}

// Save validates, stores and applies new settings. An empty API key keeps
// the current one unless clearKey is set.
func (l *Live) Save(ctx context.Context, p Prefs, clearKey bool) (Prefs, error) {
	if err := Validate(&p); err != nil {
		return p, err
	}
	if p.ABSAPIKey == "" && !clearKey {
		p.ABSAPIKey = l.Get().ABSAPIKey
	}
	if p.ABSURL == "" {
		p.ABSAPIKey = ""
	}
	stored := p
	var err error
	if stored.ABSAPIKey, err = l.box.Seal(p.ABSAPIKey); err != nil {
		return p, err
	}
	if err := settings.Set(ctx, l.db, key, stored); err != nil {
		return p, err
	}
	l.mu.Lock()
	l.cur, l.absC = p, absClient(p)
	subs := append([]func(Prefs){}, l.subs...)
	l.mu.Unlock()
	for _, fn := range subs {
		fn(p)
	}
	return p, nil
}

// SeedFor is how long a finished torrent seeds after import before Llibro
// removes it (when KeepSeeding is off).
func (p Prefs) SeedFor() time.Duration {
	return time.Duration(max(0, p.SeedMinutes)) * time.Minute
}
