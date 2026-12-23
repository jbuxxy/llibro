package audible

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func bookJSON(asin, title, narrator string, ratings int) string {
	return fmt.Sprintf(`{"asin":%q,"title":%q,"authors":[{"name":"Frank Herbert"}],"narrators":[{"name":%q}],"content_type":"Product","content_delivery_type":"SinglePartBook","language":"english","runtime_length_min":600,"rating":{"num_reviews":%d,"overall_distribution":{"num_ratings":%d}}}`, asin, title, narrator, ratings, ratings)
}

func fakeStore(t *testing.T, h http.HandlerFunc) string {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}

func TestMatchTakesOnlyTheSameBook(t *testing.T) {
	home := fakeStore(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusServiceUnavailable) })
	list := ""
	uk := fakeStore(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, `{"products":[%s]}`, list) })
	match := func(books ...string) (Product, error) {
		list = strings.Join(books, ",")
		c, _ := New("us")
		return c.WithBaseURL(home).WithRegionBase("uk", uk).Match(context.Background(), "Dune", []string{"Frank Herbert"}, []string{"Scott Brick"})
	}
	sequel := bookJSON("M", "Dune Messiah", "Scott Brick", 9000)
	if p, err := match(sequel, bookJSON("D", "Dune: A Novel (Unabridged)", "Scott Brick", 10)); err != nil || p.ASIN != "D" {
		t.Fatalf("Dune beside its sequel: %q %v", p.Title, err)
	}
	for name, only := range map[string]string{
		"sequel":           sequel,
		"prequel":          bookJSON("P", "Dune: House Atreides", "Scott Brick", 9000),
		"another narrator": bookJSON("N", "Dune", "Simon Vance", 9000),
	} {
		if p, err := match(only); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s taken for Dune: %q %v", name, p.Title, err)
		}
	}
}

func TestSeriesCutShortByOutageIsNotKept(t *testing.T) {
	down := true
	one, two := bookJSON("AAA", "Dune", "x", 1), bookJSON("BBB", "Dune Messiah", "x", 1)
	home := fakeStore(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "SERIES"):
			fmt.Fprint(w, `{"product":{"title":"Dune","relationships":[{"asin":"AAA","relationship_to_product":"child","relationship_type":"series","sort":"1"},{"asin":"BBB","relationship_to_product":"child","relationship_type":"series","sort":"2"}]}}`)
		case down:
			http.Error(w, "down", http.StatusServiceUnavailable)
		default:
			fmt.Fprintf(w, `{"products":[%s,%s]}`, one, two)
		}
	})
	uk := fakeStore(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, `{"products":[%s]}`, one) })
	c, _ := New("us")
	c.WithBaseURL(home).WithRegionBase("uk", uk)
	if ps, err := c.SeriesBooks(context.Background(), "SERIES"); err != nil || len(ps) != 1 {
		t.Fatalf("during the outage: %d books, %v", len(ps), err)
	}
	down = false
	if ps, err := c.SeriesBooks(context.Background(), "SERIES"); err != nil || len(ps) != 2 {
		t.Fatalf("store is back: %d of 2 books, %v", len(ps), err)
	}
}
