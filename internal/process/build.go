package process

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/jbuxxy/llibro/internal/work"
)

// Meta is what gets written into the file's tags and the sidecars.
type Meta struct {
	Title       string
	Subtitle    string
	Authors     []string
	Narrators   []string
	Series      []work.Series
	Description string
	Publisher   string
	ReleaseDate string // YYYY-MM-DD
	Genres      []string
	Language    string
	ASIN        string
	ISBN        string
	Abridged    bool
	// Album is the album tag when it isn't the title: a copy of a book with
	// several gets its version's label ("The Hobbit (Andy Serkis)"), see
	// version.go.
	Album string
}

// album is the album tag: Album, or the title.
func (m Meta) album() string {
	if m.Album != "" {
		return m.Album
	}
	return m.Title
}

// Plan describes how a set of inputs becomes one .m4b.
type Plan struct {
	Inputs    []string
	Probes    []Probe
	Copy      bool    // stream-copy (all AAC alike) instead of re-encoding
	Bitrate   int     // re-encode target, bits/s
	Channels  int     // re-encode target
	Rate      int     // re-encode sample rate
	Duration  float64 // sum of inputs, seconds
	Chapters  []Chapter
	ChapterOf string // where the chapters came from: embedded | files | audnexus
	Cover     string // checked image file to embed ("" = none)
}

// MakePlan probes the inputs and decides copy vs re-encode and the chapters.
// maxBitrate caps re-encoded AAC (bits/s). Settings → Processing.
var maxBitrate atomic.Int64

func init() { maxBitrate.Store(128000) }

// compressBitrate: narration above about this (bits/s) is re-encoded down
// to it. 0 = off. Settings → Processing.
var compressBitrate atomic.Int64

// SetCompressKbps sets the bitrate narration is compressed to; 0 turns it off.
func SetCompressKbps(kbps int) { compressBitrate.Store(int64(kbps) * 1000) }

// CompressKbps is the current compression target in kbps (0 = off).
func CompressKbps() int { return int(compressBitrate.Load() / 1000) }

// Compressible reports whether a book of this kind is compressed: plain
// narration, not a full-cast or dramatized production (music and effects
// need the bits).
func Compressible(title, subtitle string, series []work.Series) bool {
	e := work.Edition(work.Item{Title: title, Subtitle: subtitle, Series: series})
	return e != "fullcast" && e != "drama"
}

// Compress switches the plan to re-encoding at bps when its audio is well
// above that (over a quarter more) and stereo or mono. Reports whether it
// will be compressed.
func (p *Plan) Compress(bps int) bool {
	if bps <= 0 || len(p.Probes) == 0 {
		return false
	}
	maxCh, maxRate, maxBR := 0, 0, 0
	for _, pr := range p.Probes {
		maxCh, maxRate, maxBR = max(maxCh, pr.Channels), max(maxRate, pr.SampleRate), max(maxBR, pr.BitRate)
	}
	if maxCh > 2 || maxBR <= bps*5/4 {
		return false // surround (Atmos, 5.1) is left alone; so is audio near the target already
	}
	p.Copy, p.Bitrate = false, bps
	p.Channels = max(maxCh, 1)
	p.Rate = min(max(maxRate, 22050), 48000)
	return true
}

// SetMaxBitrate sets the AAC bitrate cap in kbps.
// Unset (0) keeps the default.
func SetMaxBitrate(kbps int) {
	if kbps > 0 {
		maxBitrate.Store(int64(kbps) * 1000)
	}
}

