package process

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	if out, err := exec.Command("cp", "-r", src, dst).CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
}

func TestProcessRequestEndToEnd(t *testing.T) {
	needFFmpeg(t)
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			var removed atomic.Value
			qbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v2/torrents/delete" {
					r.ParseForm()
					removed.Store(r.FormValue("hashes") + " deleteFiles=" + r.FormValue("deleteFiles"))
				}
			}))
			defer qbit.Close()

			box := secret.New(make([]byte, 32))
			clients := &download.Store{DB: db, Box: box}
			cl, err := clients.Save(ctx, download.Config{Kind: "qbittorrent", URL: qbit.URL, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			rs := &requests.Store{DB: db, Books: &books.Store{DB: db}}
			req, err := rs.Create(ctx, audible.Product{ASIN: "B09V3GDQCV", Title: "The Twist of a Knife", Authors: []string{"Anthony Horowitz"},
				Narrators: []string{"Rory Kinnear"}, Series: []audible.Series{{Name: "A Hawthorne and Horowitz Mystery", Sequence: "4"}}, RuntimeMin: 1}, 0, true)
			if err != nil {
				t.Fatal(err)
			}

			downloads := t.TempDir()
			copyDir(t, "testdata/mp3book", filepath.Join(downloads, "Twist [MP3]"))
			now := time.Now().Unix()
			db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, client_ref, title, protocol, status, progress, last_progress_at, content_path, created_at, updated_at)
				VALUES (?, ?, 'abc123', 'Twist [MP3]', 'torrent', 'completed', 1, ?, ?, ?, ?)`, req.ID, cl.ID, now, filepath.Join(downloads, "Twist [MP3]"), now, now)
			rs.SetStatus(ctx, req.ID, requests.Downloaded, "")

			media := t.TempDir()
			var imported atomic.Bool
			w := &Worker{Requests: rs, Clients: clients, MediaDir: func() string { return media }, WorkDir: func() string { return filepath.Join(downloads, ".llibro-work") },
				Log: slog.New(slog.NewTextHandler(io.Discard, nil)), OnImported: func(context.Context) { imported.Store(true) }}
			w.pass(ctx)

			req, _ = rs.Get(ctx, req.ID)
			if req.Status != requests.Available {
				t.Fatalf("status %s: %s", req.Status, req.Detail)
			}
			want := filepath.Join(media, "Anthony Horowitz", "A Hawthorne and Horowitz Mystery", "Book 4 - The Twist of a Knife", "The Twist of a Knife.m4b")
			if _, err := os.Stat(want); err != nil {
				t.Fatalf("not placed: %v (detail %q)", err, req.Detail)
			}
			for _, side := range []string{"metadata.json", "cover.jpg"} {
				if _, err := os.Stat(filepath.Join(filepath.Dir(want), side)); err != nil {
					t.Errorf("missing %s", side)
				}
			}
			if got, _ := removed.Load().(string); got != "abc123 deleteFiles=true" {
				t.Errorf("download not removed from client: %q", got)
			}
			if !imported.Load() {
				t.Error("library rescan not triggered")
			}
			if ents, _ := os.ReadDir(filepath.Join(downloads, ".llibro-work")); len(ents) != 0 {
				t.Errorf("work dir not cleaned: %v", ents)
			}
			if !strings.Contains(req.Detail, "Book 4 - The Twist of a Knife") {
				t.Errorf("detail %q", req.Detail)
			}
		})
	}
}

func TestKeepSeedingLeavesTorrent(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			var deletes atomic.Int32
			qbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v2/torrents/delete" {
					deletes.Add(1)
				}
			}))
			defer qbit.Close()
			clients := &download.Store{DB: db, Box: secret.New(make([]byte, 32))}
			cl, err := clients.Save(ctx, download.Config{Kind: "qbittorrent", URL: qbit.URL, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			keep := true
			w := &Worker{Requests: &requests.Store{DB: db, Books: &books.Store{DB: db}}, Clients: clients,
				Log: slog.New(slog.NewTextHandler(io.Discard, nil)), KeepSeeding: func() bool { return keep }}
			torrent := requests.Download{ID: 1, ClientID: cl.ID, Ref: "abc", Protocol: "torrent"}

			w.removeDownload(ctx, torrent)
			if deletes.Load() != 0 {
				t.Fatal("torrent removed although Keep Seeding is on")
			}
			keep = false
			w.removeDownload(ctx, torrent)
			if deletes.Load() != 1 {
				t.Fatal("torrent not removed with Keep Seeding off")
			}
			// MyAnonamouse still has to seed, even with Keep Seeding off
			// and no seed time set.
			mam := torrent
			mam.Indexer = "MyAnonamouse"
			w.removeDownload(ctx, mam)
			if deletes.Load() != 1 {
				t.Fatal("MyAnonamouse torrent removed before its seed time")
			}
		})
	}
}

// A finished MyAnonamouse download that Llibro cannot use still has to
// seed. Throwing the book away must leave the torrent and its files.
func TestDiscardKeepsMamTorrent(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			var deletes, limits atomic.Int32
			qbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v2/torrents/delete":
					deletes.Add(1)
				case "/api/v2/torrents/setShareLimits":
					limits.Add(1)
				}
			}))
			defer qbit.Close()
			clients := &download.Store{DB: db, Box: secret.New(make([]byte, 32))}
			cl, err := clients.Save(ctx, download.Config{Kind: "qbittorrent", URL: qbit.URL, Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			rs := &requests.Store{DB: db, Books: &books.Store{DB: db}}
			w := &Worker{Requests: rs, Clients: clients, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

			add := func(title, indexer, hash string) (requests.Request, requests.Download) {
				t.Helper()
				req, err := rs.Create(ctx, audible.Product{ASIN: hash[:10], Title: title, Authors: []string{"Author"}, RuntimeMin: 60}, 0, true)
				if err != nil {
					t.Fatal(err)
				}
				now := time.Now().Unix()
				if _, err := db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, client_ref, title, indexer, protocol, status, progress, last_progress_at, content_path, created_at, updated_at)
					VALUES (?, ?, ?, ?, ?, 'torrent', 'completed', 1, ?, '/downloads/book', ?, ?)`,
					req.ID, cl.ID, hash, title, indexer, now, now, now); err != nil {
					t.Fatal(err)
				}
				req, err = rs.Get(ctx, req.ID)
				if err != nil || req.Download == nil {
					t.Fatalf("download: %+v %v", req, err)
				}
				return req, *req.Download
			}

			req, d := add("Kept", "MyAnonamouse", "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			w.discard(ctx, req, d, "its audio is damaged")
			if deletes.Load() != 0 {
				t.Fatal("MyAnonamouse torrent removed after the download was thrown away")
			}
			if limits.Load() == 0 {
				t.Fatal("MyAnonamouse torrent kept without lifting share limits")
			}
			// It isn't kept forever: two weeks on, it goes.
			if due, err := rs.SeedingDone(ctx, time.Now().Add(13*24*time.Hour)); err != nil || len(due) != 0 {
				t.Fatalf("due before two weeks: %+v %v", due, err)
			}
			if due, err := rs.SeedingDone(ctx, time.Now().Add(15*24*time.Hour)); err != nil || len(due) != 1 || due[0].ID != d.ID {
				t.Fatalf("not due after two weeks: %+v %v", due, err)
			}

			req, d = add("Thrown", "Fake", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
			w.discard(ctx, req, d, "its audio is damaged")
			if deletes.Load() != 1 {
				t.Fatal("ordinary torrent not removed after the download was thrown away")
			}
		})
	}
}

