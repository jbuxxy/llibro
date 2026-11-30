package library

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

// fakeABS is just enough of Audiobookshelf: users with progress, items
// (some missing), per-user keys and progress writes.
type fakeABS struct {
	mu       sync.Mutex
	users    []abs.UserProgress
	items    map[string]abs.ItemInfo
	keys     map[string]string // key → user ID
	deleted  int
	progress map[string]map[string]float64 // user → item → seconds
	finished map[string]map[string]bool
}

func (f *fakeABS) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch {
	case r.Method == "GET" && r.URL.Path == "/api/users":
		var list []abs.UserProgress
		for _, u := range f.users {
			list = append(list, abs.UserProgress{ID: u.ID, Username: u.Username}) // no progress in the list
		}
		json.NewEncoder(w).Encode(map[string]any{"users": list})
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/users/"):
		for _, u := range f.users {
			if u.ID == strings.TrimPrefix(r.URL.Path, "/api/users/") {
				json.NewEncoder(w).Encode(u)
				return
			}
		}
		http.NotFound(w, r)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/items/"):
		it, ok := f.items[strings.TrimPrefix(r.URL.Path, "/api/items/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(it)
	case r.Method == "POST" && r.URL.Path == "/api/api-keys":
		var body struct {
			UserID string `json:"userId"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		k := "key-" + body.UserID
		f.keys[k] = body.UserID
		json.NewEncoder(w).Encode(map[string]any{"apiKey": map[string]string{"id": "id-" + body.UserID, "apiKey": k}})
	case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/api-keys/"):
		f.deleted++
	case r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, "/api/me/progress/"):
		user, ok := f.keys[auth]
		if !ok {
			http.Error(w, "not a user key", http.StatusUnauthorized)
			return
		}
		var body struct {
			CurrentTime float64 `json:"currentTime"`
			IsFinished  bool    `json:"isFinished"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		item := strings.TrimPrefix(r.URL.Path, "/api/me/progress/")
		if f.progress[user] == nil {
			f.progress[user], f.finished[user] = map[string]float64{}, map[string]bool{}
		}
		f.progress[user][item], f.finished[user][item] = body.CurrentTime, body.IsFinished
	default:
		http.NotFound(w, r)
	}
}

func TestCarryABSProgress(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	bs := &books.Store{DB: db}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	sc := &Scanner{DB: db, Books: bs, Log: log}

	// The library now: a renamed book, and a four-book series that used to
	// be one collection file.
	book := func(title string, seq string) int64 {
		it := work.Item{Title: title, Authors: []string{"Beth Brower"}}
		if seq != "" {
			it.Series = []work.Series{{Name: "Emma", Sequence: seq}}
		}
		id, err := bs.Resolve(ctx, books.Record{Item: it})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	solo := book("Solo Book", "")
	vols := []int64{book("Emma Vol. 1", "1"), book("Emma Vol. 2", "2"), book("Emma Vol. 3", "3"), book("Emma Vol. 4", "4")}
	secs := []int{1000, 2000, 3000, 4000}
	add := func(ref string, id int64, sec int) {
		if _, err := db.Exec(ctx, `INSERT INTO library_items (source, ref, book_id, title, author, audio_files, duration_sec, scanned_at)
			VALUES ('abs', ?, ?, '', '', 1, ?, 'x')`, ref, id, sec); err != nil {
			t.Fatal(err)
		}
	}
	add("new-solo", solo, 5000)
	for i, id := range vols {
		add("new-vol"+string(rune('1'+i)), id, secs[i])
	}

	item := func(id, path, title string, sec float64) abs.ItemInfo {
		var it abs.ItemInfo
		it.ID, it.Path, it.Missing = id, path, true
		it.Media.Metadata.Title, it.Media.Metadata.AuthorName, it.Media.Duration = title, "Beth Brower", sec
		return it
	}
	f := &fakeABS{
		items: map[string]abs.ItemInfo{
			"old-solo": item("old-solo", "/a/Beth Brower/Solo Book", "Solo Book", 5010),
			// The old collection file, named after one volume: 10000 s holds
			// all four (1000+2000+3000+4000).
			"old-coll": item("old-coll", "/a/Beth Brower/Emma Vol. 2", "Emma Vol. 2", 10000),
		},
		keys: map[string]string{}, progress: map[string]map[string]float64{}, finished: map[string]map[string]bool{},
	}
	f.users = []abs.UserProgress{
		{ID: "u1", Username: "ann", Progress: []abs.MediaProgress{
			{LibraryItemID: "old-solo", CurrentTime: 2505, Duration: 5010, LastUpdate: 100},
			// 4500 s into the collection: volumes 1 and 2 done, 1500 s into 3.
			{LibraryItemID: "old-coll", CurrentTime: 4500, Duration: 10000, LastUpdate: 200},
		}},
		{ID: "u2", Username: "bob", Progress: []abs.MediaProgress{
			{LibraryItemID: "old-solo", CurrentTime: 100, Duration: 5010, LastUpdate: 100},
			{LibraryItemID: "new-solo", CurrentTime: 900, Duration: 5000, LastUpdate: 300}, // newer, already on the new item
		}},
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := abs.New(srv.URL, "admin")

	// A dry run changes nothing.
	if n, err := sc.CarryABSProgress(ctx, c, false); err != nil || n != 4 {
		t.Fatalf("dry run: %d %v", n, err)
	}
	if len(f.progress) != 0 {
		t.Fatal("dry run wrote progress")
	}

	n, err := sc.CarryABSProgress(ctx, c, true)
	if err != nil || n != 4 {
		t.Fatalf("apply: %d %v", n, err)
	}
	ann := f.progress["u1"]
	// Same book, lengths 5010 vs 5000: the position scales with it.
	if got := ann["new-solo"]; got < 2498 || got > 2502 {
		t.Errorf("solo position %v", got)
	}
	if !f.finished["u1"]["new-vol1"] || !f.finished["u1"]["new-vol2"] || f.finished["u1"]["new-vol3"] {
		t.Errorf("collection finished flags %v", f.finished["u1"])
	}
	if ann["new-vol3"] != 1500 {
		t.Errorf("volume 3 position %v", ann["new-vol3"])
	}
	if _, ok := ann["new-vol4"]; ok {
		t.Error("volume 4 not reached yet but got progress")
	}
	if _, ok := f.progress["u2"]; ok {
		t.Error("bob's newer progress was overwritten")
	}
	if f.deleted != 1 {
		t.Errorf("per-user keys left behind: made %d, deleted %d", len(f.keys), f.deleted)
	}
}
