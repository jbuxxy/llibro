package process

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// audioOnly remuxes a file's audio packets alone, bit-exact, so two files
// with the same audio and different tags give the same bytes.
func audioOnly(t *testing.T, file string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "a.m4a")
	if o, err := exec.Command("ffmpeg", "-v", "error", "-i", file, "-map", "0:a", "-c", "copy", "-map_metadata", "-1", "-map_chapters", "-1",
		"-fflags", "+bitexact", "-flags:a", "+bitexact", "-f", "mp4", out).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, o)
	}
	b, _ := os.ReadFile(out)
	return b
}

// firstBoxes lists the top-level box types in order.
func firstBoxes(t *testing.T, file string) []string {
	t.Helper()
	f, _ := os.Open(file)
	defer f.Close()
	st, _ := f.Stat()
	bs, err := topBoxes(f, st.Size())
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range bs {
		out = append(out, b.typ)
	}
	return out
}

func TestRetagMP4(t *testing.T) {
	needFFmpeg(t)
	ctx := context.Background()
	dir := t.TempDir()
	cover := "testdata/mp3book/cover.jpg"
	for _, faststart := range []bool{false, true} {
		// The source as uploaders make them: chapters, foreign tags, moov
		// at the end (or the front).
		src := filepath.Join(dir, "src.m4b")
		args := []string{"-v", "error", "-y", "-i", "testdata/chaptered.m4b", "-map", "0:a", "-c", "copy",
			"-metadata", "title=Wrong Title", "-metadata", "artist=Someone Else"}
		if faststart {
			args = append(args, "-movflags", "+faststart")
		}
		if out, err := exec.Command("ffmpeg", append(args, "-f", "mp4", src)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
		before, _ := ffprobe(ctx, src)

		dst := filepath.Join(dir, "out.m4b")
		if err := RetagMP4(src, dst, meta, cover); err != nil {
			t.Fatalf("faststart=%v: %v", faststart, err)
		}
		after, err := ffprobe(ctx, dst)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(audioOnly(t, src), audioOnly(t, dst)) {
			t.Fatalf("faststart=%v: audio changed", faststart)
		}
		if len(after.Chapters) != len(before.Chapters) || after.Chapters[1].Title != "Two" || after.Chapters[1].Start != before.Chapters[1].Start {
			t.Fatalf("faststart=%v: chapters %+v, were %+v", faststart, after.Chapters, before.Chapters)
		}
		if after.Duration != before.Duration || !after.HasCover {
			t.Fatalf("faststart=%v: duration %v→%v cover=%v", faststart, before.Duration, after.Duration, after.HasCover)
		}
		tg := tags(t, dst)
		for k, v := range map[string]string{"title": "The Twist of a Knife", "album": "The Twist of a Knife", "artist": "Anthony Horowitz",
			"album_artist": "Anthony Horowitz", "composer": "Rory Kinnear", "grouping": "A Hawthorne and Horowitz Mystery #4",
			"comment": "ASIN: B09V3GDQCV", "date": "2022", "genre": "Mystery", "media_type": "2", "track": "1/1"} {
			if tg[k] != v {
				t.Errorf("faststart=%v: tag %s = %q, want %q", faststart, k, tg[k], v)
			}
		}
		if bs := firstBoxes(t, dst); len(bs) < 3 || bs[0] != "ftyp" || bs[1] != "moov" {
			t.Errorf("faststart=%v: layout %v, want ftyp, moov first", faststart, bs)
		}
	}
}

// The ffmpeg build and the retag give the same tags.
func TestRetagMatchesFFmpegTags(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	viaFFmpeg := filepath.Join(dir, "ffmpeg.m4b")
	p, err := MakePlan(context.Background(), []string{"testdata/chaptered.m4b"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := buildOnce(context.Background(), p, meta, viaFFmpeg); err != nil {
		t.Fatal(err)
	}
	viaRetag := filepath.Join(dir, "retag.m4b")
	if err := RetagMP4("testdata/chaptered.m4b", viaRetag, meta, ""); err != nil {
		t.Fatal(err)
	}
	a, b := tags(t, viaFFmpeg), tags(t, viaRetag)
	for _, k := range []string{"title", "album", "artist", "album_artist", "composer", "genre", "date", "description", "synopsis", "grouping", "comment", "track", "disc", "media_type"} {
		if a[k] != b[k] {
			t.Errorf("%s: ffmpeg %q, retag %q", k, a[k], b[k])
		}
	}
}

// Files it doesn't handle are left to ffmpeg.
func TestRetagRefusesOddFiles(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	withVideo := filepath.Join(dir, "video.mp4")
	// A picture as a real video track (not cover art in the tags).
	if out, err := exec.Command("ffmpeg", "-v", "error", "-i", "testdata/chaptered.m4b", "-i", "testdata/mp3book/cover.jpg",
		"-map", "0:a", "-map", "1:v", "-c", "copy", "-f", "mp4", withVideo).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := RetagMP4(withVideo, filepath.Join(dir, "o.m4b"), meta, ""); !errors.Is(err, errNoRetag) {
		t.Fatalf("video track: %v", err)
	}
	notMP4 := filepath.Join(dir, "x.m4b")
	os.WriteFile(notMP4, binary.BigEndian.AppendUint32(nil, 3), 0o644)
	if err := RetagMP4(notMP4, filepath.Join(dir, "o2.m4b"), meta, ""); !errors.Is(err, errNoRetag) {
		t.Fatalf("garbage: %v", err)
	}
}
