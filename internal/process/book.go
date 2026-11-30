package process

import (
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
)

// BuildBook turns source files into a verified .m4b at workDir/book.m4b:
// plan, chapters (Audible's from Audnexus when the files only give file
// boundaries), a cover that is known to work, build, verify. Importing and
// the clean-up merge both use it.
//
// covers are candidate images, best first; the first input's embedded
// picture is tried after them. Each is checked before use, so a broken
// picture means "no cover" rather than a failed book.
func BuildBook(ctx context.Context, sources []string, covers []string, meta Meta, nexus *Audnexus, workDir string) (string, Plan, error) {
	return BuildBookWith(ctx, sources, covers, meta, nexus, workDir, true)
}

// BuildBookWith is BuildBook, compressing (Settings → Processing) only when
// compress is set: adding chapters to a book shouldn't re-encode it.
func BuildBookWith(ctx context.Context, sources []string, covers []string, meta Meta, nexus *Audnexus, workDir string, compress bool) (string, Plan, error) {
	plan, err := MakePlan(ctx, sources, "")
	if err != nil {
		return "", plan, err
	}
	if compress && Compressible(meta.Title, meta.Subtitle, meta.Series) {
		plan.Compress(int(compressBitrate.Load()))
	}
	if plan.ChapterOf != "embedded" && meta.ASIN != "" {
		if chs, total, err := nexus.Chapters(ctx, meta.ASIN); err == nil {
			plan.ImproveChapters(chs, total)
		}
	}
	plan.Cover = pickWorkingCover(ctx, covers, plan, workDir)
	out := filepath.Join(workDir, "book.m4b")
	if err := Build(ctx, plan, meta, out); err != nil {
		return "", plan, err
	}
	if _, err := Verify(ctx, plan, out); err != nil {
		return "", plan, err
	}
	return out, plan, nil
}

// pickWorkingCover returns the first candidate image ffprobe can read, or the
// first input's embedded picture extracted to a file, or "".
func pickWorkingCover(ctx context.Context, covers []string, plan Plan, workDir string) string {
	for _, c := range covers {
		if c != "" && usableImage(ctx, c) {
			return c
		}
	}
	for i, pr := range plan.Probes {
		if !pr.HasCover {
			continue
		}
		dst := filepath.Join(workDir, "embedded-cover.jpg")
		if runFFmpeg(ctx, "-nostdin", "-loglevel", "error", "-y", "-i", plan.Inputs[i], "-map", "0:v:0", "-c", "copy",
			"-frames:v", "1", "-update", "1", "-f", "image2", dst) == nil && usableImage(ctx, dst) {
			return dst
		}
		break
	}
	return ""
}

// usableImage reports whether ffprobe sees a JPEG or PNG with real dimensions
// (an MP4 can't be written with a picture it can't size).
func usableImage(ctx context.Context, path string) bool {
	cmd := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=codec_name,width,height", "-of", "json", path)
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return false
	}
	var r struct {
		Streams []struct {
			Codec  string `json:"codec_name"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		} `json:"streams"`
	}
	if json.Unmarshal(out.Bytes(), &r) != nil || len(r.Streams) == 0 {
		return false
	}
	s := r.Streams[0]
	return (s.Codec == "mjpeg" || s.Codec == "png") && s.Width > 0 && s.Height > 0
}
