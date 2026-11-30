package process

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/jbuxxy/llibro/internal/work"
)

func needFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH (scripts/go.sh provides the minimal build)")
	}
}

var meta = Meta{
	Title: "The Twist of a Knife", Authors: []string{"Anthony Horowitz"}, Narrators: []string{"Rory Kinnear"},
	Series: []work.Series{{Name: "A Hawthorne and Horowitz Mystery", Sequence: "4"}}, Description: "A = murder; #4 \\ mystery.\nSecond line.",
	ReleaseDate: "2022-08-18", Genres: []string{"Mystery"}, ASIN: "B09V3GDQCV", Publisher: "Harper",
}

func tags(t *testing.T, file string) map[string]string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-print_format", "json", "-show_format", file).Output()
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Format struct {
			Tags map[string]string `json:"tags"`
		} `json:"format"`
	}
	json.Unmarshal(out, &r)
	return r.Format.Tags
}

func run(t *testing.T, src string) (Plan, Probe, string) {
	t.Helper()
	ctx := context.Background()
	files, cover, err := Collect(src)
	if err != nil {
		t.Fatal(err)
	}
	out, p, err := BuildBook(ctx, files, []string{cover}, meta, nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pr, err := ffprobe(ctx, out)
	if err != nil {
		t.Fatal(err)
	}
	return p, pr, out
}

// A picture ffprobe can't size is skipped (book still builds, no cover).
func TestBrokenCoverIsSkipped(t *testing.T) {
	needFFmpeg(t)
	dir := t.TempDir()
	bad := filepath.Join(dir, "cover.jpg")
	os.WriteFile(bad, []byte("\xff\xd8\xff\xe0 not really a jpeg"), 0o644)
	out, p, err := BuildBook(context.Background(), []string{"testdata/partsbook/Book - 1.m4b"}, []string{bad}, meta, nil, dir)
	if err != nil {
		t.Fatal(err)
	}
	pr, _ := ffprobe(context.Background(), out)
	if p.Cover != "" || pr.HasCover {
		t.Fatalf("broken cover used: %q %v", p.Cover, pr.HasCover)
	}
}

func TestMP3BookIsEncodedWithFileChapters(t *testing.T) {
	needFFmpeg(t)
	p, pr, out := run(t, "testdata/mp3book")
	if p.Copy || p.Bitrate != 48000 || p.Channels != 1 {
		t.Fatalf("plan: copy=%v bitrate=%d ch=%d", p.Copy, p.Bitrate, p.Channels)
	}
	if len(pr.Chapters) != 3 || pr.Chapters[0].Title != "Part 1" || pr.Chapters[2].Title != "Part 3" {
		t.Fatalf("chapters: %+v", pr.Chapters)
	}
	if !pr.HasCover {
		t.Error("cover.jpg not embedded")
	}
	tg := tags(t, out)
	for k, want := range map[string]string{"album": meta.Title, "album_artist": "Anthony Horowitz", "artist": "Anthony Horowitz",
		"composer": "Rory Kinnear", "date": "2022", "grouping": "A Hawthorne and Horowitz Mystery #4", "comment": "ASIN: B09V3GDQCV"} {
		if tg[k] != want {
			t.Errorf("tag %s = %q, want %q", k, tg[k], want)
		}
	}
	if !strings.Contains(tg["synopsis"], "A = murder; #4 \\ mystery.") {
		t.Errorf("synopsis escaping: %q", tg["synopsis"])
	}
}

func TestAACPartsAreCopied(t *testing.T) {
	needFFmpeg(t)
	p, pr, _ := run(t, "testdata/partsbook")
	if !p.Copy {
		t.Fatal("AAC parts were re-encoded")
	}
	if len(pr.Chapters) != 3 || pr.Duration < 8.5 || pr.Duration > 9.5 {
		t.Fatalf("chapters=%d duration=%.2f", len(pr.Chapters), pr.Duration)
	}
}

func TestEmbeddedChaptersAndCoverKept(t *testing.T) {
	needFFmpeg(t)
	p, pr, _ := run(t, "testdata/chaptered.m4b")
	if p.ChapterOf != "embedded" || len(pr.Chapters) != 3 || pr.Chapters[1].Title != "Two" || !pr.HasCover {
		t.Fatalf("chapters from %s: %+v cover=%v", p.ChapterOf, pr.Chapters, pr.HasCover)
	}
}

func TestMixedFormatsAcrossDiscs(t *testing.T) {
	needFFmpeg(t)
	p, pr, _ := run(t, "testdata/mixed")
	if p.Copy || p.Channels != 2 || p.Rate != 44100 {
		t.Fatalf("plan: %+v", p)
	}
	if len(pr.Chapters) != 2 || pr.Duration < 5.5 || pr.Duration > 6.5 {
		t.Fatalf("chapters=%d duration=%.2f", len(pr.Chapters), pr.Duration)
	}
}

func TestAudnexusChaptersOnlyWhenLengthsAgree(t *testing.T) {
	p := Plan{Duration: 9, Chapters: []Chapter{{0, 3, "a"}, {3, 9, "b"}}, ChapterOf: "files"}
	if p.ImproveChapters([]Chapter{{0, 5, "One"}, {5, 10, "Two"}}, 10) {
		t.Fatal("accepted chapters for an 11% longer recording")
	}
	if !p.ImproveChapters([]Chapter{{0, 4.5, "One"}, {4.5, 9.05, "Two"}}, 9.05) || p.Chapters[1].Title != "Two" || p.Chapters[1].End != 9 {
		t.Fatalf("%+v", p.Chapters)
	}
}

func TestPlaceNeverOverwrites(t *testing.T) {
	root := t.TempDir()
	built := filepath.Join(t.TempDir(), "x.m4b")
	os.WriteFile(built, []byte("audio"), 0o644)
	dest := filepath.Join(root, FolderFor(meta))
	if want := filepath.Join("Anthony Horowitz", "A Hawthorne and Horowitz Mystery", "Book 4 - The Twist of a Knife"); !strings.HasSuffix(dest, want) {
		t.Fatalf("folder %s", dest)
	}
	final, err := Place(built, "", meta, []Chapter{{0, 1, "x"}}, dest, "")
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(final); string(b) != "audio" {
		t.Fatal("content")
	}
	if _, err := os.Stat(filepath.Join(dest, "metadata.json")); err != nil {
		t.Fatal("no metadata.json")
	}
	if _, err := Place(built, "", meta, nil, dest, ""); err != ErrOccupied {
		t.Fatalf("second place: %v", err)
	}
	ents, _ := os.ReadDir(dest)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Fatalf("left a temp file: %s", e.Name())
		}
	}
}

