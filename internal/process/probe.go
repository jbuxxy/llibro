// Package process turns a finished download into one clean .m4b in the
// library: merged, chaptered, tagged, with cover and Audiobookshelf sidecars,
// verified before anything is moved or deleted.
package process

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/jbuxxy/llibro/internal/files"
)

// Probe is what ffprobe says about one file.
type Probe struct {
	Duration   float64 // seconds
	Codec      string
	BitRate    int // bits/s of the audio stream (or the file)
	Channels   int
	SampleRate int
	Title      string // title tag
	Chapters   []Chapter
	HasCover   bool
}

type Chapter struct {
	Start, End float64 // seconds
	Title      string
}

func ffprobe(ctx context.Context, path string) (Probe, error) {
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-print_format", "json",
		"-show_format", "-show_streams", "-show_chapters", path)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return Probe{}, fmt.Errorf("ffprobe %s: %v %s", filepath.Base(path), err, strings.TrimSpace(stderr.String()))
	}
	var r struct {
		Format struct {
			Duration string            `json:"duration"`
			BitRate  string            `json:"bit_rate"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			CodecType   string `json:"codec_type"`
			CodecName   string `json:"codec_name"`
			BitRate     string `json:"bit_rate"`
			Channels    int    `json:"channels"`
			SampleRate  string `json:"sample_rate"`
			Disposition struct {
				AttachedPic int `json:"attached_pic"`
			} `json:"disposition"`
		} `json:"streams"`
		Chapters []struct {
			Start string            `json:"start_time"`
			End   string            `json:"end_time"`
			Tags  map[string]string `json:"tags"`
		} `json:"chapters"`
	}
	if err := json.Unmarshal(out.Bytes(), &r); err != nil {
		return Probe{}, err
	}
	p := Probe{}
	p.Duration, _ = strconv.ParseFloat(r.Format.Duration, 64)
	p.BitRate, _ = strconv.Atoi(r.Format.BitRate)
	for k, v := range r.Format.Tags {
		if strings.EqualFold(k, "title") {
			p.Title = strings.TrimSpace(v)
		}
	}
	for _, s := range r.Streams {
		switch {
		case s.CodecType == "audio" && p.Codec == "":
			p.Codec, p.Channels = s.CodecName, s.Channels
			p.SampleRate, _ = strconv.Atoi(s.SampleRate)
			if br, err := strconv.Atoi(s.BitRate); err == nil && br > 0 {
				p.BitRate = br
			}
		case s.CodecType == "video" && (s.Disposition.AttachedPic == 1 || s.CodecName == "mjpeg" || s.CodecName == "png"):
			p.HasCover = true
		}
	}
	if p.Codec == "" {
		return p, fmt.Errorf("%s has no audio", filepath.Base(path))
	}
	for _, c := range r.Chapters {
		s, _ := strconv.ParseFloat(c.Start, 64)
		e, _ := strconv.ParseFloat(c.End, 64)
		p.Chapters = append(p.Chapters, Chapter{Start: s, End: e, Title: strings.TrimSpace(c.Tags["title"])})
	}
	return p, nil
}

// Collect lists a download's audio files in listening order and finds its
// cover image. path may be a single file or a folder (with disc subfolders).
func Collect(path string) (audio []string, cover string, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", err
	}
	if !info.IsDir() {
		if !files.IsAudio(path) {
			return nil, "", fmt.Errorf("%s isn't an audio file", filepath.Base(path))
		}
		return []string{path}, "", nil
	}
	var images []string
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := strings.ToLower(d.Name())
		if d.IsDir() {
			if p != path && (strings.HasPrefix(name, ".") || name == "sample" || name == "samples" || name == "__macosx") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(name)
		switch {
		case files.IsAudio(name) && !strings.Contains(name, "sample"):
			audio = append(audio, p)
		case ext == ".jpg" || ext == ".jpeg" || ext == ".png":
			images = append(images, p)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	if len(audio) == 0 {
		return nil, "", fmt.Errorf("no audio files in the download")
	}
	slices.SortFunc(audio, func(a, b string) int { return naturalCompare(rel(path, a), rel(path, b)) })
	return audio, pickCover(images), nil
}

func rel(base, p string) string {
	r, err := filepath.Rel(base, p)
	if err != nil {
		return p
	}
	return strings.ToLower(r)
}

// pickCover prefers cover/folder/front images, then the largest image.
func pickCover(images []string) string {
	best, bestSize := "", int64(-1)
	for _, img := range images {
		base := strings.ToLower(strings.TrimSuffix(filepath.Base(img), filepath.Ext(img)))
		if base == "cover" || base == "folder" || base == "front" {
			return img
		}
		if info, err := os.Stat(img); err == nil && info.Size() > bestSize {
			best, bestSize = img, info.Size()
		}
	}
	return best
}

// naturalCompare orders "Part 2" before "Part 10" and "CD1/03" before "CD2/01".
func naturalCompare(a, b string) int {
	for a != "" && b != "" {
		ra, rb := []rune(a), []rune(b)
		if unicode.IsDigit(ra[0]) && unicode.IsDigit(rb[0]) {
			na, ia := leadingNumber(a)
			nb, ib := leadingNumber(b)
			if na != nb {
				if na < nb {
					return -1
				}
				return 1
			}
			a, b = a[ia:], b[ib:]
			continue
		}
		if ra[0] != rb[0] {
			if ra[0] < rb[0] {
				return -1
			}
			return 1
		}
		a, b = string(ra[1:]), string(rb[1:])
	}
	return len(a) - len(b)
}

func leadingNumber(s string) (int, int) {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	n, _ := strconv.Atoi(s[:min(i, 9)])
	return n, i
}

// AudioSeconds is the total length of the audio in a folder (or one file).
func AudioSeconds(ctx context.Context, path string) (float64, error) {
	audio, _, err := Collect(path)
	if err != nil {
		return 0, err
	}
	var total float64
	for _, f := range audio {
		p, err := ffprobe(ctx, f)
		if err != nil {
			return 0, err
		}
		total += p.Duration
	}
	return total, nil
}

// FolderChapters is a folder's chapters, for a single-file book (a merged
// .m4b); nil for several files, whose chapters are the files themselves.
func FolderChapters(ctx context.Context, path string) ([]Chapter, error) {
	audio, _, err := Collect(path)
	if err != nil || len(audio) != 1 {
		return nil, err
	}
	p, err := ffprobe(ctx, audio[0])
	return p.Chapters, err
}
