package requests

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/indexer"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

func torrentFor(name string) ([]byte, string) {
	info := fmt.Sprintf("d6:lengthi42e4:name%d:%s12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae", len(name), name)
	sum := sha1.Sum([]byte(info))
	return []byte("d4:info" + info + "e"), hex.EncodeToString(sum[:])
}

// world is a fake Prowlarr + qBittorrent.
type world struct {
	mu       sync.Mutex
	releases []map[string]any
	torrents map[string]string         // hash → name
	state    map[string]map[string]any // hash → qbit info
	removed  []string
	refuse   map[string]int // download name → HTTP status
	fetched  []string
	srv      *httptest.Server
}

func newWorld(t *testing.T) *world {
	w := &world{torrents: map[string]string{}, state: map[string]map[string]any{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/search", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		json.NewEncoder(rw).Encode(w.releases)
	})
	mux.HandleFunc("/dl/{name}", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.fetched = append(w.fetched, r.PathValue("name"))
		code := w.refuse[r.PathValue("name")]
		w.mu.Unlock()
		if code != 0 {
			http.Error(rw, "refused", code)
			return
		}
		b, _ := torrentFor(r.PathValue("name"))
		rw.Write(b)
	})
	mux.HandleFunc("/api/v2/torrents/categories", func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte(`{"llibro":{}}`)) })
	mux.HandleFunc("/api/v2/torrents/add", func(rw http.ResponseWriter, r *http.Request) {
		r.ParseMultipartForm(1 << 20)
		f, _, _ := r.FormFile("torrents")
		b, _ := io.ReadAll(f)
		h, _ := download.InfoHash(b)
		w.mu.Lock()
		w.state[h] = map[string]any{"hash": h, "state": "downloading", "progress": 0.1, "content_path": "/downloads/torrents/" + h}
		w.mu.Unlock()
		rw.Write([]byte("Ok."))
	})
	mux.HandleFunc("/api/v2/torrents/info", func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		defer w.mu.Unlock()
		var out []map[string]any
		for _, h := range strings.Split(r.URL.Query().Get("hashes"), "|") {
			if s, ok := w.state[h]; ok {
				out = append(out, s)
			}
		}
		json.NewEncoder(rw).Encode(out)
	})
	mux.HandleFunc("/api/v2/torrents/delete", func(rw http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		w.mu.Lock()
		w.removed = append(w.removed, r.FormValue("hashes"))
		delete(w.state, r.FormValue("hashes"))
		w.mu.Unlock()
	})
	w.srv = httptest.NewServer(mux)
	t.Cleanup(w.srv.Close)
	return w
}

func (w *world) release(name string, seeders int) map[string]any {
	return map[string]any{"title": name, "size": 300 << 20, "seeders": seeders, "protocol": "torrent", "indexer": "Fake",
		"guid": "guid-" + name, "downloadUrl": w.srv.URL + "/dl/" + strings.ReplaceAll(name, " ", "_")}
}

func (w *world) set(hash string, kv map[string]any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for k, v := range kv {
		w.state[hash][k] = v
	}
}

