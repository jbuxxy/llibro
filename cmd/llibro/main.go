// llibro: a small audiobook requester for the *arr stack.
//
//	llibro          run the server
//	llibro health   exit 0 if the local server answers /api/health (Docker healthcheck;
//	                the scratch image has no curl)
//	llibro import-requests FILE
//	                take over open requests exported from ReadMeABook
//	llibro cleanup-plan
//	                print what the Clean-up page would offer (changes nothing)
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // TZ works without /usr/share/zoneinfo in the scratch image

	"github.com/jbuxxy/llibro/internal/discover"

	"github.com/jbuxxy/llibro/internal/api"
	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/auth"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/cleanup"
	"github.com/jbuxxy/llibro/internal/config"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/notify"
	"github.com/jbuxxy/llibro/internal/plex"
	"github.com/jbuxxy/llibro/internal/prefs"
	"github.com/jbuxxy/llibro/internal/privdrop"
	"github.com/jbuxxy/llibro/internal/process"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/web"
)

// version is set at build time: -ldflags "-X main.version=2026.11.1".
var version = "dev"

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "config:", err)
		os.Exit(2)
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "health":
			os.Exit(health(cfg.Port))
		case "version", "--version":
			fmt.Println(version)
			return
		case "api-key":
			if err := runAPIKey(cfg); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "abs-progress":
			if err := runABSProgress(cfg, slices.Contains(os.Args[2:], "--apply")); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "discover-plan":
			user := int64(0)
			if len(os.Args) > 2 {
				user, _ = strconv.ParseInt(os.Args[2], 10, 64)
			}
			if err := runDiscoverPlan(cfg, user); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "cleanup-plan", "rename-plan":
			if err := runCleanupPlan(cfg, os.Args[1] == "rename-plan"); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "cleanup-apply", "request", "import":
			if err := runAdmin(cfg, os.Args[1], os.Args[2:]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		case "import-requests":
			if len(os.Args) != 3 {
				fmt.Fprintln(os.Stderr, "usage: llibro import-requests FILE.json")
				os.Exit(2)
			}
			if err := runImport(cfg, os.Args[2]); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		default:
			fmt.Fprintf(os.Stderr, "unknown command %q (commands: health, version)\n", os.Args[1])
			os.Exit(2)
		}
	}

	logLevel.Set(cfg.LogLevel)
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: &logLevel}))
	slog.SetDefault(log)
	if err := run(cfg, log); err != nil {
		log.Error("exiting", "err", err)
		os.Exit(1)
	}
}

// logLevel can be changed in Settings while running.
var logLevel slog.LevelVar