// A download much shorter than the requested edition is kept aside as
// "other version", the request isn't fulfilled, and the admin is asked.
func TestWrongVersionKeptAside(t *testing.T) {
	needFFmpeg(t)
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	qbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer qbit.Close()
	clients := &download.Store{DB: db, Box: secret.New(make([]byte, 32))}
	cl, err := clients.Save(ctx, download.Config{Kind: "qbittorrent", URL: qbit.URL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	rs := &requests.Store{DB: db, Books: &books.Store{DB: db}}
	// Asks for a 2-hour edition; the test audio is seconds long.
	req, err := rs.Create(ctx, audible.Product{ASIN: "B09V3GDQCV", Title: "The Twist of a Knife", Authors: []string{"Anthony Horowitz"}, RuntimeMin: 120}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	downloads := t.TempDir()
	copyDir(t, "testdata/mp3book", filepath.Join(downloads, "Twist"))
	now := time.Now().Unix()
	db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, client_ref, title, protocol, status, progress, last_progress_at, content_path, created_at, updated_at)
		VALUES (?, ?, 'abc', 'Twist', 'torrent', 'completed', 1, ?, ?, ?, ?)`, req.ID, cl.ID, now, filepath.Join(downloads, "Twist"), now, now)
	rs.SetStatus(ctx, req.ID, requests.Downloaded, "")

	media := t.TempDir()
	var gotFolder string
	w := &Worker{Requests: rs, Clients: clients, MediaDir: func() string { return media }, WorkDir: func() string { return filepath.Join(downloads, ".work") },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		OnWrongVersion: func(ctx context.Context, r requests.Request, folder string, gotSec int) {
			gotFolder = folder
			rs.WrongVersion(ctx, r, "too short")
		}}
	w.pass(ctx)
	if !strings.Contains(gotFolder, "(other version") {
		t.Fatalf("wrong version not reported or not set aside: %q", gotFolder)
	}
	if _, err := os.Stat(filepath.Join(media, gotFolder)); err != nil {
		t.Fatalf("copy not kept: %v", err)
	}
	if r, _ := rs.Get(ctx, req.ID); r.Status != requests.Searching {
		t.Fatalf("request should search again, is %s", r.Status)
	}
}

// Another narration of a book in the library goes beside the main copy,
// folder and file both named like it (as Preview Rename names versions),
// not after the edition's own title ("… (Narrated by Stephen Fry)").
func TestAddVersionNamedLikeMainCopy(t *testing.T) {
	needFFmpeg(t)
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	qbit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer qbit.Close()
	clients := &download.Store{DB: db, Box: secret.New(make([]byte, 32))}
	cl, err := clients.Save(ctx, download.Config{Kind: "qbittorrent", URL: qbit.URL, Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	rs := &requests.Store{DB: db, Books: &books.Store{DB: db}}
	media := t.TempDir()

	// The main copy, already in the library.
	mainRef := "J.K. Rowling/Harry Potter/Book 2 - Harry Potter and the Chamber of Secrets, Book 2"
	mainFile := "Harry Potter and the Chamber of Secrets, Book 2.m4b"
	os.MkdirAll(filepath.Join(media, mainRef), 0o755)
	os.WriteFile(filepath.Join(media, mainRef, mainFile), []byte("x"), 0o644)
	first, err := rs.Create(ctx, audible.Product{ASIN: "B017V4IWVG", Title: "Harry Potter and the Chamber of Secrets, Book 2", Authors: []string{"J.K. Rowling"},
		Narrators: []string{"Jim Dale"}, Series: []audible.Series{{Name: "Harry Potter", Sequence: "2"}}, RuntimeMin: 1}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, title, author, narrator, audio_files, scanned_at, book_id) VALUES ('disk', ?, 'x', 'y', 'Jim Dale', 1, 'x', ?)`, mainRef, first.BookID); err != nil {
		t.Fatal(err)
	}

	// Stephen Fry's edition, added as a version of the same book.
	req, err := rs.CreateWith(ctx, audible.Product{ASIN: "B0FRYCOS02", Title: "Harry Potter and the Chamber of Secrets (Narrated by Stephen Fry)", Authors: []string{"J.K. Rowling"},
		Narrators: []string{"Stephen Fry"}, Series: []audible.Series{{Name: "Harry Potter", Sequence: "2"}}, RuntimeMin: 1}, 0, requests.CreateOpts{Approved: true, AddVersion: true})
	if err != nil {
		t.Fatal(err)
	}
	db.Exec(ctx, "UPDATE requests SET book_id = ? WHERE id = ?", first.BookID, req.ID)
	downloads := t.TempDir()
	copyDir(t, "testdata/mp3book", filepath.Join(downloads, "Fry"))
	now := time.Now().Unix()
	db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, client_ref, title, protocol, status, progress, last_progress_at, content_path, created_at, updated_at)
		VALUES (?, ?, 'abc', 'Fry', 'torrent', 'completed', 1, ?, ?, ?, ?)`, req.ID, cl.ID, now, filepath.Join(downloads, "Fry"), now, now)
	rs.SetStatus(ctx, req.ID, requests.Downloaded, "")

	w := &Worker{Requests: rs, Clients: clients, MediaDir: func() string { return media }, WorkDir: func() string { return filepath.Join(downloads, ".work") },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w.pass(ctx)

	want := filepath.Join(media, mainRef+" (Stephen Fry)", mainFile)
	if _, err := os.Stat(want); err != nil {
		r, _ := rs.Get(ctx, req.ID)
		found, _ := filepath.Glob(filepath.Join(media, "J.K. Rowling", "*", "*", "*.m4b"))
		t.Fatalf("not at %s: %v (status %s %q; m4b files %v)", want, err, r.Status, r.Detail, found)
	}
	// And the copy you had is named for its narrator now there are two.
	if _, err := os.Stat(filepath.Join(media, mainRef+" (Jim Dale)", mainFile)); err != nil {
		t.Fatalf("main copy not renamed: %v", err)
	}
	var ref string
	db.QueryRow(ctx, "SELECT ref FROM library_items WHERE book_id = ?", first.BookID).Scan(&ref)
	if ref != mainRef+" (Jim Dale)" {
		t.Fatalf("library item still at %q", ref)
	}
}
