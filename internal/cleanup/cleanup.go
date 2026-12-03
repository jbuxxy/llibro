// Package cleanup turns library problems into actions an admin approves:
// trash empty leftovers and stray ebooks, keep one copy of a duplicated
// book, merge split books into one .m4b. Nothing changes until applied, and
// everything removed goes to a trash folder that can be restored for 14 days.
//
// Book folders are never renamed or moved: Audiobookshelf ties listening
// progress to the item's folder, so a merge rewrites the audio in place.
package cleanup

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/process"
	"github.com/jbuxxy/llibro/internal/requests"
	"github.com/jbuxxy/llibro/internal/settings"
	"github.com/jbuxxy/llibro/internal/store"
)

// Action kinds.
const (
	TrashEmpty     = "trash-empty"     // folder with no audio
	TrashStray     = "trash-stray"     // ebooks etc. inside a book folder
	TrashDuplicate = "trash-duplicate" // extra copies of a book
	Merge          = "merge"           // several audio files → one .m4b
	Review         = "review"          // needs a person: same audio filed as two books
	ReviewLength   = "review-length"   // needs a person: audio length doesn't match Audible
	TrashCopy      = "trash-copy"      // one copy picked by hand (from a review)
	FixLabel       = "fix-label"       // label names the wrong narrator/edition for the audio
	Compress       = "compress"        // narration at a far higher bitrate than it needs
	AddChapters    = "add-chapters"    // no or placeholder chapters; Audible's fit the audio
	Damaged        = "damaged"         // needs a person: the audio stops decoding partway
)

type Action struct {
	ID     string         `json:"id"`
	Kind   string         `json:"kind"`
	Title  string         `json:"title"`
	Detail string         `json:"detail"`
	Keep   *library.Copy  `json:"keep,omitempty"`
	Items  []library.Copy `json:"items"`
	Files  []string       `json:"files,omitempty"` // for trash-stray
	// Replacing is the status of a request already fetching a new copy of
	// this book (review-length), so the UI shows that instead of choices.
	Replacing string `json:"replacing,omitempty"`
	// Progress is that request's download progress (0-1) while downloading.
	Progress float64 `json:"progress,omitempty"`
	// Compress: the copy's bitrate now, the one it's re-encoded at, and
	// about how many bytes that saves.
	Kbps       int   `json:"kbps,omitempty"`
	TargetKbps int   `json:"targetKbps,omitempty"`
	Saves      int64 `json:"saves,omitempty"`
	// Ignored: the admin chose to leave it be (Ignore in Cleanup). It stays
	// in the plan, so it can be brought back or still applied by id.
	Ignored bool `json:"ignored,omitempty"`
}

type Service struct {
	DB       *store.DB
	MediaDir func() string // the library folder (current setting)
	WorkDir  func() string
	Audnexus *process.Audnexus
	Log      *slog.Logger
	// After changes: rescan llibro's library and tell ABS/Plex.
	OnChanged func(ctx context.Context)
	// ABS is the Audiobookshelf connection (labels are fixed there too), or nil.
	ABS func() *abs.Client
	// Product looks a book up on Audible (Preview Rename's titles and
	// series), or nil to use what the library database has.
	Product func(ctx context.Context, asin string) (audible.Product, error)

	mu       sync.Mutex
	ignoreMu sync.Mutex         // guards the read-modify-write of the ignore list
	rec      runRecord          // this process's current run, shared through the DB
	running  map[string]bool    // actions being applied right now
	progress map[string]float64 // how far a running action has got, 0-1 (long rebuilds)
	busy     bool
	last     []Result // this run's results so far, or the last run's
	more     []string // added to the running run (Start while busy)
	closing  bool     // the run has taken its last action: no more can join
	batch    string   // the running run's trash batch (left alone by Empty Trash)
}

func id(kind string, parts ...string) string {
	h := sha1.Sum([]byte(kind + "\x00" + strings.Join(parts, "\x00")))
	return kind + "-" + hex.EncodeToString(h[:6])
}

