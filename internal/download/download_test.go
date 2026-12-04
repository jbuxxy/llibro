package download

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A tiny hand-made torrent: d8:announce..4:infod...ee
func sampleTorrent() ([]byte, string) {
	info := "d6:lengthi42e4:name8:book.m4b12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaae"
	t := "d8:announce16:http://tracker/x4:infod" + info[1:] + "e"
	sum := sha1.Sum([]byte(info))
	return []byte(t), hex.EncodeToString(sum[:])
}

func TestInfoHash(t *testing.T) {
	tor, want := sampleTorrent()
	got, err := InfoHash(tor)
	if err != nil || got != want {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
	if _, err := InfoHash([]byte("<html>not a torrent")); err == nil {
		t.Fatal("accepted html")
	}
}

func TestMagnetHash(t *testing.T) {
	if h := MagnetHash("magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=x"); h != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Fatal(h)
	}
	// base32 form of 20 zero bytes
	if h := MagnetHash("magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"); h != strings.Repeat("0", 40) {
		t.Fatal(h)
	}
}

func TestFetchRewritesLocalhostAndHashes(t *testing.T) {
	tor, want := sampleTorrent()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/5/download":
			w.Write(tor)
		case "/2/download":
			http.Redirect(w, r, "magnet:?xt=urn:btih:abcdef0123456789abcdef0123456789abcdef01", http.StatusFound)
		case "/1/download":
			w.Write([]byte(`<?xml version="1.0"?><nzb xmlns="http://www.newzbin.com/DTD/2003/nzb"></nzb>`))
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	// Prowlarr hands out 127.0.0.1 links; llibro must go to Prowlarr's real host.
	f, err := Fetch(ctx, "http://127.0.0.1:9696/5/download?apikey=x", "", "torrent", srv.URL, "Book")
	if err != nil || f.InfoHash != want || len(f.Torrent) == 0 {
		t.Fatalf("torrent: %+v %v", f.InfoHash, err)
	}
	f, err = Fetch(ctx, srv.URL+"/2/download", "", "torrent", "", "Book")
	if err != nil || f.Magnet == "" || f.InfoHash != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Fatalf("magnet redirect: %+v %v", f, err)
	}
	f, err = Fetch(ctx, srv.URL+"/1/download", "", "usenet", "", "Book")
	if err != nil || len(f.NZB) == 0 {
		t.Fatalf("nzb: %v", err)
	}
	if _, err := Fetch(ctx, srv.URL+"/nope", "", "torrent", "", "Book"); err == nil {
		t.Fatal("404 accepted")
	}
}

// Fake qBittorrent: add, states, remove.
func TestQbit(t *testing.T) {
	tor, hash := sampleTorrent()
	var added, deleted bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/app/version":
			w.Write([]byte("v5.1.0"))
		case "/api/v2/torrents/categories":
			w.Write([]byte(`{}`))
		case "/api/v2/torrents/createCategory":
		case "/api/v2/torrents/add":
			r.ParseMultipartForm(1 << 20)
			if r.FormValue("category") != "llibro" || r.MultipartForm.File["torrents"] == nil {
				http.Error(w, "bad", 400)
				return
			}
			added = true
			w.Write([]byte("Ok."))
		case "/api/v2/torrents/info":
			if !strings.Contains(r.URL.Query().Get("hashes"), hash) {
				w.Write([]byte(`[]`))
				return
			}
			w.Write([]byte(`[{"hash":"` + hash + `","state":"stalledUP","progress":1,"size":42,"content_path":"/downloads/torrents/Book"}]`))
		case "/api/v2/torrents/delete":
			r.ParseForm()
			deleted = r.FormValue("hashes") == hash && r.FormValue("deleteFiles") == "true"
		}
	}))
	defer srv.Close()
	c, _ := New(Config{Kind: "qbittorrent", URL: srv.URL})
	ctx := context.Background()
	if err := c.Test(ctx); err != nil {
		t.Fatal(err)
	}
	ref, err := c.Add(ctx, Item{Name: "Book", Torrent: tor})
	if err != nil || ref != hash || !added {
		t.Fatalf("add: %q %v", ref, err)
	}
	st, err := c.States(ctx, []string{hash, "ffff"})
	if err != nil || st[hash].Status != "completed" || st[hash].Path != "/downloads/torrents/Book" || st["ffff"].Status != "missing" {
		t.Fatalf("states: %+v %v", st, err)
	}
	if err := c.Remove(ctx, hash, true); err != nil || !deleted {
		t.Fatalf("remove: %v", err)
	}
}

