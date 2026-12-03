package cleanup

// Rename: bring library folders and file names into Llibro's layout, the
// way *arr apps' "Preview Rename" does:
//
//	Author/Series/Book N - Title/Title.m4b   (or Author/Title/Title.m4b)
//
// A book with several copies has each named for its narrator: " (Narrator)"
// after the folder name, and the same in its album tag, so Plex keeps them
// apart (see process/version.go); a copy kept aside as the wrong version
// keeps its "(other version, …)" note while Llibro is still asking about it.
// Once it's kept, it's a copy like any other. Only folders move (same share, so
// it's a rename, not a copy), and a book's single audio file is renamed
// after the title; multi-file books keep their file names.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/library"
	"github.com/jbuxxy/llibro/internal/process"
	"github.com/jbuxxy/llibro/internal/work"
)

// copyRow is one library copy, with its book.
type copyRow struct {
	ref, title, author, series, seq, narrator, asin string
	itemTitle                                       string // the copy's own title (its edition shows there)
	bookID                                          int64
	audioFiles                                      int
	favorite                                        bool // the starred copy
}

// Rename is one folder (and maybe its audio file) to rename.
type Rename struct {
	Folder    string `json:"folder"`             // now, relative to the library
	NewFolder string `json:"newFolder"`          // after
	File      string `json:"file,omitempty"`     // the single audio file, now
	NewFile   string `json:"newFile,omitempty"`  // after ("" = unchanged)
	Album     string `json:"album,omitempty"`    // its album tag, now
	NewAlbum  string `json:"newAlbum,omitempty"` // after ("" = unchanged)
	Title     string `json:"title"`              // the book
	Blocked   string `json:"blocked,omitempty"`  // why it can't be renamed now
}

var reOtherVersion = regexp.MustCompile(` \(other version, [^)]*\)$`)