func TestNaturalOrder(t *testing.T) {
	files, _, err := Collect("testdata/mixed")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(files[0], "CD1") || !strings.Contains(files[1], "CD2") {
		t.Fatalf("%v", files)
	}
	if naturalCompare("part 2", "part 10") >= 0 || naturalCompare("cd2/01", "cd10/01") >= 0 {
		t.Fatal("natural order")
	}
	if safe(`Who: Me? "Yes"/No.`) != "Who Me Yes No" {
		t.Fatalf("%q", safe(`Who: Me? "Yes"/No.`))
	}
}

// A converted book reports how far ffmpeg has got, rising, below 1 until
// it's done (one file, and several encoded side by side).
func TestBuildReportsProgress(t *testing.T) {
	needFFmpeg(t)
	for _, src := range []string{"testdata/mp3book", "testdata/partsbook"} {
		files, _, err := Collect(src)
		if err != nil {
			t.Fatal(err)
		}
		var mu sync.Mutex
		var got []float64
		ctx := WithProgress(context.Background(), func(f float64) {
			mu.Lock()
			got = append(got, f)
			mu.Unlock()
		})
		plan, err := MakePlan(ctx, files, "")
		if err != nil {
			t.Fatal(err)
		}
		plan.Copy, plan.Bitrate, plan.Channels, plan.Rate = false, 64000, 2, 44100 // force a re-encode
		if err := Build(ctx, plan, meta, filepath.Join(t.TempDir(), "book.m4b")); err != nil {
			t.Fatal(err)
		}
		if len(got) == 0 {
			t.Fatalf("%s: no progress reported", src)
		}
		if last := got[len(got)-1]; last <= 0.3 || last > 0.99 {
			t.Errorf("%s: last progress %.2f", src, last)
		}
	}
}

func TestJobFolder(t *testing.T) {
	root := t.TempDir()
	job := filepath.Join(root, "llibro", "Sally Hepworth - Mad Mabel")
	os.MkdirAll(job, 0o755)
	file := filepath.Join(job, "Mad Mabel.m4b")
	os.WriteFile(file, []byte("x"), 0o644)
	loose := filepath.Join(root, "llibro", "loose.m4b")
	os.WriteFile(loose, []byte("x"), 0o644)
	top := filepath.Join(root, "top.m4b")
	os.WriteFile(top, []byte("x"), 0o644)
	for _, c := range []struct{ in, want string }{
		{file, job},    // a file in its job's folder: the folder
		{job, job},     // a folder: itself
		{loose, loose}, // directly in the category folder: only the file
		{top, top},     // directly in completed: only the file
	} {
		if got := jobFolder(root, c.in); got != c.want {
			t.Errorf("jobFolder(%s) = %s, want %s", c.in, got, c.want)
		}
	}
}
