package process

// Versions: once a book has more than one copy in the library, every copy
// lives in a folder named for its narrator
//
//	Book 1 - The Fellowship of the Ring (Rob Inglis)
//	Book 1 - The Fellowship of the Ring (Andy Serkis)
//
// and each file's album tag says the same. Plex groups an artist-type
// library into books by album and author, so copies tagged alike would be
// joined into one book with both files as its parts. A book with one copy
// keeps the plain name and the title as its album.

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jbuxxy/llibro/internal/work"
)

var reTrailingLabel = regexp.MustCompile(` \(([^()]+)\)$`)

// FolderLabel is the version label a copy's folder ends with ("Andy
// Serkis", "Version 2", "other version, 12h 3m"), or "" when it has none
// or the parenthesis is part of the title ("(Full-Cast Edition)").
func FolderLabel(title, folder string) string {
	m := reTrailingLabel.FindStringSubmatch(filepath.Base(folder))
	if m == nil || strings.Contains(strings.ToLower(title), strings.ToLower(m[1])) || sameEdition(title, m[1]) {
		return ""
	}
	return m[1]
}

// SplitLabel splits a copy's folder into the book's plain folder and the
// label naming this copy (narrator is the copy's own narrator): only a
// label that names the narrator, or "Version N", is split off, never one
// that's part of the title.
func SplitLabel(folder, narrator string) (base, label string) {
	m := reTrailingLabel.FindStringSubmatch(folder)
	if m == nil || !IsVersionLabel(m[1], narrator) {
		return folder, ""
	}
	return strings.TrimSuffix(folder, m[0]), m[1]
}

// CopyLabel is what names one copy of a book among its versions: its
// edition ("Full Cast"), else its narrator.
func CopyLabel(title, folder, narrator string) string {
	if e := work.EditionLabel(work.CopyEdition(title, folder)); e != "" {
		return e
	}
	return narrator
}

// sameEdition: label names an edition, and title is that edition already
// ("… (Full-Cast Edition)" needs no "(Full Cast)" after it).
func sameEdition(title, label string) bool {
	e := work.Edition(work.Item{Title: label})
	return e != "" && work.EditionLabel(e) == label && work.Edition(work.Item{Title: title}) == e
}

// IsVersionLabel reports whether label names this copy (its narrator in
// full or by surname, or its edition: see CopyLabel) or is a "Version N".
func IsVersionLabel(label, narrator string) bool {
	l := work.Normalize(label)
	if strings.HasPrefix(l, "version ") {
		return true
	}
	n := work.Normalize(narrator)
	return n != "" && (l == n || lastWordOf(l) == lastWordOf(n))
}

// VersionLabels names each copy of a book that has several, from what tells
// it apart (CopyLabel: its edition or narrator), or "Version N" where that
// isn't known or two copies share it.
func VersionLabels(narrators []string) []string {
	isEdition := func(s string) bool { return s != "" && work.EditionLabel(work.Edition(work.Item{Title: s})) == s }
	out := make([]string, len(narrators))
	for i, n := range narrators {
		out[i] = n
		for j, o := range narrators {
			same := work.Normalize(o) == work.Normalize(n) || (!isEdition(o) && !isEdition(n) && lastWordOf(o) == lastWordOf(n))
			if n == "" || (j != i && same) {
				out[i] = "Version " + strconv.Itoa(i+1)
				break
			}
		}
	}
	return out
}

// Labelled is folder with label added (made safe for a path).
func Labelled(folder, label string) string {
	return folder + " (" + safe(label) + ")"
}

// AlbumWith is the Meta.Album for a copy labelled label: the title and the
// label, or "" (the title) when there's no label or the title already
// names it ("… (Narrated by Stephen Fry)").
func AlbumWith(title, label string) string {
	if label == "" || strings.Contains(strings.ToLower(title), strings.ToLower(label)) || sameEdition(title, label) {
		return ""
	}
	return title + " (" + label + ")"
}

// MP4Tags reads an .m4b/.m4a's title and album tags.
func MP4Tags(file string) (title, album string, err error) {
	moov, err := readMoov(file)
	if err != nil {
		return "", "", err
	}
	_, items, err := ilstItems(moov)
	if err != nil {
		return "", "", err
	}
	for _, it := range items {
		switch it.typ {
		case "\xa9nam":
			title = itemText(it)
		case "\xa9alb":
			album = itemText(it)
		}
	}
	return title, album, nil
}

