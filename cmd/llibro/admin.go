package main

// Admin commands, run inside the container: docker exec llibro /llibro …
// They work on the same database and library as the running server, whose
// workers pick up new requests within 30 seconds.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/cleanup"
	"github.com/jbuxxy/llibro/internal/config"
	"github.com/jbuxxy/llibro/internal/notify"
	"github.com/jbuxxy/llibro/internal/plex"
	"github.com/jbuxxy/llibro/internal/prefs"
	"github.com/jbuxxy/llibro/internal/privdrop"
	"github.com/jbuxxy/llibro/internal/process"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store"
)

type adminEnv struct {
	db   *store.DB
	live *prefs.Live
	box  *secret.Box
	log  *slog.Logger
}

func openAdmin(ctx context.Context, cfg config.Config) (*adminEnv, error) {
	if err := privdrop.Drop(cfg.PUID, cfg.PGID, cfg.ConfigDir); err != nil {
		return nil, err
	}
	db, err := store.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}
	box, err := secret.Load(ctx, db, cfg.SecretKey)
	if err != nil {
		return nil, err
	}
	live, err := prefs.Load(ctx, db, box, prefs.Prefs{MediaDir: cfg.MediaDir, AudibleRegion: cfg.AudibleRegion,
		ABSURL: cfg.ABSURL, ABSAPIKey: cfg.ABSAPIKey, WorkDir: cfg.WorkDir, MaxKbps: 128})
	if err != nil {
		return nil, err
	}
	// The same processing settings as the server (bitrates, compression).
	process.SetMaxBitrate(live.Get().MaxKbps)
	process.SetCompressKbps(live.Get().CompressKbps)
	return &adminEnv{db: db, live: live, box: box, log: slog.New(slog.NewTextHandler(os.Stdout, nil))}, nil
}

func (a *adminEnv) product(ctx context.Context, asin string) (audible.Product, error) {
	aud, err := audible.New(a.live.Get().AudibleRegion)
	if err != nil {
		return audible.Product{}, err
	}
	return aud.Product(ctx, asin)
}

// cleanup-apply ID|KIND…: apply clean-up actions by id, or every action of a kind.
func runCleanupApply(cfg config.Config, args []string) error {
	ctx := context.Background()
	a, err := openAdmin(ctx, cfg)
	if err != nil {
		return err
	}
	defer a.db.Close()
	region := func() string { return a.live.Get().AudibleRegion }
	svc := &cleanup.Service{DB: a.db, MediaDir: func() string { return a.live.Get().MediaDir },
		WorkDir: func() string { return a.live.Get().WorkDir }, Audnexus: process.NewAudnexus(region), Log: a.log}
	plan, err := svc.Plan(ctx)
	if err != nil {
		return err
	}
	var ids []string
	for _, act := range plan {
		if slices.Contains(args, act.ID) || slices.Contains(args, act.Kind) {
			ids = append(ids, act.ID)
		}
	}
	if len(ids) == 0 {
		return errors.New("nothing in the plan matches")
	}
	res, err := svc.Apply(ctx, ids)
	if err != nil {
		return err
	}
	failed := 0
	for _, r := range res {
		if !r.OK {
			failed++
			fmt.Println("failed:", r.ID, r.Error)
		}
	}
	fmt.Printf("applied %d, failed %d\n", len(res)-failed, failed)
	notifier := &notify.Notifier{DB: a.db, Box: a.box, ABS: a.live.ABS, Plex: plex.New(), Log: a.log}
	notifier.LibraryChanged(ctx)
	return nil
}

// request ASIN [--replace]: an approved request, searched automatically.
func runRequest(cfg config.Config, asin string, replace, version bool) error {
	ctx := context.Background()
	a, err := openAdmin(ctx, cfg)
	if err != nil {
		return err
	}
	defer a.db.Close()
	p, err := a.product(ctx, asin)
	if err != nil {
		return err
	}
	rs := &requests.Store{DB: a.db, Books: &books.Store{DB: a.db}}
	r, err := rs.CreateWith(ctx, p, 0, requests.CreateOpts{Approved: true, Replace: replace, AddVersion: version})
	if err != nil {
		return fmt.Errorf("%s: %w", p.Title, err)
	}
	fmt.Printf("requested %q (request %d, replace=%v, version=%v)\n", r.Title, r.ID, r.Replace, r.AddVersion)
	return nil
}

// import PATH ASIN [--replace]: add audio you already have (a folder or one
// file) as that book, through the normal pipeline: merge, Audible tags and
// chapters, cover, placement. With --replace the book's current library
// copies go to the trash once the new one is in.
func runManualImport(cfg config.Config, path, asin string, replace bool) error {
	ctx := context.Background()
	a, err := openAdmin(ctx, cfg)
	if err != nil {
		return err
	}
	defer a.db.Close()
	path, err = filepath.Abs(path)
	if err != nil {
		return err
	}
	audio, _, err := process.Collect(path)
	if err != nil {
		return err
	}
	if len(audio) == 0 {
		return fmt.Errorf("no audio in %s", path)
	}
	p, err := a.product(ctx, asin)
	if err != nil {
		return err
	}
	var clientID int64
	if err := a.db.QueryRow(ctx, "SELECT min(id) FROM download_clients").Scan(&clientID); err != nil || clientID == 0 {
		return errors.New("add a download client in Settings first")
	}
	rs := &requests.Store{DB: a.db, Books: &books.Store{DB: a.db}}
	r, err := rs.CreateWith(ctx, p, 0, requests.CreateOpts{Approved: true, Replace: replace, Hold: true})
	if errors.Is(err, requests.ErrRequested) && (r.Status == requests.Waiting || r.Status == requests.Searching || r.Status == requests.Pending || r.Status == requests.Failed) {
		// Already wanted: import into that request instead.
		err = nil
	}
	if err != nil {
		return fmt.Errorf("%s: %w", p.Title, err)
	}
	var size int64
	for _, f := range audio {
		if st, err := os.Stat(f); err == nil {
			size += st.Size()
		}
	}
	now := time.Now().Unix()
	if _, err := a.db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, title, protocol, size, status, progress, last_progress_at, content_path, created_at, updated_at)
		VALUES (?, ?, ?, 'manual', ?, 'completed', 1, ?, ?, ?, ?)`, r.ID, clientID, filepath.Base(path), size, now, path, now, now); err != nil {
		return err
	}
	if err := rs.SetStatus(ctx, r.ID, requests.Downloaded, "Imported by hand from "+path); err != nil {
		return err
	}
	fmt.Printf("importing %q from %s (request %d, %d files, replace=%v)\n", r.Title, path, r.ID, len(audio), r.Replace)
	return nil
}
