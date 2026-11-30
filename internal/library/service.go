package library

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
)

// Service runs library scans in the background: once at startup, then on an
// interval, and whenever Trigger is called. Only one scan runs at a time;
// triggers during a scan coalesce into one follow-up scan.
type Service struct {
	Scanner  *Scanner
	ABS      func() *abs.Client // current connection; nil = disk only
	Root     func() string      // current library folder
	Interval time.Duration
	Every    func() time.Duration // current setting; overrides Interval when set
	Log      *slog.Logger

	kick chan struct{}
	once sync.Once

	mu     sync.Mutex
	status Status
}

type Status struct {
	Running    bool        `json:"running"`
	LastScan   *time.Time  `json:"lastScan,omitempty"`
	LastError  string      `json:"lastError,omitempty"`
	Disk       *ScanResult `json:"disk,omitempty"`
	ABS        *ScanResult `json:"abs,omitempty"`
	ABSEnabled bool        `json:"absEnabled"`
}

func (s *Service) init() { s.once.Do(func() { s.kick = make(chan struct{}, 1) }) }

// Trigger asks for a scan soon. Never blocks.
func (s *Service) Trigger() {
	s.init()
	select {
	case s.kick <- struct{}{}:
	default: // one is already queued
	}
}

func (s *Service) interval() time.Duration {
	if s.Every != nil {
		if d := s.Every(); d > 0 {
			return d
		}
	}
	return s.Interval
}

func (s *Service) Status() Status {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.status
	st.ABSEnabled = s.ABS().Enabled()
	return st
}

// Run scans until ctx is cancelled.
func (s *Service) Run(ctx context.Context) {
	s.init()
	s.Trigger()
	for {
		// A new timer each round, so a changed interval applies right away
		// (Settings triggers a scan on save).
		t := time.NewTimer(s.interval())
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		case <-s.kick:
			t.Stop()
		}
		s.scanOnce(ctx)
	}
}

func (s *Service) scanOnce(ctx context.Context) {
	s.mu.Lock()
	s.status.Running = true
	s.mu.Unlock()

	var errs []string
	if s.Root != nil {
		s.Scanner.Root = s.Root() // only this goroutine scans
	}
	absC := s.ABS()
	disk, err := s.Scanner.Scan(ctx)
	if err != nil {
		errs = append(errs, "library folder: "+err.Error())
		s.Log.Warn("library scan failed", "err", err)
	}
	var absRes ScanResult
	if absC.Enabled() {
		absRes, err = s.Scanner.SyncABS(ctx, absC)
		if err != nil {
			errs = append(errs, err.Error())
			s.Log.Warn("audiobookshelf sync failed", "err", err)
		} else if _, perr := s.Scanner.CarryABSProgress(ctx, absC, true); perr != nil {
			s.Log.Warn("audiobookshelf progress check failed", "err", perr)
		} else if _, perr := s.Scanner.PruneMissingABS(ctx, absC, true); perr != nil {
			// Progress first, then the stale items it was carried off.
			s.Log.Warn("audiobookshelf missing-item clean-up failed", "err", perr)
		}
	}

	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status.Running = false
	s.status.LastScan = &now
	s.status.LastError = ""
	if len(errs) > 0 {
		s.status.LastError = errs[0]
	}
	if disk.Folders > 0 || err == nil {
		s.status.Disk = &disk
	}
	if absC.Enabled() {
		s.status.ABS = &absRes
	}
}