// PreviewRename lists the library folders whose path or file name differ
// from Llibro's layout.
func (s *Service) PreviewRename(ctx context.Context) ([]Rename, error) {
	media := s.MediaDir()
	rows, err := s.DB.Query(ctx, `SELECT li.ref, li.book_id, b.title, b.author, b.series, b.series_seq, li.audio_files, li.title,
		COALESCE(NULLIF(b.asin, ''), NULLIF(li.edition_asin, ''), li.asin, ''),
		CASE WHEN li.edition_narrator <> '' AND li.edition_match IN ('verified', 'mislabelled') THEN li.edition_narrator ELSE li.narrator END,
		CASE WHEN b.favorite_ref = li.ref THEN 1 ELSE 0 END
		FROM library_items li JOIN books b ON b.id = li.book_id
		WHERE li.source = 'disk' AND li.audio_files > 0
		ORDER BY li.book_id, li.id`)
	if err != nil {
		return nil, err
	}
	var all []copyRow
	for rows.Next() {
		var c copyRow
		var fav int
		if err := rows.Scan(&c.ref, &c.bookID, &c.title, &c.author, &c.series, &c.seq, &c.audioFiles, &c.itemTitle, &c.asin, &c.narrator, &fav); err != nil {
			rows.Close()
			return nil, err
		}
		c.favorite = fav == 1
		all = append(all, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	byBook := map[int64][]copyRow{}
	var order []int64
	for _, c := range all {
		if _, ok := byBook[c.bookID]; !ok {
			order = append(order, c.bookID)
		}
		byBook[c.bookID] = append(byBook[c.bookID], c)
	}

	// Titles and series from Audible where the book has an ASIN: the
	// library database may only have what a folder name said.
	products := s.renameProducts(ctx, byBook)

	var out []Rename
	taken := map[string]bool{} // targets already given out in this preview
	for _, id := range order {
		cs := byBook[id]
		c0 := cs[0]
		m := process.Meta{Title: c0.title, Authors: []string{process.ExistingAuthor(media, c0.author)}}
		if c0.series != "" {
			m.Series = []work.Series{{Name: c0.series, Sequence: c0.seq}}
		}
		if p, ok := products[id]; ok && p.Title != "" {
			m.Title, m.Series = p.Title, nil
			for _, sr := range p.Series {
				m.Series = append(m.Series, work.Series{Name: sr.Name, Sequence: sr.Sequence})
			}
			// Listed in several series (two reading orders): one it's filed
			// under already is as right as the other, so it stays put
			if c0.series != "" {
				m.Series = process.PreferSeries(m.Series, func(name string) bool { return work.Normalize(name) == work.Normalize(c0.series) })
			}
		}
		title := m.Title
		base := process.FolderFor(m)
		// One copy takes the plain name. Several: each is named for its
		// narrator (or "Version N" where that's unknown or shared). A copy
		// kept aside as the wrong version keeps its note instead, until the
		// question about it is answered.
		aside := map[int]string{}
		var kept []int
		for i, c := range cs {
			if note := reOtherVersion.FindString(c.ref); note != "" && library.HasOpenDecision(ctx, s.DB, c.ref) {
				aside[i] = note
			} else {
				kept = append(kept, i)
			}
		}
		labels := map[int]string{}
		if len(kept) > 1 {
			narrators := make([]string, len(kept))
			for k, i := range kept {
				narrators[k] = process.CopyLabel(cs[i].itemTitle, cs[i].ref, cs[i].narrator)
			}
			for k, l := range process.VersionLabels(narrators) {
				labels[kept[k]] = l
			}
		}
		for i, c := range cs {
			target := base
			if note := aside[i]; note != "" {
				target += note
			} else if l := labels[i]; l != "" {
				target = process.Labelled(base, l)
			}
			r := Rename{Folder: c.ref, NewFolder: target, Title: title}
			if c.audioFiles == 1 {
				if f := singleAudio(filepath.Join(media, c.ref)); f != "" {
					want := strings.TrimSuffix(process.FileName(m), ".m4b") + strings.ToLower(filepath.Ext(f))
					r.File = f
					if f != want {
						r.NewFile = want
					}
					// The album tag follows the folder (copies of one book
					// tagged alike are one book in Plex). Read only where it
					// may differ from the title: a book with several copies,
					// or a folder with a label.
					if len(cs) > 1 || strings.HasSuffix(c.ref, ")") {
						if have, want, ok := process.WantAlbum(filepath.Join(media, c.ref, f), target); ok && have != want {
							r.Album, r.NewAlbum = have, want
						}
					}
				}
			}
			if r.NewFolder == r.Folder && r.NewFile == "" && r.NewAlbum == "" {
				continue
			}
			switch {
			case taken[target]:
				r.Blocked = "Another copy is being renamed to the same folder"
			case target != c.ref && exists(filepath.Join(media, target)) && !sameDir(filepath.Join(media, target), filepath.Join(media, c.ref)):
				r.Blocked = "A folder with that name already exists"
			}
			taken[target] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// ApplyRename renames the given folders (by their current path), as the
// preview describes. It returns how many were renamed; each tells
// progress, if given, as it's done (err nil) or fails.
func (s *Service) ApplyRename(ctx context.Context, folders []string, progress func(r Rename, err error)) (int, error) {
	if st := s.Status(ctx); st.Busy {
		return 0, ErrBusy
	}
	var n int
	if err := s.DB.QueryRow(ctx, "SELECT count(*) FROM requests WHERE status IN ('downloaded', 'processing')").Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, errors.New("a book is being added to the library right now; try again in a minute")
	}
	plan, err := s.PreviewRename(ctx)
	if err != nil {
		return 0, err
	}
	media := s.MediaDir()
	done := 0
	var errs []string
	for _, r := range plan {
		if !slices.Contains(folders, r.Folder) || r.Blocked != "" {
			continue
		}
		err := renameOne(media, r)
		// A starred copy stays starred under its new name.
		if err == nil && r.NewFolder != r.Folder {
			s.DB.Exec(ctx, "UPDATE books SET favorite_ref = ? WHERE favorite_ref = ?", r.NewFolder, r.Folder)
		}
		if err == nil && r.NewAlbum != "" {
			file := r.NewFile
			if file == "" {
				file = r.File
			}
			if _, aerr := process.SyncAlbum(filepath.Join(media, r.NewFolder, file)); aerr != nil {
				err = fmt.Errorf("renamed, but the album tag couldn't be set: %w", aerr)
			}
		}
		if progress != nil {
			progress(r, err)
		}
		if err != nil {
			errs = append(errs, r.Title+": "+err.Error())
			continue
		}
		done++
		s.Log.Info("renamed", "from", r.Folder, "to", r.NewFolder, "file", r.NewFile, "album", r.NewAlbum)
	}
	if done > 0 && s.OnChanged != nil {
		s.OnChanged(context.WithoutCancel(ctx))
	}
	if len(errs) > 0 {
		return done, errors.New(strings.Join(errs, "; "))
	}
	return done, nil
}

func renameOne(media string, r Rename) error {
	from := filepath.Join(media, r.Folder)
	to := filepath.Join(media, r.NewFolder)
	if r.NewFolder != r.Folder {
		if exists(to) && !sameDir(to, from) {
			return fmt.Errorf("%s already exists", r.NewFolder)
		}
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := renameDir(from, to); err != nil {
			return err
		}
		removeEmptyParents(filepath.Dir(from), media)
	}
	if r.NewFile != "" {
		src, dst := filepath.Join(to, r.File), filepath.Join(to, r.NewFile)
		if exists(dst) && !strings.EqualFold(r.File, r.NewFile) {
			return fmt.Errorf("%s already exists", r.NewFile)
		}
		if err := os.Rename(src, dst); err != nil {
			return err
		}
	}
	return nil
}

// renameDir renames a folder; a change of letter case alone goes through a
// temporary name, since SMB shares are case-insensitive.
func renameDir(from, to string) error {
	if strings.EqualFold(from, to) && from != to {
		tmp := from + ".llibro-rename"
		if err := os.Rename(from, tmp); err != nil {
			return err
		}
		from = tmp
	}
	return os.Rename(from, to)
}

// removeEmptyParents removes dir and its parents while they're empty, up to
// (not including) the library folder itself.
func removeEmptyParents(dir, media string) {
	for dir != media && strings.HasPrefix(dir, media+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

func singleAudio(dir string) string {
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

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// sameDir: two paths are the same folder (a change of letter case only).
func sameDir(a, b string) bool {
	sa, err1 := os.Stat(a)
	sb, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(sa, sb)
}

func lastWord(s string) string {
	f := strings.Fields(work.Normalize(s))
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

// renameProducts looks up each book's Audible product, eight at a time.
func (s *Service) renameProducts(ctx context.Context, byBook map[int64][]copyRow) map[int64]audible.Product {
	out := map[int64]audible.Product{}
	if s.Product == nil {
		return out
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for id, cs := range byBook {
		asin := cs[0].asin
		if asin == "" {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if p, err := s.Product(ctx, asin); err == nil {
				mu.Lock()
				out[id] = p
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// reVersionSuffix is the " (Narrator)" or " (Version 2)" an extra version's
// folder gets, beside the plain-named copy.
var reVersionSuffix = regexp.MustCompile(`^(.+) \(([^()]+)\)$`)

// dropVersionName runs after copies of a book are deleted (gone: their
// folders). Once one copy is left, it no longer needs its version's name:
// "Book 1 - Holes (Kerry Beyer)" becomes "Book 1 - Holes", as Preview
// Rename would have it, and its album tag goes back to the title. Only a
// suffix naming that copy's own narrator (or "Version N") is dropped, never
// one that's part of the title ("(Full-Cast Edition)"); a folder already
// there by the plain name stops it.
func (s *Service) dropVersionName(ctx context.Context, bookID int64, gone ...string) {
	if bookID == 0 {
		return
	}
	rows, err := s.DB.Query(ctx, `SELECT ref, title, CASE WHEN edition_narrator <> '' AND edition_match IN ('verified', 'mislabelled') THEN edition_narrator ELSE narrator END
		FROM library_items WHERE source = 'disk' AND book_id = ? AND audio_files > 0`, bookID)
	if err != nil {
		return
	}
	type left struct{ ref, title, narrator string }
	var rest []left
	for rows.Next() {
		var l left
		if rows.Scan(&l.ref, &l.title, &l.narrator) == nil && !slices.Contains(gone, l.ref) {
			rest = append(rest, l)
		}
	}
	rows.Close()
	if len(rest) != 1 {
		return
	}
	c := rest[0]
	dir, leaf := filepath.Split(c.ref)
	m := reVersionSuffix.FindStringSubmatch(leaf)
	if m == nil || reOtherVersion.MatchString(leaf) {
		return
	}
	if !process.IsVersionLabel(m[2], process.CopyLabel(c.title, c.ref, c.narrator)) {
		return
	}
	media := s.MediaDir()
	target := filepath.Join(dir, m[1])
	if exists(filepath.Join(media, target)) {
		return
	}
	if err := renameDir(filepath.Join(media, c.ref), filepath.Join(media, target)); err != nil {
		s.Log.Warn("dropping a version's name", "folder", c.ref, "err", err)
		return
	}
	s.DB.Exec(ctx, "UPDATE library_items SET ref = ? WHERE source = 'disk' AND ref = ?", target, c.ref)
	s.DB.Exec(ctx, "UPDATE books SET favorite_ref = ? WHERE favorite_ref = ?", target, c.ref)
	if f := singleAudio(filepath.Join(media, target)); f != "" {
		if _, err := process.SyncAlbum(filepath.Join(media, target, f)); err != nil {
			s.Log.Warn("couldn't set the last copy's album tag", "folder", target, "err", err)
		}
	}
	s.Log.Info("renamed the last copy left", "from", c.ref, "to", target)
}