func setup(t *testing.T, db *store.DB, w *world) (*Store, *Worker) {
	ctx := context.Background()
	box := secret.New(make([]byte, 32))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	idx := &indexer.Store{DB: db, Box: box, Log: log}
	if _, err := idx.Save(ctx, indexer.Config{Kind: "prowlarr", URL: w.srv.URL, APIKey: "k", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	cl := &download.Store{DB: db, Box: box}
	if _, err := cl.Save(ctx, download.Config{Kind: "qbittorrent", URL: w.srv.URL, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	s := &Store{DB: db, Books: &books.Store{DB: db}}
	return s, &Worker{Store: s, Indexers: idx, Clients: cl, Log: log}
}

var twist = audible.Product{ASIN: "B09V3GDQCV", Title: "The Twist of a Knife", Authors: []string{"Anthony Horowitz"}, Narrators: []string{"Rory Kinnear"},
	Series: []audible.Series{{Name: "A Hawthorne and Horowitz Mystery", Sequence: "4"}}, RuntimeMin: 511, Language: "english"}

func TestRequestLifecycle(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s, wk := setup(t, db, w)
			wk.StallAfter = time.Hour

			r, err := s.Create(ctx, twist, 0, true)
			if err != nil || r.Status != Searching {
				t.Fatalf("create: %+v %v", r, err)
			}
			// The same book again (even another edition's ASIN) is refused.
			other := twist
			other.ASIN = "B0SOMEOTHER"
			if _, err := s.Create(ctx, other, 0, true); err != ErrRequested {
				t.Fatalf("duplicate request: %v", err)
			}

			// Nothing on the indexer yet: waits and will search again.
			wk.pass(ctx)
			if r, _ = s.Get(ctx, r.ID); r.Status != Waiting {
				t.Fatalf("no releases: %s %s", r.Status, r.Detail)
			}

			// Two releases appear; the better one (more seeders) is grabbed.
			good := "Anthony Horowitz - The Twist of a Knife m4b"
			okish := "The Twist of a Knife - Anthony Horowitz mp3"
			w.mu.Lock()
			w.releases = []map[string]any{w.release(okish, 2), w.release(good, 30)}
			w.mu.Unlock()
			db.Exec(ctx, "UPDATE requests SET next_search_at = 0 WHERE id = ?", r.ID)
			wk.pass(ctx)
			r, _ = s.Get(ctx, r.ID)
			if r.Status != Downloading || r.Download == nil || r.Download.Title != good {
				t.Fatalf("grab: %s %s %+v", r.Status, r.Detail, r.Download)
			}
			_, goodHash := torrentFor(strings.ReplaceAll(good, " ", "_"))
			wk.pass(ctx) // first look at the download records its progress

			// It stalls: no progress for longer than StallAfter.
			db.Exec(ctx, "UPDATE downloads SET last_progress_at = ? WHERE id = ?", time.Now().Add(-2*time.Hour).Unix(), r.Download.ID)
			w.set(goodHash, map[string]any{"state": "stalledDL"})
			wk.pass(ctx) // drops it…
			wk.pass(ctx) // …and grabs the next release
			r, _ = s.Get(ctx, r.ID)
			if r.Status != Downloading || r.Download.Title != okish || r.Attempts != 1 {
				t.Fatalf("after stall: %s %q attempts=%d", r.Status, r.Download.Title, r.Attempts)
			}
			if len(w.removed) != 1 || w.removed[0] != goodHash {
				t.Fatalf("stalled torrent not removed: %v", w.removed)
			}
			var blocked int
			db.QueryRow(ctx, "SELECT count(*) FROM blocklist WHERE book_id = ?", r.BookID).Scan(&blocked)
			if blocked != 1 {
				t.Fatalf("blocklist = %d", blocked)
			}

			// It finishes.
			_, okHash := torrentFor(strings.ReplaceAll(okish, " ", "_"))
			w.set(okHash, map[string]any{"state": "stalledUP", "progress": 1.0})
			wk.pass(ctx)
			r, _ = s.Get(ctx, r.ID)
			if r.Status != Downloaded || r.Download.Path != "/downloads/torrents/"+okHash {
				t.Fatalf("finished: %s %+v", r.Status, r.Download)
			}
		})
	}
}

func TestVIPRefusalTriesAnotherSource(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s, wk := setup(t, storetest.DBs(t)["sqlite"], w)
	vip := "Anthony Horowitz - The Twist of a Knife [VIP] m4b"
	again := "Anthony Horowitz - The Twist of a Knife [VIP] copy m4b"
	other := "The Twist of a Knife - Anthony Horowitz mp3"
	w.refuse = map[string]int{
		strings.ReplaceAll(vip, " ", "_"):   500,
		strings.ReplaceAll(again, " ", "_"): 500,
	}
	from := func(name, indexer string, seeders int) map[string]any {
		rel := w.release(name, seeders)
		rel["indexer"] = indexer
		return rel
	}
	w.releases = []map[string]any{
		from(vip, "MyAnonamouse", 40),
		from(again, "MyAnonamouse", 30),
		from(other, "Knaben", 5),
	}
	r, _ := s.Create(ctx, twist, 0, true)
	wk.pass(ctx)
	r, _ = s.Get(ctx, r.ID)
	if r.Status != Downloading || r.Download == nil || r.Download.Title != other || r.Download.Indexer != "Knaben" {
		t.Fatalf("grab: %s %s %+v", r.Status, r.Detail, r.Download)
	}
	if slices.Contains(w.fetched, strings.ReplaceAll(again, " ", "_")) {
		t.Fatalf("fetched another VIP torrent after the first was refused: %v", w.fetched)
	}
}

func TestVIPRefusalKeepsWaiting(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s, wk := setup(t, storetest.DBs(t)["sqlite"], w)
	vip := "Anthony Horowitz - The Twist of a Knife [VIP] m4b"
	w.refuse = map[string]int{strings.ReplaceAll(vip, " ", "_"): 500}
	rel := w.release(vip, 40)
	rel["indexer"] = "MyAnonamouse"
	w.releases = []map[string]any{rel}
	r, _ := s.Create(ctx, twist, 0, true)
	wk.pass(ctx)
	r, _ = s.Get(ctx, r.ID)
	if r.Status != Waiting || !strings.Contains(r.Detail, "VIP torrent was refused") || !strings.Contains(r.Detail, "Searching again") {
		t.Fatalf("only VIP: %s %s", r.Status, r.Detail)
	}
}

func TestGivesUpAfterMaxAttempts(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s, wk := setup(t, storetest.DBs(t)["sqlite"], w)
	var rel []map[string]any
	for i := range 4 {
		rel = append(rel, w.release(fmt.Sprintf("Anthony Horowitz - The Twist of a Knife v%d mp3", i), 5))
	}
	w.releases = rel
	r, _ := s.Create(ctx, twist, 0, true)
	for range 3 {
		wk.pass(ctx)
		r, _ = s.Get(ctx, r.ID)
		if r.Status != Downloading {
			break
		}
		w.set(r.Download.Ref, map[string]any{"state": "error"})
		wk.pass(ctx)
	}
	r, _ = s.Get(ctx, r.ID)
	if r.Status != Failed || !strings.Contains(r.Detail, "Gave up after 3") {
		t.Fatalf("%s: %s", r.Status, r.Detail)
	}
}

func TestPendingNeedsApproval(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	s, wk := setup(t, storetest.DBs(t)["sqlite"], w)
	w.releases = []map[string]any{w.release("Anthony Horowitz - The Twist of a Knife m4b", 9)}
	r, _ := s.Create(ctx, twist, 0, false)
	wk.pass(ctx)
	if r, _ = s.Get(ctx, r.ID); r.Status != Pending {
		t.Fatalf("searched before approval: %s", r.Status)
	}
}

// Two books later found to be one: only one active request survives.
func TestMergeKeepsOneRequest(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s, _ := setup(t, db, w)
			// Known only by ISBN vs only by title: two separate books at first.
			a, err := s.Create(ctx, audible.Product{ASIN: "1473591155", Title: "Mystery Title Zebra", Authors: []string{"Someone Else"}}, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			b, err := s.Create(ctx, audible.Product{ASIN: "B0LINEKILL", Title: "A Line to Kill", Authors: []string{"Anthony Horowitz"}}, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			// A record linking both: books merge.
			if _, err := s.Books.Resolve(ctx, books.Record{ISBN: "1473591155", ASIN: "B0LINEKILL"}); err != nil {
				t.Fatal(err)
			}
			a, _ = s.Get(ctx, a.ID)
			b, _ = s.Get(ctx, b.ID)
			if a.BookID != b.BookID {
				t.Fatalf("not merged: %d %d", a.BookID, b.BookID)
			}
			if (a.Status == Cancelled) == (b.Status == Cancelled) {
				t.Fatalf("want exactly one cancelled: %s / %s", a.Status, b.Status)
			}
		})
	}
}

