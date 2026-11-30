package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestIndexHasAbsolutePreviewURLs(t *testing.T) {
	web := fstest.MapFS{"index.html": {Data: []byte(`<html><head><meta property="og:image" content="/og-image.png" /></head></html>`)}}
	for _, c := range []struct {
		public, proto, want string
	}{
		{"https://books.example.com", "", "https://books.example.com"},
		{"", "https", "https://llibro.lan"},
		{"", "", "http://llibro.lan"},
	} {
		s := &Server{Web: web, PublicURL: func() string { return c.public }}
		r := httptest.NewRequest("GET", "/requests", nil)
		r.Host = "llibro.lan"
		if c.proto != "" {
			r.Header.Set("X-Forwarded-Proto", c.proto)
		}
		w := httptest.NewRecorder()
		s.spa().ServeHTTP(w, r)
		body := w.Body.String()
		if !strings.Contains(body, `content="`+c.want+`/og-image.png"`) || !strings.Contains(body, `og:url" content="`+c.want+`/"`) {
			t.Errorf("public %q proto %q: %s", c.public, c.proto, body)
		}
	}
}
