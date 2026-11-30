// Package library keeps track of what is already in the audiobook library:
// book folders on disk and items in Audiobookshelf. Every copy is resolved to
// a book, so duplicates, empty leftovers and split books can be reported, and
// search can say "In library".
package library

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/store"
	"github.com/jbuxxy/llibro/internal/work"
)

// Folder is one book folder found on disk.
type Folder struct {
	Rel         string // path relative to the library root
	Title       string
	Author      string
	ASIN, ISBN  string
	AudioFiles  int
	AudioBytes  int64
	Formats     []string
	DurationSec int
	Narrator    string
	Stray       []string
	Record      books.Record
	largest     string // absolute path of the biggest audio file (fingerprint)
	largestSize int64
	largestMod  time.Time
}

type Scanner struct {
	DB    *store.DB
	Books *books.Store
	Root  string
	Log   *slog.Logger
}

type ScanResult struct {
	Folders int `json:"folders"`
	Removed int `json:"removed"`
	Books   int `json:"books"`
	Ms      int `json:"ms"`
}

// Scan walks the library, records every book folder and drops records of
// folders that no longer exist.
func (s *Scanner) Scan(ctx context.Context) (ScanResult, error) {
	start := time.Now()
	stamp := start.UTC().Format(time.RFC3339Nano)
	folders, err := Walk(s.Root)
	if err != nil {
		return ScanResult{}, err
	}
	// Ebooks (epub, pdf, mobi…) don't belong in an audiobook library: they
	// are deleted as they're found. A folder that's only ebooks stays for
	// Cleanup (it may be a book whose audio went missing).
	for i := range folders {
		f := &folders[i]
		if len(f.Stray) == 0 || f.AudioFiles == 0 {
			continue
		}
		var kept []string
		for _, rel := range f.Stray {
			p := filepath.Join(s.Root, filepath.FromSlash(f.Rel), filepath.FromSlash(rel))
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				s.Log.Warn("couldn't delete an ebook", "file", filepath.Join(f.Rel, rel), "err", err)
				kept = append(kept, rel)
				continue
			}
			s.Log.Info("deleted an ebook", "file", filepath.Join(f.Rel, rel))
		}
		f.Stray = kept
	}
	prints, err := s.knownFingerprints(ctx)
	if err != nil {
		return ScanResult{}, err
	}
	seenBooks := map[int64]bool{}
	for i := range folders {
		if err := ctx.Err(); err != nil {
			return ScanResult{}, err
		}
		f := &folders[i]
		fp, fpStamp := s.fingerprint(f, prints[f.Rel])
		var bookID *int64
		if id, err := s.Books.Resolve(ctx, f.Record); err == nil {
			bookID = &id
			seenBooks[id] = true
		} else {
			s.Log.Warn("library: can't identify folder", "folder", f.Rel, "err", err)
		}
		_, err := s.DB.Exec(ctx, `INSERT INTO library_items
			(source, ref, book_id, title, author, asin, isbn, audio_files, audio_bytes, audio_formats, duration_sec, fingerprint, fingerprint_stamp, stray_files, narrator, scanned_at)
			VALUES ('disk', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (source, ref) DO UPDATE SET
				book_id = excluded.book_id, title = excluded.title, author = excluded.author,
				asin = excluded.asin, isbn = excluded.isbn, audio_files = excluded.audio_files,
				audio_bytes = excluded.audio_bytes, audio_formats = excluded.audio_formats,
				duration_sec = excluded.duration_sec, fingerprint = excluded.fingerprint,
				fingerprint_stamp = excluded.fingerprint_stamp, stray_files = excluded.stray_files, narrator = excluded.narrator,
				scanned_at = excluded.scanned_at`,
			f.Rel, bookID, f.Title, f.Author, f.ASIN, f.ISBN, f.AudioFiles, f.AudioBytes,
			strings.Join(f.Formats, ","), f.DurationSec, fp, fpStamp, strings.Join(f.Stray, "\x1f"), f.Narrator, stamp)
		if err != nil {
			return ScanResult{}, err
		}
	}
	res, err := s.DB.Exec(ctx, "DELETE FROM library_items WHERE source = 'disk' AND scanned_at <> ?", stamp)
	if err != nil {
		return ScanResult{}, err
	}
	removed, _ := res.RowsAffected()
	out := ScanResult{Folders: len(folders), Removed: int(removed), Books: len(seenBooks), Ms: int(time.Since(start).Milliseconds())}
	s.Log.Info("library scanned", "folders", out.Folders, "books", out.Books, "removed", out.Removed, "ms", out.Ms)
	return out, nil
}

type knownPrint struct{ fp, stamp string }