func TestQuota(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s, _ := setup(t, db, newWorld(t))
			var uid int64
			if err := db.QueryRow(ctx, "INSERT INTO users (username, provider, role) VALUES ('reader', 'local', 'user') RETURNING id").Scan(&uid); err != nil {
				t.Fatal(err)
			}
			if q, _ := s.QuotaFor(ctx, uid, false); q.Limit != 0 || q.Full() {
				t.Fatalf("default should be unlimited: %+v", q)
			}
			if err := s.SaveLimits(ctx, Limits{Count: 2, Days: 7}); err != nil {
				t.Fatal(err)
			}
			mk := func(asin, title string) Request {
				r, err := s.Create(ctx, audible.Product{ASIN: asin, Title: title, Authors: []string{"A Writer"}}, uid, false)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			mk("B000000001", "Book One")
			r2 := mk("B000000002", "Book Two")
			if q, _ := s.QuotaFor(ctx, uid, false); !q.Full() || q.Used != 2 {
				t.Fatalf("after two: %+v", q)
			}
			// A denied request gives the slot back.
			s.SetStatus(ctx, r2.ID, Denied, "no")
			if q, _ := s.QuotaFor(ctx, uid, false); q.Full() {
				t.Fatalf("denied still counted: %+v", q)
			}
			// Admins are never limited; a personal 0 means unlimited.
			if q, _ := s.QuotaFor(ctx, uid, true); q.Limit != 0 {
				t.Fatalf("admin limited: %+v", q)
			}
			db.Exec(ctx, "UPDATE users SET request_limit = 0 WHERE id = ?", uid)
			mk("B000000003", "Book Three")
			if q, _ := s.QuotaFor(ctx, uid, false); q.Full() || q.Limit != 0 {
				t.Fatalf("personal unlimited: %+v", q)
			}
			if err := s.SaveLimits(ctx, Limits{Count: -1, Days: 7}); err == nil {
				t.Fatal("accepted a negative limit")
			}
		})
	}
}

