package audible

import (
	"context"
	"errors"
	"fmt"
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

func TestHomeDownUsesSisterStore(t *testing.T) {
	wakers := `{"asin":"B09GTH5TLN","title":"Wakers","authors":[{"name":"Orson Scott Card"}],"narrators":[{"name":"Stefan Rudnicki"}],"content_type":"Product","content_delivery_type":"SinglePartBook","language":"english","runtime_length_min":682}`
	uk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("keywords") != "" {
			fmt.Fprintf(w, `{"products":[%s]}`, wakers)
			return
		}
		if strings.Contains(r.URL.Path, "B09GTH5TLN") {
			fmt.Fprintf(w, `{"product":%s}`, wakers)
			return
		}
		w.Write([]byte(`{"product":{"asin":"missing"}}`))
	}))
	t.Cleanup(uk.Close)
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	t.Cleanup(home.Close)
	c, err := New("us")
	if err != nil {
		t.Fatal(err)
	}
	c.WithBaseURL(home.URL).WithRegionBase("uk", uk.URL)

	p, err := c.Product(context.Background(), "B09GTH5TLN")
	if err != nil {
		t.Fatal(err)
	}
	if p.Title != "Wakers" || p.Authors[0] != "Orson Scott Card" || p.RuntimeMin != 682 {
		t.Fatalf("sister product: %+v", p)
	}
	// A store-specific ASIN isn't on the sister. The title still finds it.
	if _, err := c.Product(context.Background(), "B0ONLYINUS"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("region-specific ASIN: %v", err)
	}
	m, err := c.Match(context.Background(), "Wakers", []string{"Orson Scott Card"}, []string{"Stefan Rudnicki"})
	if err != nil {
		t.Fatal(err)
	}
	if m.ASIN != "B09GTH5TLN" || m.Narrators[0] != "Stefan Rudnicki" {
		t.Fatalf("match: %+v", m)
	}
}

func TestHomeNotFoundDoesNotAskSisters(t *testing.T) {
	ukHits := 0
	uk := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ukHits++
		w.Write([]byte(`{"product":{"asin":"B000000000","title":"Wrong Book","content_type":"Product","language":"english"}}`))
	}))
	t.Cleanup(uk.Close)
	home := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"product":{"asin":"B000000000"}}`))
	}))
	t.Cleanup(home.Close)
	c, _ := New("us")
	c.WithBaseURL(home.URL).WithRegionBase("uk", uk.URL)
	if _, err := c.Product(context.Background(), "B000000000"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown ASIN: %v", err)
	}
	if ukHits != 0 {
		t.Fatalf("sister was asked %d times for a book the home store doesn't have", ukHits)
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
