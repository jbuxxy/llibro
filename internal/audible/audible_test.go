package audible

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Responses captured from api.audible.com on 2026-11-26 (testdata/).
func fixtureServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		file := ""
		switch {
		case r.URL.Path == "/" && r.URL.Query().Get("keywords") != "":
			file = "search-dcc.json"
		case strings.HasSuffix(r.URL.Path, "/B0C43NPGKD"):
			file = "product-B0C43NPGKD.json"
		default:
			file = "product-unknown.json"
		}
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Error(err)
		}
		w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestSearch(t *testing.T) {
	c, _ := New("us")
	c.WithBaseURL(fixtureServer(t).URL)
	ps, err := c.Search(context.Background(), "dungeon crawler carl", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Language != "english" {
			t.Errorf("non-English result kept: %s %q", p.ASIN, p.Title)
		}
	}
	if len(ps) != 9 || ps[0].ASIN != "B08V8B2CGV" {
		t.Fatalf("got %d results, first %+v", len(ps), ps[0])
	}
	p := ps[0]
	if p.Title != "Dungeon Crawler Carl" || p.Authors[0] != "Matt Dinniman" || len(p.Narrators) == 0 ||
		p.RuntimeMin == 0 || p.CoverURL == "" || len(p.Series) == 0 || p.Series[0].Sequence != "1" {
		t.Fatalf("product: %+v", p)
	}
	if strings.Contains(p.Summary, "<p>") {
		t.Fatalf("summary still has HTML: %q", p.Summary[:60])
	}
}

func TestProduct(t *testing.T) {
	c, _ := New("us")
	c.WithBaseURL(fixtureServer(t).URL)
	p, err := c.Product(context.Background(), "b0c43npgkd")
	if err != nil {
		t.Fatal(err)
	}
	if p.ASIN != "B0C43NPGKD" || p.Title != "Close to Death" || p.Series[0].Sequence != "5" {
		t.Fatalf("%+v", p)
	}
	if _, err := c.Product(context.Background(), "B000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ASIN: %v", err)
	}
}

func TestUnknownRegion(t *testing.T) {
	if _, err := New("mars"); err == nil {
		t.Fatal("accepted unknown region")
	}
}

func TestFindIDsAndFallbacks(t *testing.T) {
	ctx := context.Background()
	c, _ := New("us")
	c.WithBaseURL(fixtureServer(t).URL)
	// An Audible ID alone: that book.
	ps, err := c.Find(ctx, " b0c43npgkd ", 10)
	if err != nil || len(ps) != 1 || ps[0].Title != "Close to Death" {
		t.Fatalf("ASIN search: %+v %v", ps, err)
	}
	// An ID with words: the ID's book first, then the keyword results.
	ps, err = c.Find(ctx, "dungeon crawler carl B0C43NPGKD", 20)
	if err != nil || len(ps) < 2 || ps[0].ASIN != "B0C43NPGKD" || ps[1].ASIN != "B08V8B2CGV" {
		t.Fatalf("mixed search: %d results %v", len(ps), err)
	}
	// "Title by Author" still finds the keyword results.
	ps, err = c.Find(ctx, "dungeon crawler carl by matt dinniman", 20)
	if err != nil || len(ps) == 0 {
		t.Fatalf("by-author search: %v", err)
	}
	if got := isbn13To10("9781774248188"); got != "1774248182" {
		t.Fatalf("ISBN-13 to 10: %s", got)
	}
	if got := isbn13To10("9780306406157"); got != "0306406152" {
		t.Fatalf("ISBN-13 to 10: %s", got)
	}
}