func run(cfg config.Config, log *slog.Logger) error {
	if err := privdrop.Drop(cfg.PUID, cfg.PGID, cfg.ConfigDir); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db, err := store.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()

	box, err := secret.Load(ctx, db, cfg.SecretKey)
	if err != nil {
		return err
	}
	// Settings an admin can change at runtime; the environment is the default.
	live, err := prefs.Load(ctx, db, box, prefs.Prefs{
		PublicURL: cfg.PublicURL, LogLevel: strings.ToLower(cfg.LogLevel.String()),
		MediaDir: cfg.MediaDir, AudibleRegion: cfg.AudibleRegion, ScanHours: max(1, int(cfg.ScanInterval.Hours())), TrashDays: 14,
		ABSURL: cfg.ABSURL, ABSAPIKey: cfg.ABSAPIKey,
		StallMinutes: int(cfg.StallAfter.Minutes()), RetryHours: 6, MaxAttempts: 3, SeedMinutes: 5,
		WorkDir: cfg.WorkDir, MaxKbps: 128,
	})
	if err != nil {
		return err
	}
	// Settings that live outside the components that use them.
	applyRuntime := func(p prefs.Prefs) {
		var lv slog.Level
		if lv.UnmarshalText([]byte(p.LogLevel)) == nil {
			logLevel.Set(lv)
		}
		process.SetMaxBitrate(p.MaxKbps)
		process.SetCompressKbps(p.CompressKbps)
	}
	applyRuntime(live.Get())
	publicURL := func() string { return live.Get().PublicURL }
	workDir := func() string { return live.Get().WorkDir }
	audnexusOn := func() bool { return !live.Get().SkipAudnexus }
	mediaDir := func() string { return live.Get().MediaDir }
	region := func() string { return live.Get().AudibleRegion }
	absURL := func() string { return live.Get().ABSURL }

	authSvc := &auth.Service{DB: db, Box: box, Plex: plex.New(), ABSURL: absURL, PublicURL: publicURL, ServerID: cfg.PlexServerID, Log: log}
	go every(ctx, 6*time.Hour, func() { auth.PurgeExpired(ctx, db) })

	aud, err := audible.New(live.Get().AudibleRegion)
	if err != nil {
		return err
	}
	bookStore := &books.Store{DB: db}
	lib := &library.Service{
		Scanner:  &library.Scanner{DB: db, Books: bookStore, Log: log},
		Root:     mediaDir,
		ABS:      live.ABS,
		Interval: cfg.ScanInterval,
		Every:    func() time.Duration { return time.Duration(live.Get().ScanHours) * time.Hour },
		Log:      log,
	}
	go lib.Run(ctx)
	nexus := process.NewAudnexus(region)
	nexus.Enabled = audnexusOn
	sisters := &regionClients{m: map[string]*audible.Client{}}
	lengths := &library.LengthChecker{
		DB: db, Root: mediaDir, Measure: process.AudioSeconds, Pause: time.Second, Log: log,
		Damaged: process.Damaged, CheckDamage: func() bool { return live.Get().CheckAudio },
		Books: bookStore,
		Editions: func(ctx context.Context, title, author string) ([]library.Edition, error) {
			return editions(ctx, aud, "", title, author)
		},
		MoreEditions: func(ctx context.Context, title, author string) ([]library.Edition, error) {
			var out []library.Edition
			for _, r := range audible.Sisters(aud.Region()) {
				c, err := sisters.get(r)
				if err != nil {
					return nil, err
				}
				eds, err := editions(ctx, c, r, title, author)
				if err != nil {
					return nil, err
				}
				out = append(out, eds...)
			}
			return out, nil
		},
		Chapters: func(ctx context.Context, path string) ([]library.Chapter, error) {
			cs, err := process.FolderChapters(ctx, path)
			return libraryChapters(cs), err
		},
		RefChapters: func(ctx context.Context, asin string) ([]library.Chapter, error) {
			cs, _, err := nexus.Chapters(ctx, asin)
			return libraryChapters(cs), err
		},
		Runtime: func(ctx context.Context, asin string) (int, error) {
			p, err := aud.Product(ctx, asin)
			if errors.Is(err, audible.ErrNotFound) {
				return 0, nil
			}
			return p.RuntimeMin, err
		},
	}
	go every(ctx, time.Hour, func() { lengths.Pass(ctx) })

	clients := &download.Store{DB: db, Box: box}
	sizer := &download.Sizer{Clients: clients}
	idx := &indexer.Store{DB: db, Box: box, Log: log, MagnetSize: sizer.MagnetSize}
	reqStore := &requests.Store{DB: db, Books: bookStore}
	prefill(ctx, cfg.Prefill, idx, clients, log)
	notifier := &notify.Notifier{DB: db, Box: box, ABS: live.ABS, Plex: plex.New(), Log: log}
	reqStore.OnChange = func(ctx context.Context, r requests.Request) {
		// Sent in the background: a slow ntfy/Discord must never hold up
		// the status change (or the button that caused it).
		if al, ok := api.RequestAlert(publicURL(), r); ok {
			go func() {
				sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				if err := notifier.Send(sctx, al); err != nil {
					log.Warn("notification failed", "err", err)
				}
			}()
		}
	}
	processor := &process.Worker{
		Requests: reqStore, Clients: clients, Audible: aud, Audnexus: nexus,
		MediaDir: mediaDir, WorkDir: workDir, Log: log,
		KeepSeeding: func() bool { return live.Get().KeepSeeding },
		SeedFor:     func() time.Duration { return live.Get().SeedFor() },
		OnImported: func(ctx context.Context) {
			lib.Trigger()
			notifier.LibraryChanged(ctx)
		},
	}
	cleaner := &cleanup.Service{
		DB: db, MediaDir: mediaDir, WorkDir: workDir, Audnexus: nexus, Log: log,
		ABS: live.ABS, Product: aud.Product,
		OnChanged: func(ctx context.Context) {
			lib.Trigger()
			notifier.LibraryChanged(ctx)
		},
	}
	processor.OnReplace = cleaner.TrashBook
	// Author photos for the Library's Authors view.
	authorNexus := process.NewAudnexus(region)
	go every(ctx, 6*time.Hour, func() { library.RefreshAuthors(ctx, db, authorNexus.Author, time.Second, log) })
	go every(ctx, 6*time.Hour, func() { cleaner.PurgeOld(time.Duration(live.Get().TrashDays) * 24 * time.Hour) })
	// A clean-up cut off by a restart picks up again, once the startup scan
	// has had a moment.
	go func() {
		select {
		case <-ctx.Done():
		case <-time.After(20 * time.Second):
			cleaner.Resume(ctx)
		}
	}()
	worker := &requests.Worker{Store: reqStore, Indexers: idx, Clients: clients, Log: log, StallAfter: cfg.StallAfter,
		Stall:        func() time.Duration { return time.Duration(live.Get().StallMinutes) * time.Minute },
		Retry:        func() time.Duration { return time.Duration(live.Get().RetryHours) * time.Hour },
		Attempts:     func() int { return live.Get().MaxAttempts },
		OnDownloaded: processor.Kick}
	live.OnChange(func(p prefs.Prefs) {
		if err := aud.SetRegion(p.AudibleRegion); err != nil {
			log.Warn("audible region", "err", err)
		}
		applyRuntime(p)
		lib.Trigger() // new folder, ABS connection or interval: rescan
		log.Info("settings changed", "library", p.MediaDir, "region", p.AudibleRegion, "abs", p.ABSURL != "", "log", p.LogLevel)
	})
	// A download that isn't the version asked for: kept aside, searched
	// again, and the admin asked whether to keep it.
	processor.OnRetry = worker.Kick
	// A book that came along in a collection: nobody asked for it, so the
	// admin keeps it or not (it's asked at once; the copy is here).
	processor.OnExtra = func(ctx context.Context, r requests.Request, folder string) {
		var from string
		db.QueryRow(ctx, "SELECT title FROM requests WHERE id = ?", r.FromRequest).Scan(&from)
		reason := "Came with the collection downloaded for “" + from + "”: nobody asked for it. Keep it?"
		if err := library.AddDecision(ctx, db, r.BookID, 0, folder, library.DecisionExtra, reason); err != nil {
			log.Warn("recording a decision", "err", err)
		}
	}
	processor.OnWrongVersion = func(ctx context.Context, r requests.Request, folder string, gotSec int) {
		hm := func(sec int) string { m := (sec + 30) / 60; return fmt.Sprintf("%dh %02dm", m/60, m%60) }
		reason := fmt.Sprintf("%s long, the edition you asked for is %s", hm(gotSec), hm(r.RuntimeMin*60))
		// Not tied to the request: the copy is here now, so ask now (a
		// request-tied question waits for that request's copy).
		if err := library.AddDecision(ctx, db, r.BookID, 0, folder, library.DecisionWrongVersion,
			"Downloaded for your request, but it's a different version ("+reason+"). Llibro is searching again for the right one. Keep this one as well?"); err != nil {
			log.Warn("recording a decision", "err", err)
		}
		if err := reqStore.WrongVersion(ctx, r, reason); err != nil {
			log.Warn("re-searching after a wrong version", "err", err)
		}
		worker.Kick()
		al := notify.Alert{Event: notify.EventDecision, Title: "Llibro: " + r.Title + " needs a decision",
			Body: "The download was a different version (" + reason + "). It's kept aside while Llibro searches again. Keep it or delete it?",
			URL:  publicURL() + "/#/library"}
		if err := notifier.Send(ctx, al); err != nil {
			log.Warn("notification failed", "err", err)
		}
	}
	go worker.Run(ctx)
	go processor.Run(ctx)

	// Discover's recommendation shelves: built a minute after start, then
	// kept fresh in the background.
	disc := &discover.Service{DB: db, Books: bookStore, Audible: aud, ABS: live.ABS, Plex: notifier.PlexBooks, Log: log}
	go func() {
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
		every(ctx, 6*time.Hour, disc.Refresh)
	}()

	srv := &http.Server{
		Addr: net.JoinHostPort("", strconv.Itoa(cfg.Port)),
		Handler: (&api.Server{
			DB: db, Books: bookStore, Audible: aud, Library: lib, Auth: authSvc,
			Indexers: idx, Clients: clients, Requests: reqStore, Worker: worker, Processor: processor, Cleanup: cleaner,
			Notifier: notifier, Discover: disc, PublicURL: publicURL, Prefs: live, Env: envInfo(cfg),
			Web: web.FS(), Version: version, Log: log,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("llibro started", "version", version, "port", cfg.Port, "database", db.Dialect, "uid", os.Getuid())

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func health(port int) int {
	c := http.Client{Timeout: 5 * time.Second}
	res, err := c.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/api/health")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, "status", res.StatusCode)
		return 1
	}
	return 0
}

func runImport(cfg config.Config, file string) error {
	ctx := context.Background()
	if err := privdrop.Drop(cfg.PUID, cfg.PGID, cfg.ConfigDir); err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	aud, err := audible.New(cfg.AudibleRegion)
	if err != nil {
		return err
	}
	return importRequests(ctx, file, &requests.Store{DB: db, Books: &books.Store{DB: db}}, aud)
}

func runCleanupPlan(cfg config.Config, rename bool) error {
	ctx := context.Background()
	env, err := openAdmin(ctx, cfg)
	if err != nil {
		return err
	}
	db := env.db
	defer db.Close()
	svc := &cleanup.Service{DB: db, MediaDir: func() string { return cfg.MediaDir }}
	if rename {
		if aud, err := audible.New(cfg.AudibleRegion); err == nil {
			svc.Product = aud.Product
		}
		rs, err := svc.PreviewRename(ctx)
		if err != nil {
			return err
		}
		for _, r := range rs {
			fmt.Printf("%s\n  → %s\n", r.Folder, r.NewFolder)
			if r.NewFile != "" {
				fmt.Printf("    file %s → %s\n", r.File, r.NewFile)
			}
			if r.Blocked != "" {
				fmt.Printf("    blocked: %s\n", r.Blocked)
			}
		}
		fmt.Printf("%d to rename\n", len(rs))
		return nil
	}
	plan, err := svc.Plan(ctx)
	if err != nil {
		return err
	}
	for _, a := range plan {
		fmt.Printf("%-16s %-30s %s\n", a.Kind, a.ID, a.Title)
		if a.Keep != nil {
			fmt.Printf("%-16s   keep  %s\n", "", a.Keep.Ref)
		}
		if a.Kind == cleanup.TrashDuplicate || a.Kind == cleanup.Review {
			for _, c := range a.Items {
				fmt.Printf("%-16s   %s\n", "", c.Ref)
			}
		}
	}
	return nil
}

// runAPIKey prints the API key other apps use (Settings → General), making
// one if there isn't one yet.
func runAPIKey(cfg config.Config) error {
	ctx := context.Background()
	if err := privdrop.Drop(cfg.PUID, cfg.PGID, cfg.ConfigDir); err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	box, err := secret.Load(ctx, db, cfg.SecretKey)
	if err != nil {
		return err
	}
	s := &api.Server{DB: db, Auth: &auth.Service{DB: db, Box: box}}
	k, err := s.APIKey(ctx)
	if err != nil {
		return err
	}
	fmt.Println(k)
	return nil
}

// runABSProgress lists (or, with apply, moves) Audiobookshelf progress left
// on items whose folder moved.
func runABSProgress(cfg config.Config, apply bool) error {
	ctx := context.Background()
	if err := privdrop.Drop(cfg.PUID, cfg.PGID, cfg.ConfigDir); err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	box, err := secret.Load(ctx, db, cfg.SecretKey)
	if err != nil {
		return err
	}
	live, err := prefs.Load(ctx, db, box, prefs.Prefs{MediaDir: cfg.MediaDir, AudibleRegion: cfg.AudibleRegion, ABSURL: cfg.ABSURL, ABSAPIKey: cfg.ABSAPIKey})
	if err != nil {
		return err
	}
	c := live.ABS()
	if !c.Enabled() {
		return fmt.Errorf("audiobookshelf isn't connected")
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sc := &library.Scanner{DB: db, Books: &books.Store{DB: db}, Log: log}
	n, err := sc.CarryABSProgress(ctx, c, apply)
	fmt.Printf("%d to move\n", n)
	if err != nil {
		return err
	}
	gone, err := sc.PruneMissingABS(ctx, c, apply)
	for _, it := range gone {
		fmt.Printf("remove missing item: %s\n", it.RelPath)
	}
	fmt.Printf("%d missing items to remove\n", len(gone))
	return err
}

// runDiscoverPlan builds the Discover shelves once and prints them.
func runDiscoverPlan(cfg config.Config, user int64) error {
	ctx := context.Background()
	if err := privdrop.Drop(cfg.PUID, cfg.PGID, cfg.ConfigDir); err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	box, err := secret.Load(ctx, db, cfg.SecretKey)
	if err != nil {
		return err
	}
	live, err := prefs.Load(ctx, db, box, prefs.Prefs{MediaDir: cfg.MediaDir, AudibleRegion: cfg.AudibleRegion, ABSURL: cfg.ABSURL, ABSAPIKey: cfg.ABSAPIKey})
	if err != nil {
		return err
	}
	aud, err := audible.New(live.Get().AudibleRegion)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	notifier := &notify.Notifier{DB: db, Box: box, ABS: live.ABS, Plex: plex.New(), Log: log}
	disc := &discover.Service{DB: db, Books: &books.Store{DB: db}, Audible: aud, ABS: live.ABS, Plex: notifier.PlexBooks, Log: log}
	for _, l := range disc.Listens(ctx) {
		var title string
		db.QueryRow(ctx, "SELECT title FROM books WHERE id = ?", l.BookID).Scan(&title)
		fmt.Printf("listen  %s  user %d  %s\n", l.At.Format("2006-01-02 15:04"), l.UserID, title)
	}
	shelves, err := disc.For(ctx, user)
	if err != nil {
		return err
	}
	for _, sh := range shelves {
		fmt.Printf("\n== %s (%d)\n", sh.Title, len(sh.Items))
		for _, p := range sh.Items {
			fmt.Printf("   %-50.50s %-22.22s %s  %d ratings\n", p.Title, strings.Join(p.Authors, ", "), p.ReleaseDate, p.Ratings)
		}
	}
	return nil
}

// envInfo is what Settings shows as "set in the container".
func envInfo(cfg config.Config) api.EnvInfo {
	db := "SQLite (" + filepath.Join(cfg.ConfigDir, "llibro.db") + ")"
	if cfg.DB.Postgres() {
		db = fmt.Sprintf("Postgres (%s:%d, database %s)", cfg.DB.Host, cfg.DB.Port, cfg.DB.Name)
	}
	return api.EnvInfo{Port: cfg.Port, ConfigDir: cfg.ConfigDir, Database: db, PUID: cfg.PUID, PGID: cfg.PGID,
		PlexServerID: cfg.PlexServerID, SecretKeyEnv: cfg.SecretKey != ""}
}

// runAdmin dispatches the admin commands in admin.go.
func runAdmin(cfg config.Config, cmd string, args []string) error {
	replace, version := slices.Contains(args, "--replace"), slices.Contains(args, "--version")
	args = slices.DeleteFunc(slices.Clone(args), func(s string) bool { return s == "--replace" || s == "--version" })
	switch {
	case cmd == "cleanup-apply" && len(args) > 0:
		return runCleanupApply(cfg, args)
	case cmd == "request" && len(args) == 1:
		return runRequest(cfg, args[0], replace, version)
	case cmd == "import" && len(args) == 2:
		return runManualImport(cfg, args[0], args[1], replace)
	}
	return errors.New(`usage:
  llibro api-key                       print the API key other apps use (made if missing)
  llibro abs-progress [--apply]        show (or move) listening progress left on moved Audiobookshelf items
  llibro discover-plan [user id]       print the Discover shelves (and what's being listened to)
  llibro rename-plan                   list folders and files Preview Rename would change
  llibro cleanup-apply ID|KIND…        apply clean-up actions (see cleanup-plan)
  llibro request ASIN [--replace|--version]  request a book (searched automatically)
  llibro import PATH ASIN [--replace]   add audio you already have as that book`)
}

// every runs fn now and then once per interval until ctx ends.
func every(ctx context.Context, interval time.Duration, fn func()) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		fn()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// editions lists a store's editions of a book for the length check.
func editions(ctx context.Context, c *audible.Client, region, title, author string) ([]library.Edition, error) {
	ps, err := c.Search(ctx, title+" "+author, 50)
	if err != nil {
		return nil, err
	}
	out := make([]library.Edition, 0, len(ps))
	for _, p := range ps {
		out = append(out, library.Edition{ASIN: p.ASIN, Narrators: p.Narrators, RuntimeMin: p.RuntimeMin, Region: region, Record: p.Record()})
	}
	return out, nil
}

// regionClients keeps one Audible client per other store, made on first use.
type regionClients struct {
	mu sync.Mutex
	m  map[string]*audible.Client
}

func (r *regionClients) get(region string) (*audible.Client, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c := r.m[region]; c != nil {
		return c, nil
	}
	c, err := audible.New(region)
	if err == nil {
		r.m[region] = c
	}
	return c, err
}

func libraryChapters(cs []process.Chapter) []library.Chapter {
	out := make([]library.Chapter, len(cs))
	for i, c := range cs {
		out[i] = library.Chapter{Start: c.Start, End: c.End, Title: c.Title}
	}
	return out
}