// WantAlbum is the album tag file should have in folder (its title, plus
// the folder's version label) and the one it has. ok is false for files
// whose tags Llibro doesn't edit (MP3s, or no title tag).
func WantAlbum(file, folder string) (have, want string, ok bool) {
	if ext := strings.ToLower(filepath.Ext(file)); ext != ".m4b" && ext != ".m4a" {
		return "", "", false
	}
	title, album, err := MP4Tags(file)
	if err != nil || title == "" {
		return "", "", false
	}
	want = AlbumWith(title, FolderLabel(title, folder))
	if want == "" {
		want = title
	}
	return album, want, true
}

// SyncAlbum sets file's album tag to what its folder says (see WantAlbum),
// rewriting only the tags. Reports whether it changed anything.
func SyncAlbum(file string) (bool, error) {
	have, want, ok := WantAlbum(file, filepath.Dir(file))
	if !ok || have == want {
		return false, nil
	}
	tmp := filepath.Join(filepath.Dir(file), ".llibro-"+filepath.Base(file)+".part")
	err := rewriteMP4(file, tmp, func(moov *box) error { return setAlbum(moov, want) })
	if err == nil {
		err = syncFile(tmp)
	}
	if err == nil {
		err = os.Rename(tmp, file)
	}
	if err != nil {
		os.Remove(tmp)
		return false, err
	}
	return true, nil
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// readMoov reads and parses a file's moov box.
func readMoov(file string) (*box, error) {
	in, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return nil, err
	}
	tops, err := topBoxes(in, st.Size())
	if err != nil {
		return nil, err
	}
	for _, b := range tops {
		if b.typ == "moov" {
			if b.size > 256<<20 {
				return nil, errNoRetag
			}
			raw := make([]byte, b.size-b.hdr)
			if _, err := in.ReadAt(raw, b.start+b.hdr); err != nil {
				return nil, err
			}
			moov := &box{typ: "moov"}
			if moov.children, err = parseBoxes(raw); err != nil {
				return nil, errNoRetag
			}
			return moov, nil
		}
	}
	return nil, errNoRetag
}

// ilstItems finds moov/udta/meta and its tag items.
func ilstItems(moov *box) (meta *box, items []*box, err error) {
	for _, m := range moov.find("udta", "meta") {
		if len(m.data) < 4 {
			continue
		}
		kids, err := parseBoxes(m.data[4:])
		if err != nil {
			continue
		}
		for _, k := range kids {
			if k.typ == "ilst" {
				items, err := parseBoxes(k.data)
				if err != nil {
					return nil, nil, errNoRetag
				}
				return m, items, nil
			}
		}
	}
	return nil, nil, errNoRetag
}

// itemText is a text tag item's value.
func itemText(it *box) string {
	for _, d := range mustParse(it.data) {
		if d.typ == "data" && len(d.data) >= 8 {
			return string(d.data[8:])
		}
	}
	return ""
}

func mustParse(b []byte) []*box {
	bs, _ := parseBoxes(b)
	return bs
}

// setAlbum replaces (or adds) the album item in moov's tags, leaving the
// rest as they are.
func setAlbum(moov *box, album string) error {
	meta, items, err := ilstItems(moov)
	if err != nil {
		return err
	}
	data := make([]byte, 8, 8+len(album))
	data[3] = dataUTF8
	data = append(data, album...)
	item := &box{typ: "\xa9alb", data: encode(&box{typ: "data", data: data})}
	done := false
	for i, it := range items {
		if it.typ == "\xa9alb" {
			items[i], done = item, true
		}
	}
	if !done {
		items = append(items, item)
	}
	var ilst bytes.Buffer
	for _, it := range items {
		ilst.Write(encode(it))
	}
	kids, _ := parseBoxes(meta.data[4:])
	var body bytes.Buffer
	body.Write(meta.data[:4])
	for _, k := range kids {
		if k.typ == "ilst" {
			k = &box{typ: "ilst", data: ilst.Bytes()}
		}
		body.Write(encode(k))
	}
	meta.data = body.Bytes()
	return nil
}
