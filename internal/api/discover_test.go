package api

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jbuxxy/llibro/internal/auth"
	"github.com/jbuxxy/llibro/internal/secret"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// The recommendations feed answers only with the API key.
func TestRecommendationsNeedsKey(t *testing.T) {
	db := storetest.DBs(t)["sqlite"]
	s := &Server{DB: db, Auth: &auth.Service{DB: db, Box: secret.New(make([]byte, 32))}, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	key, err := s.newAPIKey(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	try := func(set func(r *http.Request)) int {
		r := httptest.NewRequest("GET", "/api/recommendations", nil)
		set(r)
		w := httptest.NewRecorder()
		s.recommendations(w, r)
		if w.Code == 200 {
			var body struct {
				Shelves []any `json:"shelves"`
				Items   []any `json:"items"`
			}
			if json.Unmarshal(w.Body.Bytes(), &body) != nil || body.Shelves == nil || body.Items == nil {
				t.Errorf("body: %s", w.Body)
			}
		}
		return w.Code
	}
	if c := try(func(r *http.Request) {}); c != 401 {
		t.Errorf("no key: %d", c)
	}
	if c := try(func(r *http.Request) { r.Header.Set("X-Api-Key", "wrong") }); c != 401 {
		t.Errorf("wrong key: %d", c)
	}
	if c := try(func(r *http.Request) { r.Header.Set("X-Api-Key", key) }); c != 200 {
		t.Errorf("header: %d", c)
	}
	if c := try(func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+key) }); c != 200 {
		t.Errorf("bearer: %d", c)
	}
	r := httptest.NewRequest("GET", "/api/recommendations?check=1", nil)
	r.Header.Set("X-Api-Key", key)
	w := httptest.NewRecorder()
	s.recommendations(w, r)
	if w.Code != 200 || w.Body.String() == "" {
		t.Errorf("check: %d %s", w.Code, w.Body)
	}
	if c := try(func(r *http.Request) { r.URL.RawQuery = "apikey=" + key }); c != 200 {
		t.Errorf("query: %d", c)
	}
}
