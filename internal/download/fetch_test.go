package download

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const tpbMagnet = "magnet:?xt=urn:btih:09F8C342D4A492421BA61BD25AC5AC62C18B25E4&dn=Hitchhiker"

// Prowlarr's Pirate Bay results: no download link, and a "magnet" that's an
// http link to Prowlarr, which redirects to the real magnet.
func TestFetchHTTPMagnetLink(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, tpbMagnet, http.StatusFound)
	}))
	defer srv.Close()
	f, err := Fetch(context.Background(), "", srv.URL+"/4/download?link=x", "torrent", "", "Hitchhiker")
	if err != nil || f.InfoHash != "09f8c342d4a492421ba61bd25ac5ac62c18b25e4" || f.Magnet != tpbMagnet {
		t.Fatalf("got %+v, %v", f, err)
	}
}

// The link fails, but the release has a real magnet: use that.
func TestFetchFallsBackToMagnet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusNotFound)
	}))
	defer srv.Close()
	f, err := Fetch(context.Background(), srv.URL+"/dl", tpbMagnet, "torrent", "", "Hitchhiker")
	if err != nil || f.Magnet != tpbMagnet || f.InfoHash == "" {
		t.Fatalf("got %+v, %v", f, err)
	}
}