func MakePlan(ctx context.Context, inputs []string, cover string) (Plan, error) {
	p := Plan{Inputs: inputs, Cover: cover, Probes: make([]Probe, len(inputs))}
	// Probe a few files at once: a 50-part book is 50 ffprobe runs.
	errs := make([]error, len(inputs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, in := range inputs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			p.Probes[i], errs[i] = ffprobe(ctx, in)
		}()
	}
	wg.Wait()
	for i, pr := range p.Probes {
		if errs[i] != nil {
			return p, errs[i]
		}
		p.Duration += pr.Duration
	}
	first := p.Probes[0]
	p.Copy = true
	maxRate, maxCh, maxBR := 0, 0, 0
	for _, pr := range p.Probes {
		if pr.Codec != "aac" || pr.SampleRate != first.SampleRate || pr.Channels != first.Channels {
			p.Copy = false
		}
		maxRate, maxCh, maxBR = max(maxRate, pr.SampleRate), max(maxCh, pr.Channels), max(maxBR, pr.BitRate)
	}
	if !p.Copy {
		// Keep the source quality, within audiobook-sensible limits.
		br := maxBR
		if br <= 0 {
			br = 64000
		}
		hi := int(maxBitrate.Load())
		p.Bitrate = clamp(int(math.Round(float64(br)/16000))*16000, min(48000, hi), hi)
		p.Channels = min(max(maxCh, 1), 2)
		p.Rate = min(max(maxRate, 22050), 48000)
	}

	// Chapters: keep real embedded ones (offset per file); otherwise one per
	// file. Audnexus can replace weak ones later (see ImproveChapters).
	offset := 0.0
	embedded := false
	for i, pr := range p.Probes {
		if len(pr.Chapters) >= 2 {
			embedded = true
			for _, c := range pr.Chapters {
				p.Chapters = append(p.Chapters, Chapter{Start: offset + c.Start, End: offset + c.End, Title: c.Title})
			}
		} else {
			p.Chapters = append(p.Chapters, Chapter{Start: offset, End: offset + pr.Duration, Title: fileChapterTitle(inputs[i], pr, i)})
		}
		offset += pr.Duration
	}
	p.ChapterOf = "files"
	if embedded {
		p.ChapterOf = "embedded"
		// Placeholder or far too few chapters ("Disc 01", four for a
		// 20-hour book): kept unless Audible's fit (ImproveChapters).
		titles := make([]string, len(p.Chapters))
		for i, c := range p.Chapters {
			titles[i] = c.Title
		}
		if work.WeakChapters(titles, p.Duration) {
			p.ChapterOf = "weak"
		}
	}
	for i := range p.Chapters {
		if p.Chapters[i].Title == "" {
			p.Chapters[i].Title = fmt.Sprintf("Chapter %d", i+1)
		}
	}
	return p, nil
}

// ImproveChapters swaps file-boundary chapters for real ones (Audnexus) when
// the real ones describe the same recording (total length within 1%).
func (p *Plan) ImproveChapters(real []Chapter, totalSec float64) bool {
	if p.ChapterOf == "embedded" || len(real) < 2 || totalSec <= 0 {
		return false
	}
	if math.Abs(totalSec-p.Duration)/p.Duration > 0.01 {
		return false
	}
	// Stretch slightly so the last chapter ends with the audio.
	scale := p.Duration / totalSec
	p.Chapters = p.Chapters[:0]
	for _, c := range real {
		p.Chapters = append(p.Chapters, Chapter{Start: c.Start * scale, End: c.End * scale, Title: c.Title})
	}
	p.Chapters[len(p.Chapters)-1].End = p.Duration
	p.ChapterOf = "audnexus"
	return true
}

func fileChapterTitle(path string, pr Probe, i int) string {
	if pr.Title != "" && !strings.EqualFold(pr.Title, strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))) {
		return pr.Title
	}
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	// "01 - Opening" → "Opening"; a bare "01" stays a chapter number.
	trimmed := strings.TrimLeft(name, "0123456789 .-_")
	if trimmed == "" {
		return fmt.Sprintf("Chapter %d", i+1)
	}
	return trimmed
}

func clamp(v, lo, hi int) int { return max(lo, min(v, hi)) }

// Build writes the .m4b to out. It never touches the inputs.
//
// Books in several same-format files that need re-encoding are encoded file
// by file in parallel (AAC encoding is single-threaded), then joined without
// re-encoding; everything else is one ffmpeg run.
func Build(ctx context.Context, p Plan, m Meta, out string) error {
	// Already one AAC file with its own chapters: only the tags and cover
	// change, so copy the audio as it is (seconds, not a full remux).
	if p.Copy && len(p.Inputs) == 1 && p.ChapterOf == "embedded" {
		err := RetagMP4(p.Inputs[0], out, m, p.Cover)
		if err == nil || !errors.Is(err, errNoRetag) {
			return err
		}
	}
	if p.Copy || len(p.Inputs) < 2 || !sameFormat(p.Probes) {
		return buildOnce(ctx, p, m, out)
	}
	work := filepath.Dir(out)
	track := newTracker(ctx, p.Duration)
	segs := make([]string, len(p.Inputs))
	errs := make([]error, len(p.Inputs))
	sem := make(chan struct{}, clamp(runtime.NumCPU()/2, 1, 4))
	var wg sync.WaitGroup
	for i, in := range p.Inputs {
		segs[i] = filepath.Join(work, fmt.Sprintf("seg-%04d.m4a", i))
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			errs[i] = runFFmpegReporting(ctx, track.part(i), "-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", in,
				"-map", "0:a:0", "-map_metadata", "-1", "-c:a", "aac", "-aac_coder", "fast",
				"-b:a", strconv.Itoa(p.Bitrate), "-ac", strconv.Itoa(p.Channels), "-ar", strconv.Itoa(p.Rate),
				"-f", "mp4", segs[i])
		}()
	}
	wg.Wait()
	defer func() {
		for _, s := range segs {
			os.Remove(s)
		}
	}()
	for i, err := range errs {
		if err != nil {
			return fmt.Errorf("encoding %s: %w", filepath.Base(p.Inputs[i]), err)
		}
	}
	joined := p
	joined.Inputs, joined.Copy = segs, true
	joined.Probes = make([]Probe, len(segs))
	for i := range segs {
		joined.Probes[i] = Probe{Codec: "aac", SampleRate: p.Rate, Channels: p.Channels}
	}
	return buildOnce(context.WithValue(ctx, progressKey{}, nil), joined, m, out)
}

