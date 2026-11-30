// Package secret holds llibro's one secret key: it signs short-lived cookies
// and encrypts stored tokens (the Plex server token, indexer and download
// client API keys).
//
// The key comes from LLIBRO_SECRET_KEY (base64, 32 bytes) when set. Otherwise
// one is generated on first start and kept in the settings table, so it lives
// wherever the database lives (SQLite file or Postgres) and nothing else needs
// backing up. Setting the env var keeps the key out of the database entirely.
package secret

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"github.com/jbuxxy/llibro/internal/store"
)

type Box struct {
	key  []byte
	aead cipher.AEAD // AES-256-GCM, built once (safe for concurrent use)
}

const settingsKey = "secret_key"

// Load returns the key from envKey (if non-empty) or the database.
func Load(ctx context.Context, db *store.DB, envKey string) (*Box, error) {
	if envKey != "" {
		k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(envKey))
		if err != nil || len(k) != 32 {
			return nil, errors.New("LLIBRO_SECRET_KEY must be 32 bytes, base64 (openssl rand -base64 32)")
		}
		return newBox(k), nil
	}
	var enc string
	err := db.QueryRow(ctx, "SELECT value FROM settings WHERE key = ?", settingsKey).Scan(&enc)
	if err == nil {
		k, err := base64.StdEncoding.DecodeString(enc)
		if err != nil || len(k) != 32 {
			return nil, errors.New("stored secret key is corrupt")
		}
		return newBox(k), nil
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	// ON CONFLICT: two processes starting at once must end up with one key.
	if _, err := db.Exec(ctx, "INSERT INTO settings (key, value) VALUES (?, ?) ON CONFLICT (key) DO NOTHING",
		settingsKey, base64.StdEncoding.EncodeToString(k)); err != nil {
		return nil, err
	}
	if err := db.QueryRow(ctx, "SELECT value FROM settings WHERE key = ?", settingsKey).Scan(&enc); err != nil {
		return nil, err
	}
	k, _ = base64.StdEncoding.DecodeString(enc)
	return newBox(k), nil
}

// New wraps a raw key (tests).
func New(key []byte) *Box { return newBox(key) }

func newBox(key []byte) *Box {
	b := &Box{key: key}
	blk, err := aes.NewCipher(b.subkey("encrypt"))
	if err != nil {
		panic(err) // subkey is always 32 bytes
	}
	if b.aead, err = cipher.NewGCM(blk); err != nil {
		panic(err)
	}
	return b
}

func (b *Box) subkey(purpose string) []byte {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte(purpose))
	return m.Sum(nil)
}

// Seal encrypts plaintext ("" stays "").
func (b *Box) Seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	gcm := b.aead
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return "v1:" + base64.RawStdEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(plain), nil)), nil
}

// Open decrypts a value from Seal.
func (b *Box) Open(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	raw, ok := strings.CutPrefix(sealed, "v1:")
	if !ok {
		return "", errors.New("not an encrypted value")
	}
	data, err := base64.RawStdEncoding.DecodeString(raw)
	if err != nil {
		return "", err
	}
	gcm := b.aead
	if len(data) < gcm.NonceSize() {
		return "", errors.New("encrypted value too short")
	}
	out, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt: %w", err)
	}
	return string(out), nil
}

// Sign returns value plus an HMAC, for cookies the browser must not forge.
func (b *Box) Sign(purpose, value string) string {
	m := hmac.New(sha256.New, b.subkey("sign:"+purpose))
	m.Write([]byte(value))
	return value + "." + base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// Verify checks a Sign()ed value and returns the original.
func (b *Box) Verify(purpose, signed string) (string, bool) {
	i := strings.LastIndexByte(signed, '.')
	if i < 0 {
		return "", false
	}
	value := signed[:i]
	return value, hmac.Equal([]byte(b.Sign(purpose, value)), []byte(signed))
}
