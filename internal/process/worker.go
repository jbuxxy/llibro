package process

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/download"
	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/requests"
)

// Worker picks up downloaded requests one at a time and puts the book in
// the library.
type Worker struct {
	Requests *requests.Store
	Clients  *download.Store
	Audible  *audible.Client
	Audnexus *Audnexus
	MediaDir func() string // the library folder (current setting)
	WorkDir  func() string // scratch space for building, ideally on the downloads disk
	// KeepSeeding leaves finished torrents in the client after import.
	KeepSeeding func() bool
	// SeedFor is how long a finished torrent seeds after import before it's
	// removed (when not KeepSeeding); nil or 0 removes it right away.
	SeedFor func() time.Duration
	// OnReplace moves a book's current library copies to the trash, for a
	// request that replaces them. Called after the new copy is built and
	// verified, just before it's placed. Returns how many it moved.
	OnReplace func(ctx context.Context, bookID int64) (int, error)
	// OnWrongVersion is called when a download's length shows it isn't the
	// requested edition. The copy was kept in folder (relative to the
	// library); the callback re-searches and asks the admin about the copy.
	OnWrongVersion func(ctx context.Context, r requests.Request, folder string, gotSec int)
	// OnExtra is called when a book that came along in a collection (not
	// asked for) is in the library at folder: the admin decides on it.
	OnExtra func(ctx context.Context, r requests.Request, folder string)
	// OnRetry wakes the request searcher: a download was thrown away and its
	// request is searching again.
	OnRetry func()
	// Called after a book is placed: rescan llibro's library and tell ABS/Plex.
	OnImported func(ctx context.Context)
	Log        *slog.Logger

	kick chan struct{}
	once sync.Once
}

func (w *Worker) init() { w.once.Do(func() { w.kick = make(chan struct{}, 1) }) }

func (w *Worker) Kick() {
	w.init()
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

func (w *Worker) Run(ctx context.Context) {
	w.init()
	// A restart mid-processing leaves requests in Processing: start them over
	// (the download is untouched until a book is placed, and Place never
	// overwrites, so redoing the work is safe).
	if n, err := w.Requests.ResumeInterrupted(ctx); err == nil && n > 0 {
		w.Log.Info("resuming interrupted processing", "requests", n)
	}
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		w.pass(ctx)
		w.removeSeeded(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-w.kick:
		}
	}
}

func (w *Worker) pass(ctx context.Context) {
	defer func() {
		if r := recover(); r != nil {
			w.Log.Error("processing crashed; continuing", "panic", r)
		}
	}()
	rows, err := w.Requests.DB.Query(ctx, "SELECT id FROM requests WHERE status = ? ORDER BY updated_at", requests.Downloaded)
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		rows.Scan(&id)
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if ctx.Err() != nil {
			return
		}
		r, err := w.Requests.Get(ctx, id)
		if err != nil {
			continue
		}
		if err := w.Process(ctx, r); err != nil {
			w.Log.Warn("processing failed", "book", r.Title, "err", err)
			w.Requests.SetStatus(ctx, r.ID, requests.Failed, "Couldn't add it to the library: "+err.Error()+". The download was kept.")
		}
	}
}

