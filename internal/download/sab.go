package download

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/httpx"
)

type sab struct {
	cfg  Config
	http *http.Client

	mu          sync.Mutex
	completeDir string
	catReady    bool // llibro's category exists in SABnzbd
}

// CompleteDir is where SABnzbd puts finished jobs (its "complete_dir"),
// asked once. Only folders inside it are ever deleted by llibro.
func (s *sab) CompleteDir(ctx context.Context) (string, error) {
	s.mu.Lock()
	dir := s.completeDir
	s.mu.Unlock()
	if dir != "" {
		return dir, nil
	}
	var r struct {
		Config struct {
			Misc struct {
				CompleteDir string `json:"complete_dir"`
			} `json:"misc"`
		} `json:"config"`
	}
	if err := s.api(ctx, url.Values{"mode": {"get_config"}, "section": {"misc"}}, nil, "", &r); err != nil {
		return "", err
	}
	dir = filepath.Clean(r.Config.Misc.CompleteDir)
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("SABnzbd's completed folder %q isn't an absolute path", r.Config.Misc.CompleteDir)
	}
	s.mu.Lock()
	s.completeDir = dir
	s.mu.Unlock()
	return dir, nil
}

func (s *sab) api(ctx context.Context, q url.Values, body io.Reader, ctype string, out any) error {
	q.Set("apikey", s.cfg.APIKey)
	q.Set("output", "json")
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, s.cfg.URL+"/api?"+q.Encode(), body)
	if err != nil {
		return err
	}
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	res, err := s.http.Do(req)
	if err != nil {
		return fmt.Errorf("SABnzbd: %w", httpx.Redact(err))
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 8<<20))
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
		return errors.New("SABnzbd: wrong API key")
	}
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("SABnzbd: %s", res.Status)
	}
	var e struct {
		Status *bool  `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(b, &e) == nil && e.Error != "" {
		if strings.Contains(strings.ToLower(e.Error), "api key") {
			return errors.New("SABnzbd: wrong API key")
		}
		return errors.New("SABnzbd: " + e.Error)
	}
	return json.Unmarshal(b, out)
}

// Test checks the connection and API key, and creates llibro's category.
func (s *sab) Test(ctx context.Context) error {
	return s.ensureCategory(ctx)
}

// ensureCategory creates llibro's category in SABnzbd if it's missing, so
// audiobook jobs get their own folder (<completed>/<category>) and are
// repaired, unpacked and cleaned like any *arr category. Without it SABnzbd
// files them under its default category, loose in the completed folder.
func (s *sab) ensureCategory(ctx context.Context) error {
	s.mu.Lock()
	ready := s.catReady
	s.mu.Unlock()
	if ready || s.cfg.Category == "" {
		return nil
	}
	var r struct {
		Categories []string `json:"categories"`
	}
	if err := s.api(ctx, url.Values{"mode": {"get_cats"}}, nil, "", &r); err != nil {
		return err
	}
	found := false
	for _, c := range r.Categories {
		if strings.EqualFold(c, s.cfg.Category) {
			found = true
		}
	}
	if !found {
		var ok struct{}
		q := url.Values{"mode": {"set_config"}, "section": {"categories"}, "keyword": {s.cfg.Category},
			"dir": {s.cfg.Category}, "pp": {"3"}} // 3 = repair, unpack, delete
		if err := s.api(ctx, q, nil, "", &ok); err != nil {
			return fmt.Errorf("couldn't create the %q category in SABnzbd: %w", s.cfg.Category, err)
		}
	}
	s.mu.Lock()
	s.catReady = true
	s.mu.Unlock()
	return nil
}

func (s *sab) Add(ctx context.Context, it Item) (string, error) {
	if len(it.NZB) == 0 {
		return "", errors.New("SABnzbd needs an NZB file")
	}
	if err := s.ensureCategory(ctx); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("name", files.SafeName(it.Name, 150)+".nzb")
	fw.Write(it.NZB)
	mw.Close()
	var r struct {
		Status bool     `json:"status"`
		IDs    []string `json:"nzo_ids"`
	}
	q := url.Values{"mode": {"addfile"}, "cat": {s.cfg.Category}, "nzbname": {files.SafeName(it.Name, 150)}}
	if err := s.api(ctx, q, &buf, mw.FormDataContentType(), &r); err != nil {
		return "", err
	}
	if !r.Status || len(r.IDs) == 0 {
		return "", errors.New("SABnzbd didn't accept the NZB")
	}
	return r.IDs[0], nil
}

func (s *sab) States(ctx context.Context, refs []string) (map[string]State, error) {
	out := map[string]State{}
	if len(refs) == 0 {
		return out, nil
	}
	ids := strings.Join(refs, ",")
	var q struct {
		Queue struct {
			Slots []struct {
				ID         string `json:"nzo_id"`
				Status     string `json:"status"`
				Percentage string `json:"percentage"`
			} `json:"slots"`
		} `json:"queue"`
	}
	if err := s.api(ctx, url.Values{"mode": {"queue"}, "nzo_ids": {ids}}, nil, "", &q); err != nil {
		return nil, err
	}
	for _, sl := range q.Queue.Slots {
		pct, _ := strconv.ParseFloat(sl.Percentage, 64)
		st := State{Progress: pct / 100, Status: Downloading}
		switch sl.Status {
		case "Queued", "Grabbing", "Fetching", "Checking", "Propagating":
			st.Status = Queued
		case "Paused":
			st.Status = Paused
		}
		out[sl.ID] = st
	}
	var h struct {
		History struct {
			Slots []struct {
				ID          string `json:"nzo_id"`
				Status      string `json:"status"`
				Storage     string `json:"storage"`
				FailMessage string `json:"fail_message"`
			} `json:"slots"`
		} `json:"history"`
	}
	if err := s.api(ctx, url.Values{"mode": {"history"}, "nzo_ids": {ids}}, nil, "", &h); err != nil {
		return nil, err
	}
	for _, sl := range h.History.Slots {
		st := State{Path: sl.Storage}
		switch sl.Status {
		case "Completed":
			st.Status, st.Progress = Completed, 1
		case "Failed":
			st.Status, st.Error = Failed, sl.FailMessage
		default: // Extracting, Verifying, Repairing, Moving, Running
			st.Status, st.Progress = Downloading, 0.99
		}
		out[sl.ID] = st
	}
	for _, r := range refs {
		if _, ok := out[r]; !ok {
			out[r] = State{Status: Missing}
		}
	}
	return out, nil
}

func (s *sab) Remove(ctx context.Context, ref string, deleteFiles bool) error {
	del := "0"
	if deleteFiles {
		del = "1"
	}
	var r map[string]any
	if err := s.api(ctx, url.Values{"mode": {"queue"}, "name": {"delete"}, "value": {ref}, "del_files": {del}}, nil, "", &r); err != nil {
		return err
	}
	return s.api(ctx, url.Values{"mode": {"history"}, "name": {"delete"}, "value": {ref}, "del_files": {del}}, nil, "", &r)
}
