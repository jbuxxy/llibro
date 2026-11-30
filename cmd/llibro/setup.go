package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/config"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/requests"
)

// prefill creates indexers and download clients from env vars the first
// time, so a fresh install works before anyone opens Settings. Existing
// settings are never touched.
func prefill(ctx context.Context, p config.Prefill, idx *indexer.Store, clients *download.Store, log *slog.Logger) {
	if p.ProwlarrURL != "" && p.ProwlarrKey != "" {
		if have, err := idx.List(ctx); err == nil && len(have) == 0 {
			if _, err := idx.Save(ctx, indexer.Config{Kind: "prowlarr", URL: p.ProwlarrURL, APIKey: p.ProwlarrKey, Enabled: true}); err != nil {
				log.Warn("prefill Prowlarr", "err", err)
			} else {
				log.Info("added Prowlarr from PROWLARR_URL")
			}
		}
	}
	have, err := clients.List(ctx)
	if err != nil || len(have) > 0 {
		return
	}
	if p.QbitURL != "" {
		if _, err := clients.Save(ctx, download.Config{Kind: "qbittorrent", URL: p.QbitURL, Username: p.QbitUser, Password: p.QbitPass, Category: p.Category, Enabled: true}); err != nil {
			log.Warn("prefill qBittorrent", "err", err)
		} else {
			log.Info("added qBittorrent from QBITTORRENT_URL")
		}
	}
	if p.SabURL != "" && p.SabKey != "" {
		if _, err := clients.Save(ctx, download.Config{Kind: "sabnzbd", URL: p.SabURL, APIKey: p.SabKey, Category: p.Category, Enabled: true}); err != nil {
			log.Warn("prefill SABnzbd", "err", err)
		} else {
			log.Info("added SABnzbd from SABNZBD_URL")
		}
	}
}

// importRequests takes over open requests exported from ReadMeABook
// ([{asin, title, author, …}]). Books already in the library or already
// requested are skipped; the rest are approved and searched for.
func importRequests(ctx context.Context, file string, rs *requests.Store, aud *audible.Client) error {
	b, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	var in []struct {
		ASIN  string `json:"asin"`
		Title string `json:"title"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	for _, r := range in {
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		p, err := aud.Product(cctx, r.ASIN)
		cancel()
		if err != nil {
			fmt.Printf("skip   %-12s %s (Audible: %v)\n", r.ASIN, r.Title, err)
			continue
		}
		req, err := rs.Create(ctx, p, 0, true)
		switch {
		case errors.Is(err, requests.ErrInLibrary):
			fmt.Printf("have   %-12s %s\n", r.ASIN, p.Title)
		case errors.Is(err, requests.ErrRequested):
			fmt.Printf("dup    %-12s %s (same book as request %d)\n", r.ASIN, p.Title, req.ID)
		case err != nil:
			fmt.Printf("error  %-12s %s: %v\n", r.ASIN, p.Title, err)
		default:
			fmt.Printf("added  %-12s %s\n", r.ASIN, p.Title)
		}
	}
	return nil
}