// Process builds, verifies and places one book, then clears the download.
func (w *Worker) Process(ctx context.Context, r requests.Request) error {
	d := r.Download
	if d == nil || d.Status != download.Completed || d.Path == "" {
		return errors.New("no finished download to process")
	}
	start := time.Now()
	w.Requests.SetStatus(ctx, r.ID, requests.Processing, "Merging and tagging")
	sources, folderCover, err := Collect(d.Path)
	if err != nil {
		return err
	}
	// Much longer than the book: a collection. Split it into its books
	// (each queued on its own) before any converting.
	if want := r.RuntimeMin * 60; want > 0 && w.Audible != nil {
		if probe, err := MakePlan(ctx, sources, ""); err == nil && probe.Duration > float64(want)*1.6 && probe.Duration-float64(want) > 3600 {
			done, err := w.splitCollection(ctx, r, *d, probe)
			if err != nil {
				return err
			}
			if done {
				return nil
			}
			// Couldn't split with confidence: it's kept aside below as
			// another version, and the admin decides. Unless it's huge:
			// ffmpeg's index for one file that long outgrows the memory a
			// small container has.
			if hours := probe.Duration / 3600; hours > 45 {
				return fmt.Errorf("couldn't tell where each book starts in this %.0f-hour collection, and it's too long to join into one file. Pick a release with one book, or split it by hand", hours)
			}
		}
	}

	meta := w.metaFor(ctx, r)
	// Another narration of a book you have: this copy and the one you have
	// are each named for their narrator, folder and album tag (version.go).
	var ver versionPlan
	if r.AddVersion && len(meta.Narrators) > 0 {
		ver = w.planVersion(ctx, r.BookID, CopyLabel(meta.Title+" "+meta.Subtitle, "", meta.Narrators[0]))
		meta.Album = AlbumWith(meta.Title, ver.label)
	}
	work := filepath.Join(w.WorkDir(), "request-"+strconv.FormatInt(r.ID, 10))
	os.RemoveAll(work)
	if err := os.MkdirAll(work, 0o755); err != nil {
		return err
	}
	defer os.RemoveAll(work)

	// Audible's cover first: consistent, 1000 px, and not whatever image the
	// uploader included. The download's own picture is the fallback.
	var covers []string
	if r.CoverURL != "" {
		if p, err := fetchCover(ctx, r.CoverURL, filepath.Join(work, "cover.jpg")); err == nil {
			covers = append(covers, p)
		}
	}
	// Long conversions say how far they've got, on the request.
	shown := -1
	reporting := WithProgress(ctx, func(f float64) {
		if pc := int(f*100) / 5 * 5; pc != shown {
			shown = pc
			w.Requests.SetStatus(ctx, r.ID, requests.Processing, fmt.Sprintf("Converting: %d%%", pc))
		}
	})
	out, plan, err := BuildBook(reporting, sources, append(covers, folderCover), meta, w.Audnexus, work)
	if errors.Is(err, ErrDamaged) {
		// The release's audio is broken (re-encoding hit it): block it
		// and try another.
		w.discard(ctx, r, *d, "its audio is damaged")
		return nil
	}
	if err != nil {
		return err
	}
	// Copied without re-encoding, nothing has decoded the audio yet: spot
	// check it, so a broken release is caught now, not weeks later.
	if plan.Copy {
		w.Requests.SetStatus(ctx, r.ID, requests.Processing, "Checking the audio")
		if at, err := Damaged(ctx, out); err == nil && at >= 0 {
			w.discard(ctx, r, *d, fmt.Sprintf("its audio is damaged (by %s)", clock(at)))
			return nil
		}
	}

	// Is it the version that was asked for? The length tells: different
	// narrations, abridged editions and dramatizations all differ by more
	// than 3% / 10 minutes.
	wrong := false
	if want := r.RuntimeMin * 60; want > 0 {
		if d := int(plan.Duration) - want; d > max(want*3/100, 600) || -d > max(want*3/100, 600) {
			wrong = true
			w.Log.Warn("download is a different version", "book", r.Title, "got", int(plan.Duration), "wanted", want)
		}
	}

	// Asked for another version, got one of the copies already here (a
	// release that didn't name its narrator): nothing worth keeping. Throw
	// it away, block the release and search again.
	if wrong && (r.AddVersion || r.Replace) {
		for _, h := range w.Requests.Held(ctx, r.BookID) {
			hs := h.RuntimeMin * 60
			if diff := int(plan.Duration) - hs; hs > 0 && max(diff, -diff) <= max(hs*3/100, 600) {
				who := "a copy"
				if h.Narrator != "" {
					who = h.Narrator + "'s version"
				}
				w.discard(ctx, r, *d, fmt.Sprintf("it's %s, which you already have (%s)", who, hoursMin(hs)))
				return nil
			}
		}
	}

	replaced := 0
	if r.Replace && !wrong && w.OnReplace != nil {
		if replaced, err = w.OnReplace(ctx, r.BookID); err != nil {
			return fmt.Errorf("couldn't move the old copy to the trash: %w", err)
		}
	}

	media := w.MediaDir()
	folder := FolderFor(meta)
	name := "" // the .m4b's name: from the book's title unless set below
	switch {
	case wrong:
		// Not what was asked for: kept in its own folder until the admin
		// decides, so it never takes the place of the real thing.
		folder += " (other version, " + hoursMin(int(plan.Duration)) + ")"
	case r.AddVersion && len(meta.Narrators) > 0:
		// Another narration of a book you have: its own folder, named for
		// the narrator, beside the copy you have (where Preview Rename
		// puts versions), not under the edition's own title and series.
		if ver.main != "" {
			folder = ver.base
			// And its file named like the main copy's (the book's title,
			// as Preview Rename names every copy), not the edition's own
			// ("… (Narrated by Stephen Fry)").
			if f := onlyAudio(filepath.Join(media, ver.main)); f != "" {
				name = strings.TrimSuffix(f, filepath.Ext(f)) + ".m4b"
			}
		}
		folder = Labelled(folder, ver.label)
	}
	dest := filepath.Join(media, folder)
	final, err := Place(out, plan.Cover, meta, plan.Chapters, dest, name)
	if errors.Is(err, ErrOccupied) {
		return fmt.Errorf("%s already has audio in it", strings.TrimPrefix(dest, media+"/"))
	}
	if err != nil {
		return err
	}
	if wrong {
		// Kept aside: tagged apart from the book's other copies too.
		if _, err := SyncAlbum(final); err != nil {
			w.Log.Warn("couldn't set a kept-aside copy's album tag", "file", final, "err", err)
		}
	} else if ver.mainLabel != "" {
		w.labelMainCopy(ctx, ver.main, ver.mainLabel)
	}
	relPath, _ := filepath.Rel(media, final)
	w.Log.Info("added to library", "book", r.Title, "file", relPath, "chapters", len(plan.Chapters),
		"from", plan.ChapterOf, "copy", plan.Copy, "secs", int(time.Since(start).Seconds()))

	// The library copy is verified and in place: clear the download.
	w.removeDownload(ctx, *d)
	if wrong {
		if w.OnWrongVersion != nil {
			w.OnWrongVersion(ctx, r, filepath.Dir(relPath), int(plan.Duration))
		}
		if w.OnImported != nil {
			w.OnImported(ctx)
		}
		return nil
	}
	if r.FromRequest != 0 && w.OnExtra != nil {
		w.OnExtra(ctx, r, filepath.Dir(relPath))
	}
	detail := "In your library: " + relPath
	if replaced > 0 {
		detail += ". The old copy is in Cleanup's trash."
	}
	w.Requests.SetStatus(ctx, r.ID, requests.Available, detail)
	if w.OnImported != nil {
		w.OnImported(ctx)
	}
	return nil
}

