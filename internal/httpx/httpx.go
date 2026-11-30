// Package httpx holds the small HTTP helpers every llibro package shares:
// JSON request/response handling and keeping API keys out of error messages.
package httpx

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
)

// ReadJSON decodes a request body of at most limit bytes into v.
func ReadJSON(r *http.Request, limit int64, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, limit)).Decode(v)
}

// WriteJSON sends v as an uncached JSON response.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

// WriteErr sends {"error": msg}.
func WriteErr(w http.ResponseWriter, status int, msg string) {
	if status >= 500 {
		// The request log says which call failed; this says why.
		slog.Warn("request failed", "status", status, "error", msg)
	}
	WriteJSON(w, status, map[string]string{"error": msg})
}

// Redact strips the query string (API keys) and any user:password from the
// URL inside a *url.Error, so errors can be logged and shown safely.
func Redact(err error) error {
	ue, ok := err.(*url.Error)
	if !ok {
		return err
	}
	u, perr := url.Parse(ue.URL)
	if perr != nil {
		return fmt.Errorf("%s: %w", ue.Op, ue.Err)
	}
	u.RawQuery = ""
	return fmt.Errorf("%s %s: %w", ue.Op, u.Redacted(), ue.Err)
}
