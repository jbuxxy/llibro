package process

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Audnexus (api.audnex.us) has Audible's chapter timings for most books.
// Optional: if it's down or doesn't know the book, file-based chapters stay.
type Audnexus struct {
	Base    string        // https://api.audnex.us
	Region  func() string // current Audible region: us, uk, …
	Enabled func() bool   // optional switch (Settings → Processing)
	HTTP    *http.Client
}

func NewAudnexus(region func() string) *Audnexus {
	return &Audnexus{Base: "https://api.audnex.us", Region: region, HTTP: &http.Client{Timeout: 15 * time.Second}}
}

// Chapters returns the book's chapters and total length in seconds.
func (a *Audnexus) Chapters(ctx context.Context, asin string) ([]Chapter, float64, error) {
	if a == nil || a.Base == "" || asin == "" || (a.Enabled != nil && !a.Enabled()) {
		return nil, 0, nil
	}
	u := a.Base + "/books/" + url.PathEscape(asin) + "/chapters?region=" + url.QueryEscape(a.Region())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "llibro")
	res, err := a.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("audnexus: %s", res.Status)
	}
	var r struct {
		Chapters []struct {
			LengthMs      int64  `json:"lengthMs"`
			StartOffsetMs int64  `json:"startOffsetMs"`
			Title         string `json:"title"`
		} `json:"chapters"`
		RuntimeLengthMs int64 `json:"runtimeLengthMs"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(&r); err != nil {
		return nil, 0, err
	}
	var out []Chapter
	for _, c := range r.Chapters {
		out = append(out, Chapter{Start: float64(c.StartOffsetMs) / 1000, End: float64(c.StartOffsetMs+c.LengthMs) / 1000, Title: c.Title})
	}
	return out, float64(r.RuntimeLengthMs) / 1000, nil
}

// Author finds an author's Audible id and photo by name. Empty results
// (and no error) when Audnexus doesn't know them.
func (a *Audnexus) Author(ctx context.Context, name string) (asin, image string, err error) {
	if a == nil || a.Base == "" || name == "" {
		return "", "", nil
	}
	get := func(u string, out any) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "llibro")
		res, err := a.HTTP.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil
		}
		if res.StatusCode != http.StatusOK {
			return fmt.Errorf("audnexus: %s", res.Status)
		}
		return json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(out)
	}
	var found []struct {
		ASIN string `json:"asin"`
		Name string `json:"name"`
	}
	if err := get(a.Base+"/authors?name="+url.QueryEscape(name)+"&region="+url.QueryEscape(a.Region()), &found); err != nil {
		return "", "", err
	}
	norm := func(s string) string {
		return strings.Join(strings.Fields(strings.ToLower(strings.ReplaceAll(s, ".", " "))), " ")
	}
	for _, f := range found {
		if norm(f.Name) == norm(name) {
			asin = f.ASIN
			break
		}
	}
	if asin == "" {
		return "", "", nil
	}
	var detail struct {
		Image string `json:"image"`
	}
	if err := get(a.Base+"/authors/"+url.PathEscape(asin)+"?region="+url.QueryEscape(a.Region()), &detail); err != nil {
		return asin, "", err
	}
	return asin, detail.Image, nil
}