// discard throws away a download that's no use (a copy already in the
// library, or broken audio): the release is blocked and the request
// searches again.
func (w *Worker) discard(ctx context.Context, r requests.Request, d requests.Download, reason string) {
	w.Log.Info("download thrown away", "book", r.Title, "release", d.Title, "reason", reason)
	if err := w.Requests.Discarded(ctx, r, reason); err != nil {
		w.Log.Warn("re-searching after a discarded download", "err", err)
	}
	w.Requests.MarkDownload(ctx, d.ID, download.Failed, reason)
	if d.Protocol != "manual" {
		if w.keepMamSeed(ctx, d) {
			w.Log.Info("keeping MyAnonamouse torrent seeding", "book", r.Title, "release", d.Title)
		} else if err := w.Clients.Remove(ctx, d.ClientID, d.Ref, true); err != nil {
			w.Log.Warn("couldn't remove the download from the client", "err", err)
		}
	}
	if w.OnRetry != nil {
		w.OnRetry()
	}
}

func (w *Worker) removeDownload(ctx context.Context, d requests.Download) {
	if d.Protocol == "manual" {
		// A book cut from a collection lives in llibro's work folder: done
		// with it now.
		if wd := w.WorkDir(); wd != "" && download.Inside(wd, d.Path) && strings.Contains(d.Path, string(filepath.Separator)+"split-") {
			os.RemoveAll(d.Path)
			os.Remove(filepath.Dir(d.Path)) // the collection's folder, once empty
		}
		// Imported by hand from a folder: nothing to remove from a client,
		// and the source files are the admin's to keep or delete.
		w.Requests.MarkDownload(ctx, d.ID, download.Imported, "")
		return
	}
	if d.Protocol == "torrent" && w.KeepSeeding != nil && w.KeepSeeding() {
		// The library has its own copy; the client's share limits decide
		// when the torrent goes.
		w.Requests.MarkDownload(ctx, d.ID, download.Imported, "")
		return
	}
	seed := time.Duration(0)
	if d.Protocol == "torrent" && w.SeedFor != nil {
		seed = w.SeedFor()
	}
	// MyAnonamouse asks for 72 hours of seeding within 30 days. Two weeks
	// leaves room for the client being off, and is the floor even when the
	// seed-time setting is shorter.
	if d.Protocol == "torrent" && mamIndexer(d.Indexer) && seed < 14*24*time.Hour {
		seed = 14 * 24 * time.Hour
	}
	if seed > 0 {
		// Seed a while first; removeSeeded takes it out when time is up.
		w.Requests.MarkDownload(ctx, d.ID, download.Imported, "")
		w.Requests.SeedUntil(ctx, d.ID, time.Now().Add(seed))
		return
	}
	if err := w.Clients.Remove(ctx, d.ClientID, d.Ref, true); err != nil {
		w.Log.Warn("couldn't remove the finished download from the client", "err", err)
	}
	// SABnzbd keeps a completed job's files when the job is deleted, so
	// remove the job's folder ourselves, but only if it is inside the
	// client's own completed-downloads folder.
	if c, _, err := w.Clients.Client(ctx, d.ClientID); err == nil {
		if owner, ok := c.(download.FolderOwner); ok {
			if dir, err := owner.CompleteDir(ctx); err == nil && download.Inside(dir, d.Path) {
				if err := os.RemoveAll(jobFolder(dir, d.Path)); err != nil {
					w.Log.Warn("couldn't delete the finished download's files", "path", d.Path, "err", err)
				}
			} else if err == nil {
				w.Log.Warn("not deleting a download outside the client's completed folder", "path", d.Path, "completed", dir)
			}
		}
	}
	w.Requests.MarkDownload(ctx, d.ID, download.Imported, "")
}