func TestQbitLoginFallsBackWhenOriginIsRejected(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin") != "" || r.Header.Get("Referer") != ""
		switch r.URL.Path {
		case "/api/v2/auth/login":
			if origin {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			r.ParseForm()
			if r.FormValue("username") != "me" || r.FormValue("password") != "secret" {
				w.Write([]byte("Fails."))
				return
			}
			w.Write([]byte("Ok."))
		case "/api/v2/app/version":
			if origin {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			w.Write([]byte("v5.1.0"))
		default:
			if origin {
				http.Error(w, "Forbidden", http.StatusForbidden)
				return
			}
			w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()
	c, err := New(Config{Kind: "qbittorrent", URL: srv.URL, Username: "me", Password: "secret"})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Test(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestQbitWrongPassword(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/auth/login" {
			w.Write([]byte("Fails."))
			return
		}
		http.Error(w, "nope", http.StatusForbidden)
	}))
	defer srv.Close()
	c, _ := New(Config{Kind: "qbittorrent", URL: srv.URL, Username: "me", Password: "nope"})
	err := c.Test(context.Background())
	if err == nil || !strings.Contains(err.Error(), "wrong username or password") {
		t.Fatalf("got %v", err)
	}
}

func TestInside(t *testing.T) {
	for _, c := range []struct {
		dir, p string
		want   bool
	}{
		{"/downloads/usenet/completed", "/downloads/usenet/completed/Edmund Morris - Theodore Rex", true},
		{"/downloads/usenet/completed", "/downloads/usenet/completed/llibro/Book", true},
		{"/downloads/usenet/completed", "/downloads/usenet/completed", false},
		{"/downloads/usenet/completed", "/downloads/usenet/completed/..", false},
		{"/downloads/usenet/completed", "/downloads/usenet/completed/../../../etc", false},
		{"/downloads/usenet/completed", "/downloads/torrents/x", false},
		{"/downloads/usenet/completed", "relative/x", false},
	} {
		if got := Inside(c.dir, c.p); got != c.want {
			t.Errorf("Inside(%q, %q) = %v", c.dir, c.p, got)
		}
	}
}

func TestSabCreatesCategory(t *testing.T) {
	var created []string
	cats := []string{"*", "tv"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch q.Get("mode") {
		case "get_cats":
			b, _ := json.Marshal(map[string]any{"categories": cats})
			w.Write(b)
		case "set_config":
			created = append(created, q.Get("keyword")+" dir="+q.Get("dir")+" pp="+q.Get("pp"))
			cats = append(cats, q.Get("keyword"))
			w.Write([]byte(`{"status": true}`))
		}
	}))
	defer srv.Close()
	c, _ := New(Config{Kind: "sabnzbd", URL: srv.URL, APIKey: "k"})
	for range 2 {
		if err := c.Test(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if len(created) != 1 || created[0] != "llibro dir=llibro pp=3" {
		t.Fatalf("created %v", created)
	}
}

func TestTorrentSize(t *testing.T) {
	one, _ := sampleTorrent() // single file, length 42
	if n, err := TorrentSize(one); err != nil || n != 42 {
		t.Fatalf("single file: %d %v", n, err)
	}
	multi := []byte("d8:announce3:x/x4:infod5:filesld6:lengthi1000e4:pathl5:a.mp3eed6:lengthi2500e4:pathl5:b.mp3eee4:name4:book12:piece lengthi16384e6:pieces20:aaaaaaaaaaaaaaaaaaaaee")
	if n, err := TorrentSize(multi); err != nil || n != 3500 {
		t.Fatalf("multi file: %d %v", n, err)
	}
}
