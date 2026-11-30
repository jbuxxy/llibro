package indexer

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

func TestStoreAndFind(t *testing.T) {
	fix, _ := os.ReadFile("testdata/Theodore_Rex_Edmund_Morris.json")
	prowlarr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "secret-key" {
			http.Error(w, "unauthorized", 401)
			return
		}
		if r.URL.Path != "/api/v1/search" || r.URL.Query().Get("categories") != "3030" {
			http.NotFound(w, r)
			return
		}
		w.Write(fix)
	}))
	defer prowlarr.Close()

	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db, Box: secret.New(make([]byte, 32)), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
			if _, err := s.Find(ctx, Target{Title: "x"}); err == nil || !strings.Contains(err.Error(), "no indexers") {
				t.Fatalf("no indexers: %v", err)
			}
			c, err := s.Save(ctx, Config{Kind: "prowlarr", URL: prowlarr.URL + "/", APIKey: "secret-key", Enabled: true})
			if err != nil {
				t.Fatal(err)
			}
			var raw string
			db.QueryRow(ctx, "SELECT api_key FROM indexers WHERE id = ?", c.ID).Scan(&raw)
			if strings.Contains(raw, "secret-key") {
				t.Fatal("API key stored in plain text")
			}
			// Editing without retyping the key keeps it.
			c.APIKey, c.Priority = "", 10
			if _, err := s.Save(ctx, c); err != nil {
				t.Fatal(err)
			}
			got, _ := s.Get(ctx, c.ID)
			if got.APIKey != "secret-key" || got.Priority != 10 || got.Name != "Prowlarr" {
				t.Fatalf("after edit: %+v", got)
			}

			res, err := s.Find(ctx, Target{Title: "Theodore Rex", Authors: []string{"Edmund Morris"},
				Series: []work.Series{{Name: "Theodore Roosevelt", Sequence: "2"}}, RuntimeMin: 1547})
			if err != nil {
				t.Fatal(err)
			}
			acc := res.Accepted()
			// First: the one whose size at its stated bitrate is the book's
			// length (25h 54m at 32 kbps for 25h 47m), over usenet.
			if len(res.Errors) > 0 || len(acc) == 0 || !strings.Contains(acc[0].Title, "32 Kbps") || acc[1].Protocol != "usenet" || res.Verdicts[len(res.Verdicts)-1].Reject == "" {
				t.Fatalf("find: errors=%v accepted=%d first=%+v", res.Errors, len(acc), acc)
			}
		})
	}
}

func TestBadConfig(t *testing.T) {
	for _, c := range []Config{{Kind: "rss", URL: "http://x"}, {Kind: "prowlarr", URL: "ftp://x"}} {
		if err := Validate(&c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}

func TestSearchTitles(t *testing.T) {
	for in, want := range map[string][]string{
		"Harry Potter and the Sorcerer's Stone, Book 1":  {"Harry Potter and the Sorcerer's Stone", "Harry Potter and the Sorcerers Stone"},
		"Mistborn: The Final Empire":                     {"Mistborn"},
		"The Way of Kings, Part 1":                       {"The Way of Kings"},
		"Shōgun (Part 1 of 2)":                           {"Shōgun"},
		"The Unselected Journals of Emma M. Lion Vol. 6": {"The Unselected Journals of Emma M. Lion"},
		"Dune Messiah (Book 2)":                          {"Dune Messiah"},
		"Catch-22":                                       {"Catch-22"},
		"Fahrenheit 451":                                 {"Fahrenheit 451"},
		"Book 1":                                         {"Book 1"},
	} {
		if got := SearchTitles(in); !slices.Equal(got, want) {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