// jobFolder is what to delete for a finished job at path inside the
// client's completed folder: the job's own folder when path is a file in
// it (completed/<category>/<job>/book.m4b), never the category folder or
// the completed folder itself; else path.
func jobFolder(completed, path string) string {
	if fi, err := os.Stat(path); err != nil || fi.IsDir() {
		return path
	}
	parent := filepath.Dir(path)
	rel, err := filepath.Rel(completed, parent)
	if err != nil || rel == "." || !strings.Contains(rel, string(filepath.Separator)) {
		return path
	}
	return parent
}

// metaFor gathers tags: the request's fields, filled out from Audible.
func (w *Worker) metaFor(ctx context.Context, r requests.Request) Meta {
	m := Meta{Title: r.Title, Subtitle: r.Subtitle, Authors: slices.Clone(r.Authors), Narrators: r.Narrators, ASIN: r.ASIN, Language: r.Language, Abridged: r.Abridged}
	// Keep the library's spelling of an author it already has ("J. R. R.
	// Tolkien" vs Audible's "J.R.R. Tolkien"), in the folder and the tags,
	// so players don't show the author twice.
	if len(m.Authors) > 0 && w.MediaDir != nil {
		m.Authors[0] = ExistingAuthor(w.MediaDir(), m.Authors[0])
	}
	m.Series = audible.WorkSeries(r.Series)
	// Listed in several series (reading orders): file it with the books of
	// that author already in the library, in the series folder they're in
	if len(m.Authors) > 0 && w.MediaDir != nil {
		dir := filepath.Join(w.MediaDir(), safe(m.Authors[0]))
		m.Series = PreferSeries(m.Series, func(name string) bool {
			_, err := os.Stat(filepath.Join(dir, safe(name)))
			return err == nil
		})
	}
	if w.Audible != nil {
		if p, err := w.Audible.Product(ctx, r.ASIN); err == nil {
			m.Description, m.Publisher, m.ReleaseDate = p.Summary, p.Publisher, p.ReleaseDate
		}
	}
	return m
}