// A book in the library can only be requested again as a replacement; a
// held request isn't searched automatically.
func TestReplaceAndHold(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s, wk := setup(t, db, w)
			bookID, err := s.Books.Resolve(ctx, twist.Record())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, book_id, title, author, audio_files, scanned_at)
				VALUES ('disk', 'Anthony Horowitz/Twist', ?, 'The Twist of a Knife', 'Anthony Horowitz', 1, 'x')`, bookID); err != nil {
				t.Fatal(err)
			}
			if _, err := s.Create(ctx, twist, 0, true); !errors.Is(err, ErrInLibrary) {
				t.Fatalf("plain request for a book we have: %v", err)
			}
			v, err := s.CreateWith(ctx, twist, 0, CreateOpts{Approved: true, AddVersion: true})
			if err != nil || !v.AddVersion {
				t.Fatalf("version request for a book we have: %+v %v", v, err)
			}
			db.Exec(ctx, "UPDATE requests SET status = 'cancelled' WHERE id = ?", v.ID)
			r, err := s.CreateWith(ctx, twist, 0, CreateOpts{Approved: true, Replace: true, Hold: true})
			if err != nil || !r.Replace || r.Status != Waiting {
				t.Fatalf("replace+hold: %+v %v", r, err)
			}
			w.releases = []map[string]any{w.release("Anthony Horowitz - The Twist of a Knife m4b", 9)}
			wk.pass(ctx)
			if r, _ = s.Get(ctx, r.ID); r.Status != Waiting || r.Download != nil {
				t.Fatalf("held request was searched: %s", r.Status)
			}
		})
	}
}

// A book you have in another version, with a version request running:
// asking again (e.g. grabbing a release for it) finds that request instead
// of refusing because the book is in the library.
func TestActiveRequestBeforeInLibrary(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	w := newWorld(t)
	s, _ := setup(t, db, w)
	bookID, _ := s.Books.Resolve(ctx, twist.Record())
	db.Exec(ctx, `INSERT INTO library_items (source, ref, book_id, title, author, audio_files, scanned_at) VALUES ('disk', 'x', ?, 't', 'a', 1, 'x')`, bookID)
	v, err := s.CreateWith(ctx, twist, 0, CreateOpts{Approved: true, AddVersion: true})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.CreateWith(ctx, twist, 0, CreateOpts{Approved: true, Hold: true})
	if !errors.Is(err, ErrRequested) || got.ID != v.ID {
		t.Fatalf("want the running version request, got %+v %v", got, err)
	}
}

// A version request keeps its note, and approving it can switch it to a
// replacement (the admin's choice).
func TestVersionRequestNoteAndUse(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s, _ := setup(t, db, newWorld(t))
			r, err := s.CreateWith(ctx, twist, 0, CreateOpts{AddVersion: true, Note: "Prefer this narrator"})
			if err != nil || r.Status != Pending || r.Note != "Prefer this narrator" {
				t.Fatalf("created %+v %v", r, err)
			}
			if err := s.SetUse(ctx, r.ID, true); err != nil {
				t.Fatal(err)
			}
			if r, _ = s.Get(ctx, r.ID); !r.Replace || r.AddVersion {
				t.Fatalf("after replace: replace=%v version=%v", r.Replace, r.AddVersion)
			}
			s.SetUse(ctx, r.ID, false)
			if r, _ = s.Get(ctx, r.ID); r.Replace || !r.AddVersion {
				t.Fatalf("after version: replace=%v version=%v", r.Replace, r.AddVersion)
			}
		})
	}
}

// A finished torrent scheduled to seed comes due only once its time is up,
// and not again after it's removed.
func TestSeedSchedule(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s, wk := setup(t, db, w)
			r, _ := s.Create(ctx, twist, 0, true)
			w.mu.Lock()
			w.releases = []map[string]any{w.release("Anthony Horowitz - The Twist of a Knife m4b", 9)}
			w.mu.Unlock()
			wk.pass(ctx)
			if r, _ = s.Get(ctx, r.ID); r.Download == nil {
				t.Fatalf("no download: %s %s", r.Status, r.Detail)
			}
			at := time.Now().Add(5 * time.Minute)
			if err := s.SeedUntil(ctx, r.Download.ID, at); err != nil {
				t.Fatal(err)
			}
			if due, _ := s.SeedingDone(ctx, time.Now()); len(due) != 0 {
				t.Fatalf("due too early: %+v", due)
			}
			due, _ := s.SeedingDone(ctx, at.Add(time.Second))
			if len(due) != 1 || due[0].ID != r.Download.ID || due[0].Ref == "" {
				t.Fatalf("due: %+v", due)
			}
			s.SeedingRemoved(ctx, due[0].ID)
			if due, _ := s.SeedingDone(ctx, at.Add(time.Hour)); len(due) != 0 {
				t.Fatalf("due again after removal: %+v", due)
			}
		})
	}
}

// Grab from a book's page: the release picked from that page's search is
// grabbed even when the indexer gives it a new id on the next search; one
// no search has any more is refused.
func TestGrabFromBookPage(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	w := newWorld(t)
	s, wk := setup(t, db, w)
	name := "Anthony Horowitz - The Twist of a Knife m4b"
	w.releases = []map[string]any{w.release(name, 9)}
	shown, err := wk.Indexers.Find(ctx, indexer.Target{Title: twist.Title, Authors: twist.Authors, RuntimeMin: twist.RuntimeMin, Language: "english"})
	if err != nil || len(shown.Verdicts) == 0 {
		t.Fatalf("search: %+v %v", shown, err)
	}
	wk.RememberSearch(twist.ASIN, shown)
	guid := shown.Verdicts[0].GUID
	// The indexer now gives it another id.
	rel := w.release(name, 9)
	rel["guid"] = "new-id"
	w.releases = []map[string]any{rel}

	r, err := s.CreateWith(ctx, twist, 0, CreateOpts{Approved: true, Hold: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := wk.GrabGUID(ctx, r, guid, name); err != nil {
		t.Fatalf("grab from the page's search: %v", err)
	}
	if r, _ = s.Get(ctx, r.ID); r.Status != Downloading {
		t.Fatalf("status %s", r.Status)
	}

	// Not kept, but found again by name.
	s.DB.Exec(ctx, "UPDATE requests SET status = 'cancelled' WHERE id = ?", r.ID)
	wk.byBook = map[string]cachedSearch{}
	r2, err := s.CreateWith(ctx, twist, 0, CreateOpts{Approved: true, Hold: true})
	if err != nil {
		t.Fatal(err)
	}
	w.releases[0]["downloadUrl"] = w.srv.URL + "/dl/other_" + "name"
	if err := wk.GrabGUID(ctx, r2, guid, name); err != nil {
		t.Fatalf("grab by name after a fresh search: %v", err)
	}
	if err := wk.GrabGUID(ctx, r2, "gone", "Gone From The Indexer"); err == nil {
		t.Fatal("grabbed a release no search has")
	}
}

// A finished MyAnonamouse download still has to seed after Llibro drops it.
func TestDropDownloadKeepsCompletedMam(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s, wk := setup(t, db, w)
			r, err := s.Create(ctx, twist, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			cl, err := wk.Clients.List(ctx)
			if err != nil || len(cl) != 1 {
				t.Fatalf("clients: %+v %v", cl, err)
			}
			now := time.Now().Unix()
			hash := "cccccccccccccccccccccccccccccccccccccccc"
			if _, err := db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, client_ref, title, guid, info_hash, indexer, protocol, status, progress, last_progress_at, created_at, updated_at)
				VALUES (?, ?, ?, 'mam book', 'guid-mam', ?, 'MyAnonamouse', 'torrent', 'completed', 1, ?, ?, ?)`,
				r.ID, cl[0].ID, hash, hash, now, now, now); err != nil {
				t.Fatal(err)
			}
			r, err = s.Get(ctx, r.ID)
			if err != nil || r.Download == nil {
				t.Fatalf("download: %+v %v", r, err)
			}
			wk.dropDownload(ctx, r, *r.Download, "replaced by a hand-picked release", false)
			w.mu.Lock()
			removed := append([]string{}, w.removed...)
			w.mu.Unlock()
			if len(removed) != 0 {
				t.Fatalf("MyAnonamouse torrent removed: %v", removed)
			}

			r2, err := s.Create(ctx, audible.Product{ASIN: "B0OTHERBOOK", Title: "Other", Authors: []string{"Author"}, RuntimeMin: 60}, 0, true)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(ctx, `INSERT INTO downloads (request_id, client_id, client_ref, title, guid, info_hash, indexer, protocol, status, progress, last_progress_at, created_at, updated_at)
				VALUES (?, ?, 'dddddddddddddddddddddddddddddddddddddddd', 'other', 'guid-other', 'dddddddddddddddddddddddddddddddddddddddd', 'Fake', 'torrent', 'downloading', 0.2, ?, ?, ?)`,
				r2.ID, cl[0].ID, now, now, now); err != nil {
				t.Fatal(err)
			}
			r2, _ = s.Get(ctx, r2.ID)
			wk.dropDownload(ctx, r2, *r2.Download, "stalled", false)
			w.mu.Lock()
			removed = append([]string{}, w.removed...)
			w.mu.Unlock()
			if len(removed) != 1 {
				t.Fatalf("ordinary torrent not removed: %v", removed)
			}
		})
	}
}