func (s *Scanner) knownFingerprints(ctx context.Context) (map[string]knownPrint, error) {
	rows, err := s.DB.Query(ctx, "SELECT ref, fingerprint, fingerprint_stamp FROM library_items WHERE source = 'disk'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]knownPrint{}
	for rows.Next() {
		var ref string
		var k knownPrint
		if err := rows.Scan(&ref, &k.fp, &k.stamp); err != nil {
			return nil, err
		}
		out[ref] = k
	}
	return out, rows.Err()
}

// fingerprint hashes the size plus the first and last MiB of the largest
// audio file: enough to spot byte-identical copies without reading whole
// books over the network. Reused while the file's size and mtime are unchanged.
func (s *Scanner) fingerprint(f *Folder, known knownPrint) (fp, stamp string) {
	if f.largest == "" {
		return "", ""
	}
	stamp = fmt.Sprintf("%d:%d", f.largestSize, f.largestMod.Unix())
	if known.stamp == stamp && known.fp != "" {
		return known.fp, stamp
	}
	fp, err := hashEnds(f.largest, f.largestSize)
	if err != nil {
		s.Log.Warn("library: fingerprint failed", "file", f.largest, "err", err)
		return "", ""
	}
	return fp, stamp
}

func hashEnds(path string, size int64) (string, error) {
	const chunk = 1 << 20
	fh, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	h := sha256.New()
	fmt.Fprintf(h, "%d\n", size)
	if _, err := io.CopyN(h, fh, min(chunk, size)); err != nil {
		return "", err
	}
	if size > chunk {
		if _, err := fh.Seek(max(chunk, size-chunk), io.SeekStart); err != nil {
			return "", err
		}
		if _, err := io.Copy(h, fh); err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:24], nil
}

// Walk finds book folders under root. A folder is a book folder when it holds
// audio or a metadata.json directly, or is a leaf (an empty leftover). Disc
// subfolders (CD1, Disc 2, …) count toward their parent book.
func Walk(root string) ([]Folder, error) {
	var out []Folder
	var visit func(dir string, depth int) error
	visit = func(dir string, depth int) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		hasAudio, hasMeta, hasSubdirs := false, false, false
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			switch {
			case e.IsDir():
				hasSubdirs = true
			case files.IsAudio(name):
				hasAudio = true
			case name == "metadata.json":
				hasMeta = true
			}
		}
		isBook := depth >= 2 && (hasAudio || hasMeta || !hasSubdirs || allDiscs(entries))
		if isBook {
			f, err := readFolder(root, dir)
			if err != nil {
				return err
			}
			out = append(out, f)
			return nil
		}
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				if err := visit(filepath.Join(dir, e.Name()), depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if _, err := os.Stat(root); err != nil {
		return nil, fmt.Errorf("library folder: %w", err)
	}
	return out, visit(root, 0)
}

var discNames = []string{"cd", "disc", "disk", "part"}

// allDiscs reports whether every subfolder looks like a disc folder.
func allDiscs(entries []fs.DirEntry) bool {
	n := 0
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		n++
		name := strings.ToLower(strings.TrimSpace(e.Name()))
		if !slices.ContainsFunc(discNames, func(p string) bool { return strings.HasPrefix(name, p) }) {
			return false
		}
	}
	return n > 0
}

func readFolder(root, dir string) (Folder, error) {
	rel, _ := filepath.Rel(root, dir)
	f := Folder{Rel: filepath.ToSlash(rel)}
	formats := map[string]bool{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := strings.ToLower(filepath.Ext(p))
		switch {
		case files.IsAudio(p):
			info, err := d.Info()
			if err != nil {
				return err
			}
			f.AudioFiles++
			f.AudioBytes += info.Size()
			formats[strings.TrimPrefix(ext, ".")] = true
			if info.Size() > f.largestSize {
				f.largest, f.largestSize, f.largestMod = p, info.Size(), info.ModTime()
			}
		case files.IsStray(p):
			r, _ := filepath.Rel(dir, p)
			f.Stray = append(f.Stray, filepath.ToSlash(r))
		}
		return nil
	})
	if err != nil {
		return f, err
	}
	for k := range formats {
		f.Formats = append(f.Formats, k)
	}
	slices.Sort(f.Formats)

	// Folder names: <Author>/<Title> [<ASIN|ISBN>], or <Author>/<Series>/<Title>.
	parts := strings.Split(f.Rel, "/")
	name := parts[len(parts)-1]
	title, idTok := splitIDToken(name)
	folderASIN, folderISBN := books.IDFromToken(idTok)
	item := work.Item{Title: title}
	if len(parts) >= 2 {
		item.Authors = []string{parts[0]}
	}

	meta, _, err := files.ReadSidecar(dir)
	if err == nil {
		if strings.TrimSpace(meta.Title) != "" {
			item = work.Item{Title: meta.Title, Subtitle: meta.Subtitle, Authors: meta.Authors, Abridged: meta.Abridged}
			if len(item.Authors) == 0 && len(parts) >= 2 {
				item.Authors = []string{parts[0]}
			}
			for _, s := range meta.Series {
				item.Series = append(item.Series, work.ParseSeries(s))
			}
			if len(meta.Narrators) > 0 {
				f.Narrator = strings.TrimSpace(meta.Narrators[0])
			}
			if n := len(meta.Chapters); n > 0 {
				f.DurationSec = int(math.Round(meta.Chapters[n-1].End))
			}
		}
	}
	// A sidecar can disagree with the folder it sits in (RMAB left Dungeon
	// Crawler Carl book 2's metadata in a folder named for book 1's ASIN). The
	// metadata describes what was written there, so it wins, and the folder's
	// id is NOT added alongside it: that would wrongly link the two books.
	f.ASIN, f.ISBN = firstNonEmpty(meta.ASIN, folderASIN), firstNonEmpty(meta.ISBN, folderISBN)
	f.Title = item.Title
	if len(item.Authors) > 0 {
		f.Author = item.Authors[0]
	}
	f.Record = books.Record{Item: item, ASIN: f.ASIN, ISBN: f.ISBN, DurationSec: f.DurationSec}
	return f, nil
}

// splitIDToken splits "Close to Death B0C43NPGKD" into title and id token.
func splitIDToken(name string) (title, tok string) {
	i := strings.LastIndexByte(name, ' ')
	if i < 0 {
		return name, ""
	}
	last := strings.Trim(name[i+1:], "[](){}")
	if a, isbn := books.IDFromToken(last); a != "" || isbn != "" {
		return strings.TrimSpace(name[:i]), last
	}
	return name, ""
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// ErrNoRoot is returned when the library folder isn't configured.
var ErrNoRoot = errors.New("library folder not set")