func fetchCover(ctx context.Context, coverURL, dst string) (string, error) {
	u := coverURL
	if i := strings.Index(u, "._SL"); i >= 0 {
		if j := strings.Index(u[i+1:], "_."); j >= 0 {
			u = u[:i] + "._SL1000" + u[i+1+j:]
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	res, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("cover: %s", res.Status)
	}
	f, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	if _, err := io.Copy(f, io.LimitReader(res.Body, 10<<20)); err != nil {
		f.Close()
		return "", err
	}
	return dst, f.Close()
}

func mamIndexer(name string) bool {
	n := strings.ToLower(name)
	return strings.Contains(n, "myanonamouse") || n == "mam"
}

// mamMustSeed is a MyAnonamouse torrent that finished downloading. The
// site counts that snatch until it has been seeded, even if Llibro cannot
// use the files.
func mamMustSeed(protocol, indexer, status string, progress float64) bool {
	return protocol == "torrent" && mamIndexer(indexer) && (status == download.Completed || progress >= 1)
}

// keepMamSeed leaves a finished MyAnonamouse torrent in the client and
// lifts qBittorrent's share limits so it can keep seeding. Reports whether
// the torrent was kept.
func (w *Worker) keepMamSeed(ctx context.Context, d requests.Download) bool {
	if !mamMustSeed(d.Protocol, d.Indexer, d.Status, d.Progress) {
		return false
	}
	if c, _, err := w.Clients.Client(ctx, d.ClientID); err == nil {
		if s, ok := c.(interface {
			SeedWithoutLimit(context.Context, string) error
		}); ok {
			if err := s.SeedWithoutLimit(ctx, d.Ref); err != nil {
				w.Log.Warn("couldn't lift the seed limit", "err", err)
			}
		}
	}
	return true
}

func hoursMin(sec int) string {
	m := (sec + 30) / 60
	return fmt.Sprintf("%dh %02dm", m/60, m%60)
}

// removeSeeded removes finished torrents (and their files) from the client
// once their seed time after import is up.
func (w *Worker) removeSeeded(ctx context.Context) {
	due, err := w.Requests.SeedingDone(ctx, time.Now())
	if err != nil {
		return
	}
	for _, d := range due {
		if err := w.Clients.Remove(ctx, d.ClientID, d.Ref, true); err != nil && !errors.Is(err, download.ErrNoClient) {
			w.Log.Warn("couldn't remove a seeded torrent", "title", d.Title, "err", err)
			continue
		}
		w.Requests.SeedingRemoved(ctx, d.ID)
		w.Log.Info("finished seeding, removed", "title", d.Title)
	}
}

// mainCopy is the folder of a book's main copy in the library (the starred
// one, or else the first) and its label (CopyLabel: its edition or
// narrator). "" if it has none.
func (w *Worker) mainCopy(ctx context.Context, bookID int64) (ref, label string) {
	var title, narrator string
	w.Requests.DB.QueryRow(ctx, `SELECT li.ref, li.title, CASE WHEN li.edition_narrator <> '' AND li.edition_match IN ('verified', 'mislabelled') THEN li.edition_narrator ELSE li.narrator END
		FROM library_items li JOIN books b ON b.id = li.book_id
		WHERE li.book_id = ? AND li.source = 'disk' AND li.audio_files > 0
		ORDER BY CASE WHEN li.ref = b.favorite_ref THEN 0 ELSE 1 END, li.id LIMIT 1`, bookID).Scan(&ref, &title, &narrator)
	return ref, CopyLabel(title, ref, narrator)
}

// versionPlan is where another narration of a book goes, beside the copy
// you have.
type versionPlan struct {
	base      string // the book's plain folder ("" = no copy in the library)
	label     string // the new copy's label: its narrator, or "Version N"
	main      string // the copy you have: its folder
	mainLabel string // its label, once the new one is in ("" = it has one)
}

// label is the new copy's (CopyLabel).
func (w *Worker) planVersion(ctx context.Context, bookID int64, label string) versionPlan {
	ref, mainNarr := w.mainCopy(ctx, bookID)
	if ref == "" {
		return versionPlan{label: label}
	}
	labels := VersionLabels([]string{mainNarr, label})
	p := versionPlan{label: labels[1], main: ref}
	if note := reOtherVersion.FindString(ref); note != "" {
		p.base = strings.TrimSuffix(ref, note) // kept aside: not renamed
		return p
	}
	var had string
	p.base, had = SplitLabel(ref, mainNarr)
	if had == "" {
		p.mainLabel = labels[0]
	}
	return p
}

// labelMainCopy names the copy you had for its narrator, now that the book
// has another: its folder, and its file's album tag.
func (w *Worker) labelMainCopy(ctx context.Context, ref, label string) {
	media := w.MediaDir()
	to := Labelled(ref, label)
	if _, err := os.Lstat(filepath.Join(media, to)); err == nil {
		w.Log.Warn("couldn't name the copy you had for its narrator: the folder exists", "folder", to)
		return
	}
	if err := os.Rename(filepath.Join(media, ref), filepath.Join(media, to)); err != nil {
		w.Log.Warn("couldn't name the copy you had for its narrator", "folder", ref, "err", err)
		return
	}
	w.Requests.DB.Exec(ctx, "UPDATE library_items SET ref = ? WHERE source = 'disk' AND ref = ?", to, ref)
	w.Requests.DB.Exec(ctx, "UPDATE books SET favorite_ref = ? WHERE favorite_ref = ?", to, ref)
	if f := onlyAudio(filepath.Join(media, to)); f != "" {
		if _, err := SyncAlbum(filepath.Join(media, to, f)); err != nil {
			w.Log.Warn("couldn't set the album tag", "file", filepath.Join(to, f), "err", err)
		}
	}
	w.Log.Info("named the copy you had for its narrator", "from", ref, "to", to)
}

var reOtherVersion = regexp.MustCompile(` \(other version, [^)]*\)$`)

// onlyAudio is the one audio file in dir, or "" when there are none or several.
func onlyAudio(dir string) string {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	found := ""
	for _, e := range ents {
		if !e.IsDir() && files.IsAudio(e.Name()) {
			if found != "" {
				return ""
			}
			found = e.Name()
		}
	}
	return found
}
