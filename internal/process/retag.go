package process

// Retag: a book that is already one AAC .m4b with its own chapters only
// needs new tags and a cover. Rewriting it with ffmpeg remuxes every audio
// packet (half a minute for a 20-hour book); this copies the audio bytes
// as they are and writes a new metadata box, like a tag editor:
//
//	ftyp, moov (with a new udta/meta/ilst), then the rest of the file
//
// moov goes first (as +faststart does), and every chunk offset (stco/co64)
// is moved by however far its data moved. Chapters (a QuickTime chapter
// track, or Nero chpl in udta) are kept as they are.

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
)

// errNoRetag means the file isn't one the retagger handles; build it with
// ffmpeg instead.
var errNoRetag = errors.New("not a simple MP4 audiobook")

type box struct {
	typ      string
	start    int64 // in the source file (top-level boxes)
	size     int64 // header included
	hdr      int64 // header length (8 or 16)
	data     []byte
	children []*box
}

// Boxes whose payload is only child boxes: the ones on the way to the chunk
// offsets, plus udta (whose meta is replaced). Everything else, meta and
// ilst included, is kept or replaced whole.
var containerBoxes = map[string]bool{"moov": true, "trak": true, "mdia": true, "minf": true, "stbl": true,
	"udta": true, "edts": true, "dinf": true, "tref": true}

// RetagMP4 writes src to dst with m's tags and the cover image (JPEG or
// PNG, "" for none), copying the audio unchanged.
func RetagMP4(src, dst string, m Meta, cover string) error {
	return rewriteMP4(src, dst, func(moov *box) error {
		ilst, err := buildIlst(m, cover)
		if err != nil {
			return err
		}
		setTags(moov, ilst)
		return nil
	})
}