// Plan lists the actions for the library's current problems.
func (s *Service) Plan(ctx context.Context) ([]Action, error) {
	p, err := library.FindProblems(ctx, s.DB)
	if err != nil {
		return nil, err
	}
	var out []Action
	// Each copy gets one action at most. claimed records which one already
	// covers it (earlier buckets win), so a folder being trashed isn't also
	// merged, and a folder waiting for review isn't touched at all.
	claimed := map[int64]string{}

	// Audio that stops decoding partway: nothing else is worth doing to the
	// copy (re-encoding or adding chapters would fail or keep the damage).
	// The row follows a fresh copy being fetched for it.
	{
		all, err := library.DiskCopies(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		for _, c := range all {
			if c.AudioDamage <= 0 {
				continue
			}
			claimed[c.ID] = Damaged
			var replacing string
			var progress float64
			s.DB.QueryRow(ctx, `SELECT r.status, COALESCE((SELECT d.progress FROM downloads d WHERE d.request_id = r.id ORDER BY d.id DESC LIMIT 1), 0)
				FROM requests r WHERE r.book_id = ? AND (r.replace_existing = 1 OR r.add_version = 1)
				AND r.status IN ('pending', 'searching', 'waiting', 'downloading', 'downloaded', 'processing') ORDER BY r.id DESC LIMIT 1`, c.BookID).Scan(&replacing, &progress)
			out = append(out, Action{ID: id(Damaged, c.Ref), Kind: Damaged, Replacing: replacing, Progress: progress,
				Title:  c.Title + "'s audio is damaged",
				Detail: fmt.Sprintf("The audio can't be decoded %s in (it may break earlier): the file itself is broken, often a release that was never fully decrypted.", hm(c.AudioDamage)),
				Items:  []library.Copy{c}})
		}
	}

	for _, g := range p.Misfiled {
		var refs []string
		for _, c := range g.Copies {
			refs = append(refs, c.Ref)
			claimed[c.ID] = Review
		}
		out = append(out, Action{ID: id(Review, refs...), Kind: Review, Title: "Same audio under different books",
			Detail: "These folders hold byte-identical audio, so at least one holds the wrong book. Check which, then move the wrong one to the trash.",
			Items:  g.Copies})
		for _, c := range g.Copies {
			out = append(out, Action{ID: id(TrashCopy, c.Ref), Kind: TrashCopy, Title: "Move " + c.Ref + " to the trash", Items: []library.Copy{c}})
		}
	}
	for _, c := range p.WrongLength {
		if claimed[c.ID] != "" { // damaged: that comes first
			continue
		}
		claimed[c.ID] = ReviewLength
		// A new copy being fetched for this one: through Get the Version I
		// Wanted (a decision waiting on its request) or a replacing request.
		// The row follows it, and goes once it's in (the book then asks).
		const progressOf = `COALESCE((SELECT d.progress FROM downloads d WHERE d.request_id = r.id ORDER BY d.id DESC LIMIT 1), 0)`
		var replacing string
		var progress float64
		if library.HasOpenDecision(ctx, s.DB, c.Ref) {
			var decision int64
			s.DB.QueryRow(ctx, `SELECT dc.id, COALESCE(r.status, ''), `+progressOf+` FROM decisions dc LEFT JOIN requests r ON r.id = dc.request_id
				WHERE dc.folder = ? AND dc.resolved_at = 0 ORDER BY dc.id DESC LIMIT 1`, c.Ref).Scan(&decision, &replacing, &progress)
			switch {
			case requests.IsActive(replacing):
			case replacing == requests.Failed || replacing == requests.Cancelled || replacing == requests.Denied:
				// The wanted version isn't coming: nothing to decide, and
				// this copy needs its choices again.
				library.ResolveDecision(ctx, s.DB, decision)
				replacing, progress = "", 0
			default:
				continue // in the library: the book asks now
			}
		} else {
			s.DB.QueryRow(ctx, `SELECT r.status, `+progressOf+` FROM requests r WHERE r.book_id = ? AND r.replace_existing = 1
				AND r.status IN ('pending', 'searching', 'waiting', 'downloading', 'downloaded', 'processing')`, c.BookID).Scan(&replacing, &progress)
		}
		out = append(out, Action{ID: id(ReviewLength, c.Ref), Kind: ReviewLength, Replacing: replacing, Progress: progress, Title: c.Title + " doesn't match Audible's length",
			Detail: fmt.Sprintf("The audio is %s, but Audible lists %s for this book. It may be a different book, an abridged or dramatized edition, or have missing or doubled parts.",
				hm(c.AudioSec), hm(c.ExpectedSec)),
			Items: []library.Copy{c}})
		out = append(out, Action{ID: id(TrashCopy, c.Ref), Kind: TrashCopy, Title: "Move " + c.Ref + " to the trash", Items: []library.Copy{c}})
	}
	for _, c := range p.Mislabelled {
		if claimed[c.ID] != "" {
			continue
		}
		out = append(out, Action{ID: id(FixLabel, c.Ref, c.EditionASIN), Kind: FixLabel,
			Title: fmt.Sprintf("%s is labelled %s, but it's %s's reading", c.Title, orUnknown(c.Narrator), c.EditionNarrator),
			Detail: fmt.Sprintf("The audio is %s long: the length of the %s edition (%s, %s). Fixes the narrator and edition in metadata.json and Audiobookshelf.",
				hm(c.AudioSec), c.EditionNarrator, c.EditionASIN, hm(c.EditionSec)),
			Items: []library.Copy{c}})
	}
	for _, g := range p.Duplicates {
		keep := best(g.Copies)
		var extra []library.Copy
		var refs []string
		for _, c := range g.Copies {
			if c.ID != keep.ID {
				extra = append(extra, c)
				refs = append(refs, c.Ref)
				claimed[c.ID] = TrashDuplicate
			}
		}
		why := "Keeps the best copy"
		if g.Identical {
			why = "The copies are byte-identical; keeps one"
		}
		k := keep
		out = append(out, Action{ID: id(TrashDuplicate, refs...), Kind: TrashDuplicate, Title: g.Title + " is stored more than once",
			Detail: why + " and moves the others to the trash.", Keep: &k, Items: extra})
	}
	for _, c := range p.Empty {
		claimed[c.ID] = TrashEmpty // its ebooks go with the folder
		out = append(out, Action{ID: id(TrashEmpty, c.Ref), Kind: TrashEmpty, Title: "Empty folder: " + c.Ref,
			Detail: "No audio. Left behind by an earlier import.", Items: []library.Copy{c}})
	}
	for _, c := range p.MultiFile {
		if claimed[c.ID] != "" {
			continue
		}
		out = append(out, Action{ID: id(Merge, c.Ref), Kind: Merge, Title: c.Title + " is split into " + fmt.Sprint(c.AudioFiles) + " files",
			Detail: "Merges them into one chaptered .m4b in the same folder. The old files go to the trash once the new one checks out.",
			Items:  []library.Copy{c}})
	}
	// Weak chapters (none, "Disc 01"…) where Audible's list fits the audio:
	// swapped in without re-encoding.
	{
		all, err := library.DiskCopies(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		for _, c := range all {
			if claimed[c.ID] != "" || !c.ChaptersWeak || c.ChaptersASIN == "" {
				continue
			}
			claimed[c.ID] = AddChapters
			what := fmt.Sprintf("%d placeholder chapters", c.ChapterCount)
			if c.ChapterCount < 2 {
				what = "no chapters"
			}
			how := "Added without re-encoding (seconds)"
			if !aacOnly(c) {
				how = "It's " + strings.ToUpper(strings.Join(c.Formats, ", ")) + ", which can't hold chapters well, so it's converted to .m4b (a few minutes; compressed if that's set)"
			}
			out = append(out, Action{ID: id(AddChapters, c.Ref), Kind: AddChapters, Title: c.Title + " has " + what,
				Detail: "Audible's chapter list fits this recording to within a minute. " + how + "; metadata.json and Audiobookshelf follow.",
				Items:  []library.Copy{c}})
		}
	}
	// Narration well above the compression setting (Settings → Processing):
	// re-encoded down, saving the difference.
	if target := process.CompressKbps(); target > 0 {
		all, err := library.DiskCopies(ctx, s.DB)
		if err != nil {
			return nil, err
		}
		for _, c := range all {
			kbps := int(c.AudioBytes * 8 / 1000 / int64(c.AudioSec))
			if claimed[c.ID] != "" || kbps <= target*5/4 || !process.Compressible(c.Title, c.Ref, nil) {
				continue
			}
			save := c.AudioBytes - int64(c.AudioSec)*int64(target)*1000/8
			out = append(out, Action{ID: id(Compress, c.Ref), Kind: Compress, Title: fmt.Sprintf("%s: %d kbps", c.Title, kbps),
				Detail: fmt.Sprintf("Re-encoded at %d kbps, it saves about %s. The original goes to the trash.", target, gb(save)),
				Items:  []library.Copy{c}, Kbps: kbps, TargetKbps: target, Saves: save})
		}
	}
	for _, c := range p.Stray {
		if claimed[c.ID] != "" {
			continue
		}
		out = append(out, Action{ID: id(TrashStray, c.Ref), Kind: TrashStray, Title: "Ebook files in " + c.Ref,
			Detail: "Llibro is audiobook-only. Moves these to the trash.", Items: []library.Copy{c}, Files: c.Stray})
	}
	ignored, err := s.ignored(ctx)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Ignored = ignored[out[i].ID]
	}
	return out, nil
}

// Actions the admin chose to ignore (settings key cleanup-ignored), by id.
// Ids hash the kind and folder, so an ignored book that's moved or renamed
// shows up again.
const ignoreKey = "cleanup-ignored"

func (s *Service) ignored(ctx context.Context) (map[string]bool, error) {
	m := map[string]bool{}
	if s.DB == nil {
		return m, nil
	}
	if _, err := settings.Get(ctx, s.DB, ignoreKey, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// Ignore hides actions from Cleanup (on=true) or brings them back.
func (s *Service) Ignore(ctx context.Context, ids []string, on bool) error {
	s.ignoreMu.Lock()
	defer s.ignoreMu.Unlock()
	m, err := s.ignored(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if on {
			m[id] = true
		} else {
			delete(m, id)
		}
	}
	return settings.Set(ctx, s.DB, ignoreKey, m)
}

func hm(sec int) string {
	m := (sec + 30) / 60
	return fmt.Sprintf("%d h %02d m", m/60, m%60)
}

// best picks the copy to keep: one file over many, m4b over others, then
// the larger (higher quality) one, then the shorter path.
func best(cs []library.Copy) library.Copy {
	ranked := slices.Clone(cs)
	sort.SliceStable(ranked, func(i, j int) bool {
		a, b := ranked[i], ranked[j]
		if (a.AudioDamage > 0) != (b.AudioDamage > 0) { // never keep a damaged copy over a sound one
			return a.AudioDamage == 0
		}
		if (a.AudioFiles == 1) != (b.AudioFiles == 1) {
			return a.AudioFiles == 1
		}
		am, bm := slices.Contains(a.Formats, "m4b"), slices.Contains(b.Formats, "m4b")
		if am != bm {
			return am
		}
		if a.AudioBytes != b.AudioBytes {
			return a.AudioBytes > b.AudioBytes
		}
		if strings.HasPrefix(a.ASIN, "B0") != strings.HasPrefix(b.ASIN, "B0") {
			return strings.HasPrefix(a.ASIN, "B0")
		}
		return len(a.Ref) < len(b.Ref)
	})
	return ranked[0]
}

// Result of applying one action.
type Result struct {
	ID    string `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// Apply runs the chosen actions (looked up fresh, so stale ids just fail).
// Merges can take minutes; Apply returns when everything is done.
func (s *Service) Apply(ctx context.Context, ids []string) ([]Result, error) {
	plan, err := s.Plan(ctx)
	if err != nil {
		return nil, err
	}
	byID := map[string]Action{}
	for _, a := range plan {
		byID[a.ID] = a
	}
	// One clean-up at a time across the server and the command line: the
	// run is recorded in the database so both can see it.
	titles := map[string]string{}
	for _, aid := range ids {
		titles[aid] = byID[aid].Title
	}
	if err := s.claimRun(ctx, ids, titles); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.last, s.progress = nil, map[string]float64{} // this run's results, as they come
	s.mu.Unlock()
	stop := make(chan struct{})
	defer func() {
		close(stop)
		s.releaseRun(context.WithoutCancel(ctx))
	}()
	go func() {
		// Also how often a run from the command line shows progress.
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				s.saveRun(context.WithoutCancel(ctx))
			}
		}
	}()

	batch := s.newBatch()
	s.mu.Lock()
	s.batch = batch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.batch = ""
		s.mu.Unlock()
	}()
	var out []Result
	changed := false
	for i := 0; ; i++ {
		if i == len(ids) {
			// Actions added while this ran: take them on, with a fresh plan
			// (the library has changed since).
			s.mu.Lock()
			more := s.more
			s.more = nil
			if len(more) == 0 {
				s.closing = true
			}
			s.mu.Unlock()
			if len(more) == 0 {
				break
			}
			if fresh, err := s.Plan(ctx); err == nil {
				for _, a := range fresh {
					byID[a.ID] = a
				}
				s.mu.Lock()
				for _, id := range more {
					if s.rec.Titles == nil {
						s.rec.Titles = map[string]string{}
					}
					s.rec.Titles[id] = byID[id].Title
				}
				s.mu.Unlock()
			}
			ids = append(ids, more...)
		}
		aid := ids[i]
		a, ok := byID[aid]
		if !ok {
			out = append(out, Result{ID: aid, Error: "no longer applies (the library changed): reload"})
			s.doneRun(ctx, aid)
			continue
		}
		s.setRunning(aid, true)
		s.saveRun(ctx)
		err := s.apply(process.WithProgress(ctx, func(f float64) {
			s.mu.Lock()
			s.progress[aid] = f
			s.mu.Unlock()
		}), a, batch)
		r := Result{ID: aid, OK: err == nil}
		if err != nil {
			r.Error = err.Error()
			s.Log.Warn("clean-up action failed", "action", a.Title, "err", err)
		} else {
			changed = true
			s.Log.Info("clean-up", "done", a.Title)
		}
		out = append(out, r)
		s.mu.Lock()
		s.last = append(s.last, r) // the page sees it now, not when the run ends
		delete(s.progress, aid)
		s.mu.Unlock()
		s.setRunning(aid, false)
		s.doneRun(ctx, aid)
	}
	if changed && s.OnChanged != nil {
		s.OnChanged(context.WithoutCancel(ctx))
	}
	return out, nil
}

func (s *Service) setRunning(id string, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running == nil {
		s.running = map[string]bool{}
	}
	if on {
		s.running[id] = true
	} else {
		delete(s.running, id)
	}
}

func (s *Service) apply(ctx context.Context, a Action, batch string) error {
	switch a.Kind {
	case TrashEmpty, TrashDuplicate, TrashCopy:
		var gone []string
		for _, c := range a.Items {
			if err := s.trash(batch, c.Ref); err != nil {
				return err
			}
			gone = append(gone, c.Ref)
		}
		if a.Kind != TrashEmpty {
			s.dropVersionName(ctx, a.Items[0].BookID, gone...)
		}
		return nil
	case TrashStray:
		for _, f := range a.Files {
			if err := s.trash(batch, filepath.Join(a.Items[0].Ref, f)); err != nil {
				return err
			}
		}
		return nil
	case Merge:
		return s.rebuild(ctx, a.Items[0], batch, Merge)
	case Compress:
		return s.rebuild(ctx, a.Items[0], batch, Compress)
	case AddChapters:
		return s.rebuild(ctx, a.Items[0], batch, AddChapters)
	case FixLabel:
		return s.fixLabel(ctx, a.Items[0])
	}
	return fmt.Errorf("%s isn't something Llibro does automatically", a.Kind)
}

// abs resolves a library-relative path, refusing anything outside the library.
func (s *Service) abs(rel string) (string, error) {
	root := filepath.Clean(s.MediaDir())
	p := filepath.Clean(filepath.Join(root, rel))
	if p == root || !strings.HasPrefix(p, root+string(filepath.Separator)) {
		return "", fmt.Errorf("%q is outside the library", rel)
	}
	if strings.HasPrefix(strings.TrimPrefix(p, root+string(filepath.Separator)), ".llibro-trash") {
		return "", errors.New("that's already in the trash")
	}
	return p, nil
}

// rebuild rewrites a book as one .m4b in its own folder: merging a split
// book (kind Merge), compressing one (Compress: refused unless it really
// re-encodes smaller) or giving it Audible's chapters (AddChapters: never
// re-encoded, refused unless they fit). The new file is checked before the
// old audio goes.
func (s *Service) rebuild(ctx context.Context, c library.Copy, batch, kind string) error {
	dir, err := s.abs(c.Ref)
	if err != nil {
		return err
	}
	sources, cover, err := process.Collect(dir)
	if err != nil {
		return err
	}
	sc, raw, scErr := files.ReadSidecar(dir)
	meta := process.MetaFromSidecar(sc)
	if scErr != nil || meta.Title == "" {
		meta = process.Meta{Title: c.Title, ASIN: c.ASIN, ISBN: c.ISBN}
		if c.Author != "" {
			meta.Authors = []string{c.Author}
		}
	}
	meta.Album = process.AlbumWith(meta.Title, process.FolderLabel(meta.Title, dir)) // a version stays apart from the book's other copies in Plex
	work := filepath.Join(s.WorkDir(), "cleanup-"+id("rebuild", c.Ref))
	os.RemoveAll(work)
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(work)
	if kind == AddChapters {
		meta.ASIN = c.ChaptersASIN // the edition whose chapters fit
	}
	// Adding chapters re-encodes only what must be (MP3 → .m4b); then the
	// compression setting may as well apply.
	out, plan, err := process.BuildBookWith(ctx, sources, []string{cover}, meta, s.Audnexus, work, kind != AddChapters || !aacOnly(c))
	if err != nil {
		return err
	}
	if kind == Compress && plan.Copy {
		return errors.New("left as is: its audio is surround, or already near the compression setting")
	}
	if kind == AddChapters && plan.ChapterOf != "audnexus" {
		return errors.New("left as is: Audible's chapters didn't fit this recording after all")
	}
	// The new file is good: old audio to the trash, new file in place. If
	// placing fails (a network share hiccup), the old files go back, so a
	// book is never left without audio.
	var moved []string
	restore := func() {
		for _, rel := range moved {
			if err := os.Rename(filepath.Join(s.MediaDir(), trashDir, batch, rel), filepath.Join(s.MediaDir(), rel)); err != nil {
				s.Log.Error("couldn't put a file back after a failed merge: it's in the trash", "file", rel, "err", err)
			}
		}
	}
	for _, f := range sources {
		rel, _ := filepath.Rel(s.MediaDir(), f)
		if err := s.trash(batch, rel); err != nil {
			restore()
			return fmt.Errorf("moving the old files aside: %w", err)
		}
		moved = append(moved, rel)
	}
	if err := process.PlaceFile(out, filepath.Join(dir, process.FileName(meta))); err != nil {
		restore()
		return fmt.Errorf("%w (the original files were put back)", err)
	}
	// Keep metadata.json in step with the new chapters (ABS reads them),
	// leaving fields llibro doesn't know about as they were.
	if raw != nil {
		raw["chapters"] = process.SidecarChapters(plan.Chapters)
		if b, err := json.MarshalIndent(raw, "", "  "); err == nil {
			process.WriteFile(filepath.Join(dir, "metadata.json"), b)
		}
	}
	// Its chapters are fixed now: say so at once, rather than when the
	// hourly check gets round to the new file (until then it stayed listed).
	if kind == AddChapters {
		s.DB.Exec(context.WithoutCancel(ctx), `UPDATE library_items SET chapter_count = ?, chapters_weak = 0, chapters_asin = ''
			WHERE source = 'disk' AND ref = ?`, len(plan.Chapters), c.Ref)
	}
	// Empty disc folders (CD1, CD2…) left behind.
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() && p != dir {
			os.Remove(p) // only succeeds when empty
		}
		return nil
	})
	return nil
}

// Trash: <library>/.llibro-trash/<batch>/<original relative path>.

const trashDir = ".llibro-trash"

// TrashBook moves every library folder of a book to the trash (one batch,
// restorable from Cleanup). Used when a request replaces the book.
func (s *Service) TrashBook(ctx context.Context, bookID int64) (int, error) {
	rows, err := s.DB.Query(ctx, "SELECT ref FROM library_items WHERE source = 'disk' AND book_id = ? AND audio_files > 0", bookID)
	if err != nil {
		return 0, err
	}
	var refs []string
	for rows.Next() {
		var ref string
		if err := rows.Scan(&ref); err != nil {
			rows.Close()
			return 0, err
		}
		refs = append(refs, ref)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	batch := s.newBatch()
	for i, ref := range refs {
		if err := s.trash(batch, ref); err != nil && !errors.Is(err, os.ErrNotExist) {
			return i, err
		}
		s.Log.Info("replaced: moved to the trash", "folder", ref)
	}
	return len(refs), nil
}

func (s *Service) newBatch() string { return time.Now().Format("20060102-150405") }

func (s *Service) trash(batch, rel string) error {
	src, err := s.abs(rel)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(src); err != nil {
		return err
	}
	dst := filepath.Join(s.MediaDir(), trashDir, batch, rel)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s is already in this trash batch", rel)
	}
	if err := os.Rename(src, dst); err != nil {
		// Leave no empty batch folders behind (they'd show as "0 items").
		trashRoot := filepath.Join(s.MediaDir(), trashDir)
		for d := filepath.Dir(dst); d != trashRoot && strings.HasPrefix(d, trashRoot); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
		if errors.Is(err, fs.ErrPermission) {
			return errors.New("the file server won't let Llibro move it: its files belong to another user. Audiobookshelf runs as root and writes covers and metadata.json that way. Change their owner on the server, or delete the folder there")
		}
		return err
	}
	return nil
}

type TrashBatch struct {
	Batch string   `json:"batch"`
	At    string   `json:"at"`
	Paths []string `json:"paths"` // top-level items, relative to the library
}

// Trash lists what's in the trash, newest first.
func (s *Service) Trash() ([]TrashBatch, error) {
	root := filepath.Join(s.MediaDir(), trashDir)
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []TrashBatch{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []TrashBatch{}
	for i := len(ents) - 1; i >= 0; i-- {
		e := ents[i]
		if !e.IsDir() {
			continue
		}
		b := TrashBatch{Batch: e.Name(), Paths: []string{}}
		if t, err := time.ParseInLocation("20060102-150405", e.Name(), time.Local); err == nil {
			b.At = t.Format(time.RFC3339)
		}
		base := filepath.Join(root, e.Name())
		filepath.WalkDir(base, func(p string, d os.DirEntry, err error) error {
			if err != nil || p == base {
				return nil
			}
			rel, _ := filepath.Rel(base, p)
			// Report the deepest point where the trashed item starts: a file,
			// or a folder whose original no longer exists in the library.
			if !d.IsDir() {
				b.Paths = append(b.Paths, rel)
				return nil
			}
			if _, err := os.Stat(filepath.Join(s.MediaDir(), rel)); errors.Is(err, os.ErrNotExist) {
				b.Paths = append(b.Paths, rel+"/")
				return filepath.SkipDir
			}
			return nil
		})
		if len(b.Paths) == 0 {
			if !hasFiles(base) {
				removeEmptyDirs(base) // a failed move's leftover folders, nothing else
			}
			continue
		}
		out = append(out, b)
	}
	return out, nil
}

// Restore puts a whole trash batch back where it came from. Nothing in the
// library is overwritten: items whose place is taken are left in the trash.
func (s *Service) Restore(ctx context.Context, batch string) (restored, skipped []string, err error) {
	if batch == "" || strings.ContainsAny(batch, `/\.`) {
		return nil, nil, errors.New("bad batch")
	}
	s.mu.Lock()
	filling := s.batch == batch
	s.mu.Unlock()
	if filling {
		return nil, nil, errors.New("the running clean-up is still moving things into this batch: restore it when it's done")
	}
	base := filepath.Join(s.MediaDir(), trashDir, batch)
	bs, err := s.Trash()
	if err != nil {
		return nil, nil, err
	}
	for _, b := range bs {
		if b.Batch != batch {
			continue
		}
		for _, rel := range b.Paths {
			rel = strings.TrimSuffix(rel, "/")
			dst := filepath.Join(s.MediaDir(), rel)
			if _, err := os.Lstat(dst); err == nil {
				skipped = append(skipped, rel)
				continue
			}
			os.MkdirAll(filepath.Dir(dst), 0o755)
			if err := os.Rename(filepath.Join(base, rel), dst); err != nil {
				skipped = append(skipped, rel)
				continue
			}
			restored = append(restored, rel)
		}
	}
	removeEmptyDirs(base)
	if len(restored) > 0 && s.OnChanged != nil {
		s.OnChanged(context.WithoutCancel(ctx))
	}
	return restored, skipped, nil
}

// PurgeOld deletes trash batches older than keep.
func (s *Service) PurgeOld(keep time.Duration) {
	root := filepath.Join(s.MediaDir(), trashDir)
	ents, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range ents {
		t, err := time.ParseInLocation("20060102-150405", e.Name(), time.Local)
		if err == nil && time.Since(t) > keep {
			if err := os.RemoveAll(filepath.Join(root, e.Name())); err == nil {
				s.Log.Info("emptied old trash", "batch", e.Name())
			}
		}
	}
	removeEmptyDirs(root)
}

func removeEmptyDirs(root string) {
	var dirs []string
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			dirs = append(dirs, p)
		}
		return nil
	})
	for i := len(dirs) - 1; i >= 0; i-- {
		os.Remove(dirs[i]) // only empty ones go
	}
}

// Background application (merges take minutes; HTTP requests through
// Cloudflare time out after 100 s).

type Status struct {
	Busy     bool               `json:"busy"`
	Running  []string           `json:"running"`            // being applied now
	Queued   []string           `json:"queued"`             // waiting in the current run
	Titles   map[string]string  `json:"titles,omitempty"`   // action id → what it does
	Progress map[string]float64 `json:"progress,omitempty"` // running action → 0-1, for long ones
	Last     []Result           `json:"last,omitempty"`     // this run's results as they come, or the last run's
}

var ErrBusy = errors.New("clean-up is already running")

// Start applies ids in the background.
// While a run is going, more actions join its queue.
func (s *Service) Start(ids []string) error {
	s.mu.Lock()
	if s.busy {
		defer s.mu.Unlock()
		if s.closing {
			return ErrBusy // finishing up: start a new run in a moment
		}
		for _, id := range ids {
			if !slices.Contains(s.rec.Queued, id) && !s.running[id] && !slices.Contains(s.more, id) {
				s.more = append(s.more, id)
				s.rec.Queued = append(s.rec.Queued, id)
			}
		}
		return nil
	}
	s.mu.Unlock()
	if _, ok := s.loadRun(context.Background()); ok {
		return ErrBusy // a run from the command line
	}
	s.mu.Lock()
	s.busy, s.closing, s.more = true, false, nil
	s.mu.Unlock()
	go func() {
		res, err := s.Apply(context.Background(), ids)
		if err != nil {
			s.Log.Warn("clean-up couldn't start", "err", err)
			res = []Result{{Error: err.Error()}} // no ID: the whole run failed
		}
		s.mu.Lock()
		s.busy, s.closing, s.last = false, false, res
		s.mu.Unlock()
	}()
	return nil
}

func (s *Service) Status(ctx context.Context) Status {
	s.mu.Lock()
	st := Status{Busy: s.busy, Running: []string{}, Queued: []string{}, Last: slices.Clone(s.last), Progress: maps.Clone(s.progress)}
	for id := range s.running {
		st.Running = append(st.Running, id)
	}
	s.mu.Unlock()
	// A run from another process (the command line) counts too.
	if rec, ok := s.loadRun(ctx); ok {
		st.Busy = true
		for _, id := range rec.Running {
			if !slices.Contains(st.Running, id) {
				st.Running = append(st.Running, id)
			}
		}
		for _, id := range rec.Queued {
			if !slices.Contains(st.Running, id) {
				st.Queued = append(st.Queued, id)
			}
		}
		st.Titles = rec.Titles
		if rec.Owner != processID { // a run from the command line
			st.Progress, st.Last = rec.Progress, rec.Done
		}
	}
	return st
}

// runRecord is the clean-up run in progress, kept in the settings table so
// every llibro process sees it. A record whose heartbeat stopped (the
// process died) is ignored after runStale.
type runRecord struct {
	Owner     string             `json:"owner"`
	Heartbeat int64              `json:"heartbeat"`
	Running   []string           `json:"running"`
	Queued    []string           `json:"queued"`
	Titles    map[string]string  `json:"titles"`
	Progress  map[string]float64 `json:"progress,omitempty"`
	Done      []Result           `json:"done,omitempty"` // results so far
}

const (
	runKey   = "cleanup-run"
	runStale = 90 * time.Second
)

// processID tells this process's runs from others'.
var processID = fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())

// Resume takes up a clean-up cut off by a restart (a redeploy, a crash):
// the actions it was running or had queued start again, after the
// half-built files are cleared away. Nothing was lost: a rebuild only swaps
// in its new file once it's built and checked.
func (s *Service) Resume(ctx context.Context) {
	var rec runRecord
	if s.DB == nil {
		return
	}
	if ok, err := settings.Get(ctx, s.DB, runKey, &rec); err != nil || !ok || rec.Owner == "" || rec.Owner == processID {
		return
	}
	if time.Since(time.Unix(rec.Heartbeat, 0)) <= runStale {
		return // still alive (a command-line run)
	}
	var ids []string
	for _, id := range append(slices.Clone(rec.Running), rec.Queued...) {
		if !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	settings.Set(ctx, s.DB, runKey, runRecord{}) // that run is over
	if wd := s.WorkDir(); wd != "" {
		if old, _ := filepath.Glob(filepath.Join(wd, "cleanup-*")); len(old) > 0 {
			for _, d := range old {
				os.RemoveAll(d)
			}
		}
	}
	if len(ids) == 0 {
		return
	}
	s.Log.Info("resuming a clean-up cut off by a restart", "actions", len(ids))
	if err := s.Start(ids); err != nil {
		s.Log.Warn("couldn't resume the clean-up", "err", err)
	}
}

func (s *Service) loadRun(ctx context.Context) (runRecord, bool) {
	var rec runRecord
	if s.DB == nil {
		return rec, false
	}
	ok, err := settings.Get(ctx, s.DB, runKey, &rec)
	if err != nil || !ok || rec.Owner == "" || time.Since(time.Unix(rec.Heartbeat, 0)) > runStale {
		return rec, false
	}
	return rec, true
}

func (s *Service) claimRun(ctx context.Context, ids []string, titles map[string]string) error {
	if rec, ok := s.loadRun(ctx); ok && rec.Owner != processID {
		return ErrBusy
	}
	s.mu.Lock()
	s.rec = runRecord{Owner: processID, Queued: slices.Clone(ids), Titles: titles}
	s.mu.Unlock()
	return s.saveRun(ctx)
}

func (s *Service) saveRun(ctx context.Context) error {
	s.mu.Lock()
	rec := s.rec
	rec.Heartbeat = time.Now().Unix()
	rec.Running = []string{}
	for id := range s.running {
		rec.Running = append(rec.Running, id)
	}
	rec.Queued = slices.Clone(rec.Queued)
	rec.Progress = maps.Clone(s.progress)
	rec.Done = slices.Clone(s.last)
	s.mu.Unlock()
	if s.DB == nil {
		return nil
	}
	return settings.Set(ctx, s.DB, runKey, rec)
}

func (s *Service) doneRun(ctx context.Context, id string) {
	s.mu.Lock()
	s.rec.Queued = slices.DeleteFunc(s.rec.Queued, func(x string) bool { return x == id })
	s.mu.Unlock()
	s.saveRun(ctx)
}

func (s *Service) releaseRun(ctx context.Context) {
	s.mu.Lock()
	s.rec = runRecord{}
	s.mu.Unlock()
	if s.DB != nil {
		settings.Set(ctx, s.DB, runKey, runRecord{})
	}
}

// TrashFolder moves one library folder (a book, or one version of it) to
// the trash, restorable for the retention period. Only folders llibro knows
// as library copies can be removed this way.
func (s *Service) TrashFolder(ctx context.Context, ref string) error {
	if _, ok := s.loadRun(ctx); ok {
		return ErrBusy
	}
	var bookID int64
	if err := s.DB.QueryRow(ctx, "SELECT COALESCE(max(book_id), 0) FROM library_items WHERE source = 'disk' AND ref = ?", ref).Scan(&bookID); err != nil {
		return err
	}
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM library_items WHERE source = 'disk' AND ref = ?", ref).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s isn't a book folder in the library", ref)
	}
	if err := s.trash(s.newBatch(), ref); err != nil {
		return err
	}
	// Gone from the library now, not at the next scan: the book's versions
	// update as soon as the page reloads them.
	if _, err := s.DB.Exec(ctx, "DELETE FROM library_items WHERE source = 'disk' AND ref = ?", ref); err != nil {
		s.Log.Warn("forgetting a deleted folder", "folder", ref, "err", err)
	}
	s.Log.Info("deleted from the library (in the trash)", "folder", ref)
	s.dropVersionName(ctx, bookID, ref)
	if s.OnChanged != nil {
		s.OnChanged(context.WithoutCancel(ctx))
	}
	return nil
}

// EmptyTrash deletes everything in the trash now, instead of after the
// retention period. Refused while a clean-up runs.
func (s *Service) EmptyTrash(ctx context.Context) (int, error) {
	// During a run, everything but the batch it's moving things into.
	s.mu.Lock()
	keep := s.batch
	s.mu.Unlock()
	if keep == "" {
		if rec, ok := s.loadRun(ctx); ok && rec.Owner != processID {
			return 0, ErrBusy // a command-line run's batch isn't known here
		}
	}
	root := filepath.Join(s.MediaDir(), trashDir)
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range ents {
		if !e.IsDir() || e.Name() == keep {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, e.Name())); err != nil {
			return n, err
		}
		n++
	}
	s.Log.Info("trash emptied", "batches", n)
	return n, nil
}

// AcceptLength records a book's current audio length as right (another
// edition, bonus material…), so it isn't flagged until the audio changes.
func (s *Service) AcceptLength(ctx context.Context, ref string) error {
	res, err := s.DB.Exec(ctx, `UPDATE books SET length_ok_sec =
		(SELECT max(audio_sec) FROM library_items WHERE source = 'disk' AND ref = ?)
		WHERE id = (SELECT book_id FROM library_items WHERE source = 'disk' AND ref = ?)`, ref, ref)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s isn't in the library", ref)
	}
	return nil
}

func orUnknown(s string) string {
	if s == "" {
		return "with no narrator"
	}
	return s
}

// fixLabel rewrites a copy's narrator and edition to the ones its audio
// matched: metadata.json, Audiobookshelf, and llibro's own record.
func (s *Service) fixLabel(ctx context.Context, c library.Copy) error {
	if c.EditionNarrator == "" || c.EditionASIN == "" {
		return errors.New("no matching edition to relabel to")
	}
	dir, err := s.abs(c.Ref)
	if err != nil {
		return err
	}
	_, raw, err := files.ReadSidecar(dir)
	if err != nil || raw == nil {
		raw = map[string]any{"title": c.Title, "authors": []string{c.Author}}
	}
	if a, _ := raw["asin"].(string); !strings.EqualFold(a, c.EditionASIN) {
		delete(raw, "isbn") // belonged to the edition it was wrongly labelled as
	}
	raw["narrators"] = []string{c.EditionNarrator}
	raw["asin"] = c.EditionASIN
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := process.WriteFile(filepath.Join(dir, "metadata.json"), b); err != nil {
		return err
	}
	if _, err := s.DB.Exec(ctx, "UPDATE library_items SET narrator = ?, asin = ? WHERE source = 'disk' AND ref = ?", c.EditionNarrator, c.EditionASIN, c.Ref); err != nil {
		return err
	}
	if s.ABS != nil {
		if client := s.ABS(); client.Enabled() {
			var itemID string
			if s.DB.QueryRow(ctx, "SELECT ref FROM library_items WHERE source = 'abs' AND rel_path = ?", c.Ref).Scan(&itemID) == nil {
				if err := client.UpdateMetadata(ctx, itemID, map[string]any{"narrators": []string{c.EditionNarrator}, "asin": c.EditionASIN}); err != nil {
					s.Log.Warn("relabelled the folder, but Audiobookshelf didn't take it", "folder", c.Ref, "err", err)
				}
			}
		}
	}
	return nil
}

// Relabel makes a library copy the given Audible edition ("Fix Match"):
// title, authors, narrators, series and edition in metadata.json and
// Audiobookshelf, then a rescan, so the copy moves to the right book.
// Chapters and anything else in metadata.json are kept.
func (s *Service) Relabel(ctx context.Context, ref string, p audible.Product) error {
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM library_items WHERE source = 'disk' AND ref = ?", ref).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%s isn't a book folder in the library", ref)
	}
	dir, err := s.abs(ref)
	if err != nil {
		return err
	}
	_, raw, err := files.ReadSidecar(dir)
	if err != nil || raw == nil {
		raw = map[string]any{}
	}
	series := []string{}
	absSeries := []map[string]string{}
	for _, se := range p.Series {
		name := se.Name
		if se.Sequence != "" {
			name += " #" + se.Sequence
		}
		series = append(series, name)
		absSeries = append(absSeries, map[string]string{"name": se.Name, "sequence": se.Sequence})
	}
	raw["title"], raw["subtitle"], raw["authors"], raw["narrators"] = p.Title, p.Subtitle, p.Authors, p.Narrators
	raw["series"], raw["asin"], raw["abridged"] = series, p.ASIN, p.Abridged
	delete(raw, "isbn")
	if p.Summary != "" {
		raw["description"] = p.Summary
	}
	if len(p.ReleaseDate) >= 4 {
		raw["publishedYear"] = p.ReleaseDate[:4]
	}
	if p.Publisher != "" {
		raw["publisher"] = p.Publisher
	}
	b, err := json.MarshalIndent(raw, "", "  ")
	if err != nil {
		return err
	}
	if err := process.WriteFile(filepath.Join(dir, "metadata.json"), b); err != nil {
		return err
	}
	narrator := ""
	if len(p.Narrators) > 0 {
		narrator = p.Narrators[0]
	}
	// Forget the old edition match; the next pass checks the new label.
	if _, err := s.DB.Exec(ctx, `UPDATE library_items SET title = ?, asin = ?, narrator = ?, edition_stamp = '', edition_match = ''
		WHERE source = 'disk' AND ref = ?`, p.Title, p.ASIN, narrator, ref); err != nil {
		return err
	}
	if s.ABS != nil {
		if client := s.ABS(); client.Enabled() {
			var itemID string
			if s.DB.QueryRow(ctx, "SELECT ref FROM library_items WHERE source = 'abs' AND rel_path = ?", ref).Scan(&itemID) == nil {
				authors := []map[string]string{}
				for _, a := range p.Authors {
					authors = append(authors, map[string]string{"name": a})
				}
				meta := map[string]any{"title": p.Title, "subtitle": p.Subtitle, "authors": authors, "narrators": p.Narrators,
					"series": absSeries, "asin": p.ASIN, "isbn": nil, "abridged": p.Abridged}
				if p.Summary != "" {
					meta["description"] = p.Summary
				}
				if err := client.UpdateMetadata(ctx, itemID, meta); err != nil {
					s.Log.Warn("relabelled the folder, but Audiobookshelf didn't take it", "folder", ref, "err", err)
				}
			}
		}
	}
	s.Log.Info("match fixed", "folder", ref, "asin", p.ASIN, "title", p.Title, "narrator", narrator)
	if s.OnChanged != nil {
		s.OnChanged(context.WithoutCancel(ctx))
	}
	return nil
}

func gb(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}

// aacOnly: the copy's audio is AAC (.m4b/.m4a), so it can be rewritten
// without re-encoding.
func aacOnly(c library.Copy) bool {
	return len(c.Formats) > 0 && !slices.ContainsFunc(c.Formats, func(f string) bool { return f != "m4b" && f != "m4a" })
}

// hasFiles reports whether anything but folders is under dir.
func hasFiles(dir string) bool {
	found := false
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || (!d.IsDir() && p != dir) {
			found = true // unreadable counts as "something there"
			return filepath.SkipAll
		}
		return nil
	})
	return found
}