// runFFmpeg runs ffmpeg at low priority, returning its error output on failure.
func runFFmpeg(ctx context.Context, args ...string) error {
	return runFFmpegReporting(ctx, nil, args...)
}

// runFFmpegReporting is runFFmpeg that also reports the seconds of audio
// written so far (report may be nil).
func runFFmpegReporting(ctx context.Context, report func(float64), args ...string) error {
	if report != nil {
		args = append([]string{"-progress", "pipe:1", "-nostats"}, args...)
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	var progress io.ReadCloser
	var reached float64 // how far into the audio ffmpeg got, in seconds
	if report != nil {
		inner := report
		report = func(sec float64) {
			reached = sec
			inner(sec)
		}
		var err error
		if progress, err = cmd.StdoutPipe(); err != nil {
			return fmt.Errorf("ffmpeg: %w", err)
		}
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("ffmpeg: %w", err)
	}
	if progress != nil {
		readProgress(progress, report) // until ffmpeg closes it on exit
	}
	// Be polite to the rest of the box while encoding.
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 10)
	if err := cmd.Wait(); err != nil {
		if damaged(stderr.String()) {
			return damagedError(reached)
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		return fmt.Errorf("ffmpeg: %v: %s", err, msg)
	}
	return nil
}

// ErrDamaged: the audio itself can't be decoded past some point (a broken
// or partly encrypted release), so nothing built from it can be right.
var ErrDamaged = errors.New("the audio is damaged")

// damaged spots ffmpeg giving up on undecodable audio, as opposed to a
// problem with the output or the command.
func damaged(stderr string) bool {
	return strings.Count(stderr, "Invalid data found when processing input") >= 3 ||
		strings.Contains(stderr, "Error submitting packet to decoder")
}

// clock is a position in a book: 6:40:12.
func clock(sec float64) string {
	s := int(sec)
	return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
}

func damagedError(reached float64) error {
	where := ""
	if reached > 0 {
		where = " from about " + clock(reached) + " on"
	}
	return fmt.Errorf("%w%s: it can't be decoded, so it can't be converted. The file itself is broken (often a release that was never fully decrypted); a fresh copy is the fix: Search for Replacement on the book", ErrDamaged, where)
}

func buildOnce(ctx context.Context, p Plan, m Meta, out string) error {
	work := filepath.Dir(out)
	metaFile := filepath.Join(work, "ffmetadata.txt")
	if err := os.WriteFile(metaFile, []byte(ffmetadata(m, p.Chapters)), 0o644); err != nil {
		return err
	}
	defer os.Remove(metaFile)

	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y"}
	var listFile string
	n := len(p.Inputs)
	useConcatDemuxer := n > 1 && (p.Copy || sameFormat(p.Probes))
	switch {
	case n == 1:
		args = append(args, "-i", p.Inputs[0])
	case useConcatDemuxer:
		listFile = filepath.Join(work, "inputs.txt")
		var b strings.Builder
		for _, in := range p.Inputs {
			// The concat demuxer resolves relative paths against the list file.
			if abs, err := filepath.Abs(in); err == nil {
				in = abs
			}
			b.WriteString("file '" + strings.ReplaceAll(in, "'", `'\''`) + "'\n")
		}
		if err := os.WriteFile(listFile, []byte(b.String()), 0o644); err != nil {
			return err
		}
		defer os.Remove(listFile)
		args = append(args, "-f", "concat", "-safe", "0", "-i", listFile)
	default:
		for _, in := range p.Inputs {
			args = append(args, "-i", in)
		}
	}
	audioInputs := 1
	if n > 1 && !useConcatDemuxer {
		audioInputs = n
	}
	metaIdx := audioInputs
	args = append(args, "-i", metaFile)
	coverIdx := -1
	if p.Cover != "" {
		coverIdx = metaIdx + 1
		args = append(args, "-i", p.Cover)
	}

	if audioInputs > 1 {
		// Mixed formats: decode each, resample to one format, concatenate.
		layout := "mono"
		if p.Channels == 2 {
			layout = "stereo"
		}
		var fc strings.Builder
		for i := range audioInputs {
			fmt.Fprintf(&fc, "[%d:a]aresample=%d,aformat=sample_fmts=fltp:channel_layouts=%s[a%d];", i, p.Rate, layout, i)
		}
		for i := range audioInputs {
			fmt.Fprintf(&fc, "[a%d]", i)
		}
		fmt.Fprintf(&fc, "concat=n=%d:v=0:a=1[out]", audioInputs)
		args = append(args, "-filter_complex", fc.String(), "-map", "[out]")
	} else {
		args = append(args, "-map", "0:a:0")
	}
	if coverIdx >= 0 {
		args = append(args, "-map", strconv.Itoa(coverIdx)+":v:0")
	}
	args = append(args, "-map_metadata", strconv.Itoa(metaIdx), "-map_chapters", strconv.Itoa(metaIdx))
	if p.Copy {
		args = append(args, "-c:a", "copy")
	} else {
		args = append(args, "-c:a", "aac", "-aac_coder", "fast", "-b:a", strconv.Itoa(p.Bitrate), "-ac", strconv.Itoa(p.Channels), "-ar", strconv.Itoa(p.Rate))
	}
	args = append(args, "-c:v", "copy", "-disposition:v:0", "attached_pic", "-movflags", "+faststart", "-f", "mp4", out)
	return runFFmpegReporting(ctx, newTracker(ctx, p.Duration).part(0), args...)
}

func sameFormat(ps []Probe) bool {
	for _, p := range ps[1:] {
		if p.Codec != ps[0].Codec || p.SampleRate != ps[0].SampleRate || p.Channels != ps[0].Channels {
			return false
		}
	}
	return true
}

// Verify checks the finished file before anything else is touched.
func Verify(ctx context.Context, p Plan, out string) (Probe, error) {
	pr, err := ffprobe(ctx, out)
	if err != nil {
		return pr, fmt.Errorf("the new file doesn't open: %w", err)
	}
	if pr.Codec != "aac" {
		return pr, fmt.Errorf("the new file has %s audio, expected AAC", pr.Codec)
	}
	// 0.5%, but at least 2 s: encoders add a fixed few-ms padding that only
	// matters on very short files.
	if p.Duration > 0 && math.Abs(pr.Duration-p.Duration) > math.Max(p.Duration*0.005, 2) {
		return pr, fmt.Errorf("length changed: sources %s, new file %s", hms(p.Duration), hms(pr.Duration))
	}
	if len(pr.Chapters) != len(p.Chapters) && len(p.Chapters) > 1 {
		return pr, fmt.Errorf("chapters: expected %d, file has %d", len(p.Chapters), len(pr.Chapters))
	}
	return pr, nil
}

func hms(sec float64) string {
	d := time.Duration(sec * float64(time.Second)).Round(time.Second)
	return d.String()
}

// ffmetadata writes tags and chapters in ffmpeg's metadata format. Keys map
// to MP4 atoms Plex, Audiobookshelf and LlamaAmp read: album = book,
// album_artist = author (Plex groups artist-type libraries by it), composer =
// narrator, grouping = series.
func ffmetadata(m Meta, chapters []Chapter) string {
	var b strings.Builder
	b.WriteString(";FFMETADATA1\n")
	tag := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			b.WriteString(k + "=" + escapeMeta(v) + "\n")
		}
	}
	title := m.Title
	author := strings.Join(m.Authors, ", ")
	tag("title", title)
	tag("album", m.album())
	tag("artist", author)
	tag("album_artist", author)
	tag("composer", strings.Join(m.Narrators, ", "))
	tag("genre", strings.Join(m.Genres, "; "))
	if len(m.ReleaseDate) >= 4 {
		tag("date", m.ReleaseDate[:4])
	}
	tag("publisher", m.Publisher)
	tag("description", truncate(m.Description, 250))
	tag("synopsis", m.Description)
	if len(m.Series) > 0 {
		s := m.Series[0]
		tag("grouping", strings.TrimSpace(s.Name+" "+seqLabel(s.Sequence)))
	}
	comment := "ASIN: " + m.ASIN
	if m.ASIN == "" {
		comment = ""
	}
	tag("comment", comment)
	tag("track", "1/1")
	tag("disc", "1/1")
	tag("media_type", "2") // stik = Audiobook
	for _, c := range chapters {
		fmt.Fprintf(&b, "[CHAPTER]\nTIMEBASE=1/1000\nSTART=%d\nEND=%d\ntitle=%s\n",
			int64(math.Round(c.Start*1000)), int64(math.Round(c.End*1000)), escapeMeta(c.Title))
	}
	return b.String()
}

func seqLabel(s string) string {
	if s == "" {
		return ""
	}
	return "#" + s
}

var metaEscaper = strings.NewReplacer(`\`, `\\`, "=", `\=`, ";", `\;`, "#", `\#`, "\n", "\\\n")

func escapeMeta(s string) string { return metaEscaper.Replace(s) }

func truncate(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}