// rewriteMP4 writes src to dst with its moov changed by edit, copying the
// audio unchanged.
func rewriteMP4(src, dst string, edit func(moov *box) error) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	tops, err := topBoxes(in, st.Size())
	if err != nil {
		return err
	}
	var ftyp, moovTop *box
	for _, b := range tops {
		switch b.typ {
		case "ftyp":
			ftyp = b
		case "moov":
			if moovTop != nil {
				return errNoRetag
			}
			moovTop = b
		}
	}
	if ftyp == nil || moovTop == nil || moovTop.size > 256<<20 {
		return errNoRetag
	}
	raw := make([]byte, moovTop.size-moovTop.hdr)
	if _, err := in.ReadAt(raw, moovTop.start+moovTop.hdr); err != nil {
		return err
	}
	moov := &box{typ: "moov"}
	if moov.children, err = parseBoxes(raw); err != nil {
		return errNoRetag
	}
	// One audio track; a text track may carry the chapters. Video (a cover
	// stored as a track) or a second audio track: leave it to ffmpeg.
	sound := 0
	for _, t := range moov.find("trak") {
		switch handler(t) {
		case "soun":
			sound++
		case "text", "sbtl":
		default:
			return errNoRetag
		}
	}
	if sound != 1 {
		return errNoRetag
	}

	if err := edit(moov); err != nil {
		return err
	}

	// Layout: ftyp, moov, then every other top-level box in its order
	// (padding boxes dropped).
	var keep []*box
	for _, b := range tops {
		switch b.typ {
		case "ftyp", "moov", "free", "skip", "wide":
		default:
			keep = append(keep, b)
		}
	}
	moovBytes := encode(moov) // offsets are patched in place below; the size doesn't change
	pos := int64(len(ftypBytes(in, ftyp))) + int64(len(moovBytes))
	type move struct{ from, to, size int64 }
	var moves []move
	for _, b := range keep {
		moves = append(moves, move{b.start, pos, b.size})
		pos += b.size
	}
	shift := func(off int64) (int64, bool) {
		for _, mv := range moves {
			if off >= mv.from && off < mv.from+mv.size {
				return off - mv.from + mv.to, true
			}
		}
		return 0, false
	}
	for _, t := range moov.find("trak") {
		cos := append(t.find("mdia", "minf", "stbl", "stco"), t.find("mdia", "minf", "stbl", "co64")...)
		for _, co := range cos {
			if err := patchOffsets(co, shift); err != nil {
				return err
			}
		}
	}
	moovBytes = encode(moov)

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		out.Close()
		if !ok {
			os.Remove(dst)
		}
	}()
	if _, err := out.Write(ftypBytes(in, ftyp)); err != nil {
		return err
	}
	if _, err := out.Write(moovBytes); err != nil {
		return err
	}
	for _, b := range keep {
		if _, err := io.Copy(out, io.NewSectionReader(in, b.start, b.size)); err != nil {
			return err
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	return nil
}

func ftypBytes(in *os.File, ftyp *box) []byte {
	b := make([]byte, ftyp.size)
	in.ReadAt(b, ftyp.start)
	return b
}

// topBoxes lists the file's top-level boxes without reading their contents.
func topBoxes(in *os.File, size int64) ([]*box, error) {
	var out []*box
	var hdr [16]byte
	for pos := int64(0); pos < size; {
		if _, err := in.ReadAt(hdr[:8], pos); err != nil {
			return nil, errNoRetag
		}
		n := int64(binary.BigEndian.Uint32(hdr[:4]))
		typ := string(hdr[4:8])
		h := int64(8)
		switch n {
		case 1:
			if _, err := in.ReadAt(hdr[8:16], pos+8); err != nil {
				return nil, errNoRetag
			}
			n, h = int64(binary.BigEndian.Uint64(hdr[8:16])), 16
		case 0:
			n = size - pos // to the end of the file
		}
		if n < h || pos+n > size {
			return nil, errNoRetag
		}
		out = append(out, &box{typ: typ, start: pos, size: n, hdr: h})
		pos += n
	}
	return out, nil
}

// parseBoxes reads the boxes in b, descending into containers.
func parseBoxes(b []byte) ([]*box, error) {
	var out []*box
	for len(b) > 0 {
		if len(b) < 8 {
			// Some writers pad udta/meta with a 4-byte zero terminator.
			if len(b) == 4 && binary.BigEndian.Uint32(b) == 0 {
				break
			}
			return nil, errNoRetag
		}
		n := int64(binary.BigEndian.Uint32(b[:4]))
		typ := string(b[4:8])
		h := int64(8)
		if n == 1 {
			if len(b) < 16 {
				return nil, errNoRetag
			}
			n, h = int64(binary.BigEndian.Uint64(b[8:16])), 16
		} else if n == 0 {
			n = int64(len(b))
		}
		if n < h || n > int64(len(b)) {
			return nil, errNoRetag
		}
		bx := &box{typ: typ, size: n, hdr: h}
		payload := b[h:n]
		if containerBoxes[typ] {
			c, err := parseBoxes(payload)
			if err != nil {
				return nil, err
			}
			bx.children = c
		} else {
			bx.data = append([]byte(nil), payload...)
		}
		out = append(out, bx)
		b = b[n:]
	}
	return out, nil
}

// encode writes a box (and its children) back out.
func encode(b *box) []byte {
	var body bytes.Buffer
	if b.children != nil {
		for _, c := range b.children {
			body.Write(encode(c))
		}
	} else {
		body.Write(b.data)
	}
	n := body.Len() + 8
	out := make([]byte, 8, n)
	if n > math.MaxUint32 {
		out = make([]byte, 16, body.Len()+16)
		binary.BigEndian.PutUint32(out, 1)
		copy(out[4:8], b.typ)
		binary.BigEndian.PutUint64(out[8:], uint64(body.Len()+16))
		return append(out, body.Bytes()...)
	}
	binary.BigEndian.PutUint32(out, uint32(n))
	copy(out[4:8], b.typ)
	return append(out, body.Bytes()...)
}

// find returns the boxes at the end of a path of box types below b.
func (b *box) find(path ...string) []*box {
	var out []*box
	for _, c := range b.children {
		if c.typ != path[0] {
			continue
		}
		if len(path) == 1 {
			out = append(out, c)
		} else {
			out = append(out, c.find(path[1:]...)...)
		}
	}
	return out
}

// handler is a trak's media type (soun, text, vide…).
func handler(trak *box) string {
	for _, h := range trak.find("mdia", "hdlr") {
		if len(h.data) >= 12 {
			return string(h.data[8:12])
		}
	}
	return ""
}

// patchOffsets moves each chunk offset in an stco/co64 box.
func patchOffsets(co *box, shift func(int64) (int64, bool)) error {
	d := co.data
	if len(d) < 8 {
		return errNoRetag
	}
	n := int(binary.BigEndian.Uint32(d[4:8]))
	width := 4
	if co.typ == "co64" {
		width = 8
	}
	if len(d) < 8+n*width {
		return errNoRetag
	}
	for i := range n {
		at := d[8+i*width:]
		var off int64
		if width == 4 {
			off = int64(binary.BigEndian.Uint32(at))
		} else {
			off = int64(binary.BigEndian.Uint64(at))
		}
		moved, ok := shift(off)
		if !ok {
			return errNoRetag
		}
		if width == 4 {
			if moved > math.MaxUint32 {
				return errNoRetag // would need co64: leave it to ffmpeg
			}
			binary.BigEndian.PutUint32(at, uint32(moved))
		} else {
			binary.BigEndian.PutUint64(at, uint64(moved))
		}
	}
	return nil
}

// setTags replaces moov/udta/meta with one holding ilst (creating udta if
// needed), keeping udta's other boxes (Nero chapters). A meta box directly
// under moov (another place some writers put tags) is dropped.
func setTags(moov *box, ilst []byte) {
	var kept []*box
	for _, c := range moov.children {
		if c.typ != "meta" {
			kept = append(kept, c)
		}
	}
	moov.children = kept
	var udta *box
	for _, c := range moov.children {
		if c.typ == "udta" {
			udta = c
		}
	}
	if udta == nil {
		udta = &box{typ: "udta", children: []*box{}}
		moov.children = append(moov.children, udta)
	}
	var children []*box
	for _, c := range udta.children {
		if c.typ != "meta" {
			children = append(children, c)
		}
	}
	// meta: version/flags, an hdlr saying "iTunes metadata", then ilst.
	var meta bytes.Buffer
	meta.Write([]byte{0, 0, 0, 0})
	hdlr := append([]byte{0, 0, 0, 0, 0, 0, 0, 0}, "mdirappl"...)
	hdlr = append(hdlr, make([]byte, 9)...)
	meta.Write(encode(&box{typ: "hdlr", data: hdlr}))
	meta.Write(ilst)
	udta.children = append([]*box{{typ: "meta", data: meta.Bytes()}}, children...)
}

// Data types in an ilst item's data box.
const (
	dataUTF8 = 1
	dataJPEG = 13
	dataPNG  = 14
	dataInt  = 21
	dataRaw  = 0
)

// buildIlst encodes the same tags ffmetadata gives ffmpeg (see build.go).
func buildIlst(m Meta, cover string) ([]byte, error) {
	var items bytes.Buffer
	item := func(typ string, kind uint32, payload []byte) {
		data := make([]byte, 8, 8+len(payload))
		binary.BigEndian.PutUint32(data, kind)
		data = append(data, payload...)
		items.Write(encode(&box{typ: typ, data: encode(&box{typ: "data", data: data})}))
	}
	text := func(typ, v string) {
		if v = strings.TrimSpace(v); v != "" {
			item(typ, dataUTF8, []byte(v))
		}
	}
	author := strings.Join(m.Authors, ", ")
	text("\xa9nam", m.Title)
	text("\xa9alb", m.album())
	text("\xa9ART", author)
	text("aART", author)
	text("\xa9wrt", strings.Join(m.Narrators, ", "))
	text("\xa9gen", strings.Join(m.Genres, "; "))
	if len(m.ReleaseDate) >= 4 {
		text("\xa9day", m.ReleaseDate[:4])
	}
	text("desc", truncate(m.Description, 250))
	text("ldes", m.Description)
	if len(m.Series) > 0 {
		s := m.Series[0]
		text("\xa9grp", strings.TrimSpace(s.Name+" "+seqLabel(s.Sequence)))
	}
	if m.ASIN != "" {
		text("\xa9cmt", "ASIN: "+m.ASIN)
	}
	item("trkn", dataRaw, []byte{0, 0, 0, 1, 0, 1, 0, 0})
	item("disk", dataRaw, []byte{0, 0, 0, 1, 0, 1})
	item("stik", dataInt, []byte{2}) // Audiobook
	if cover != "" {
		img, err := os.ReadFile(cover)
		if err != nil {
			return nil, err
		}
		kind := uint32(dataJPEG)
		if bytes.HasPrefix(img, []byte("\x89PNG")) {
			kind = dataPNG
		} else if !bytes.HasPrefix(img, []byte{0xFF, 0xD8}) {
			return nil, fmt.Errorf("cover isn't a JPEG or PNG")
		}
		item("covr", kind, img)
	}
	return encode(&box{typ: "ilst", data: items.Bytes()}), nil
}
