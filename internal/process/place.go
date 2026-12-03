package process

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/jbuxxy/llibro/internal/files"
	"github.com/jbuxxy/llibro/internal/work"
)

// FolderFor is where a book lives in the library, named after the book (not
// an edition):  Author/Series/Book N - Title  or  Author/Title.
func FolderFor(m Meta) string {
	author := "Unknown Author"
	if len(m.Authors) > 0 {
		author = m.Authors[0]
	}
	if s, ok := work.MainSeries(m.Title, m.Series); ok {
		title := work.ShortTitle(m.Title, s.Name)
		name := title
		if seq := work.NormSeq(s.Sequence); seq != "" {
			name = "Book " + seq + " - " + title
		}
		return filepath.Join(safe(author), safe(s.Name), safe(name))
	}
	return filepath.Join(safe(author), safe(work.ShortTitle(m.Title, "")))
}

// PreferSeries puts first the series that keep says to (stable otherwise),
// so the folder goes by it when a book is listed in several: two reading
// orders of Narnia, say, which Audible lists in no fixed order. FolderFor
// takes the first numbered one.
func PreferSeries(series []work.Series, keep func(name string) bool) []work.Series {
	out := make([]work.Series, 0, len(series))
	for _, s := range series {
		if keep(s.Name) {
			out = append(out, s)
		}
	}
	for _, s := range series {
		if !keep(s.Name) {
			out = append(out, s)
		}
	}
	return out
}

// FileName is the .m4b's name inside its folder.
func FileName(m Meta) string {
	s, _ := work.MainSeries(m.Title, m.Series)
	return safe(work.ShortTitle(m.Title, s.Name)) + ".m4b"
}

// safe makes one path component (see files.SafeName), at most 120 bytes.
func safe(s string) string { return files.SafeName(s, 120) }

// SidecarFor is the metadata.json written next to a book (Audiobookshelf
// reads it before guessing from tags or folder names).
func SidecarFor(m Meta, chapters []Chapter) files.Sidecar {
	sc := files.Sidecar{
		Title: m.Title, Subtitle: m.Subtitle, Authors: nonNil(m.Authors), Narrators: nonNil(m.Narrators),
		Genres: nonNil(m.Genres), Publisher: m.Publisher, Description: m.Description,
		ISBN: m.ISBN, ASIN: m.ASIN, Language: m.Language, Abridged: m.Abridged, Series: []string{},
		Chapters: SidecarChapters(chapters),
	}
	if len(m.ReleaseDate) >= 4 {
		sc.PublishedYear, sc.PublishedDate = m.ReleaseDate[:4], m.ReleaseDate
	}
	for _, s := range m.Series {
		if s.Sequence != "" {
			sc.Series = append(sc.Series, s.Name+" #"+s.Sequence)
		} else {
			sc.Series = append(sc.Series, s.Name)
		}
	}
	return sc
}

func SidecarChapters(chapters []Chapter) []files.SidecarChapter {
	out := []files.SidecarChapter{}
	for i, c := range chapters {
		out = append(out, files.SidecarChapter{ID: i, Start: files.Round3(c.Start), End: files.Round3(c.End), Title: c.Title})
	}
	return out
}

// MetaFromSidecar reads tags back from a metadata.json.
func MetaFromSidecar(sc files.Sidecar) Meta {
	m := Meta{Title: sc.Title, Subtitle: sc.Subtitle, Authors: sc.Authors, Narrators: sc.Narrators, Genres: sc.Genres,
		Description: sc.Description, Publisher: sc.Publisher, Language: sc.Language, Abridged: sc.Abridged,
		ASIN: sc.ASIN, ISBN: sc.ISBN, ReleaseDate: sc.PublishedDate}
	if m.ReleaseDate == "" {
		m.ReleaseDate = sc.PublishedYear
	}
	for _, s := range sc.Series {
		m.Series = append(m.Series, work.ParseSeries(s))
	}
	return m
}

func sidecar(m Meta, chapters []Chapter) []byte {
	b, _ := json.MarshalIndent(SidecarFor(m, chapters), "", "  ")
	return b
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// ErrOccupied means the destination already holds audio for something.
var ErrOccupied = errors.New("the library folder for this book already has audio in it")

// Place moves a verified file and its sidecars into the library folder dest.
// Each file goes to a hidden temporary name inside dest first and is then
// renamed into place, so a half-copied file never appears in the library.
// Existing audio in dest is never overwritten.
func Place(built, coverFile string, m Meta, chapters []Chapter, dest, name string) (string, error) {
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return "", err
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		if files.IsAudio(e.Name()) {
			return "", ErrOccupied
		}
	}
	if name == "" {
		name = FileName(m)
	}
	final := filepath.Join(dest, name)
	if err := copyInto(built, final); err != nil {
		return "", err
	}
	if coverFile != "" {
		ext := strings.ToLower(filepath.Ext(coverFile))
		if ext == ".jpeg" {
			ext = ".jpg"
		}
		copyInto(coverFile, filepath.Join(dest, "cover"+ext))
	}
	writeInto(filepath.Join(dest, "metadata.json"), sidecar(m, chapters))
	if m.Description != "" {
		writeInto(filepath.Join(dest, "desc.txt"), []byte(m.Description+"\n"))
	}
	return final, nil
}

func copyInto(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// A .part left behind is from a run that was cut off (Llibro restarted
	// mid-copy): books are added one at a time, so it's safe to start over.
	tmp := filepath.Join(filepath.Dir(dst), ".llibro-"+filepath.Base(dst)+".part")
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := plainCopy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return fmt.Errorf("copying into the library: %w", err)
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if src, err := os.Stat(src); err == nil {
		if got, err := os.Stat(tmp); err != nil || got.Size() != src.Size() {
			os.Remove(tmp)
			return errors.New("copy into the library came out the wrong size")
		}
	}
	return os.Rename(tmp, dst)
}

func writeInto(dst string, data []byte) error {
	tmp := filepath.Join(filepath.Dir(dst), ".llibro-"+filepath.Base(dst)+".part")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

// PlaceFile copies a verified file to dst (hidden temp name, then rename).
// It refuses to replace anything already at dst.
func PlaceFile(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s already exists", filepath.Base(dst))
	}
	return copyInto(src, dst)
}

// WriteFile writes a small file atomically (temp name, then rename).
func WriteFile(dst string, data []byte) error { return writeInto(dst, data) }

// ExistingAuthor returns the name of the library's author folder that is the
// same author as name, apart from spaces, dots and case; otherwise name.
func ExistingAuthor(mediaDir, name string) string {
	key := authorKey(name)
	if mediaDir == "" || key == "" {
		return name
	}
	if _, err := os.Stat(filepath.Join(mediaDir, safe(name))); err == nil {
		return name
	}
	entries, err := os.ReadDir(mediaDir)
	if err != nil {
		return name
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && authorKey(e.Name()) == key {
			return e.Name()
		}
	}
	return name
}

func authorKey(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
