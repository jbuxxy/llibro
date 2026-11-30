package process

import (
	"bytes"
	"context"
	"os/exec"
	"strconv"
)

// Damage checks: a few seconds of audio decoded at points across a book.
// A release that was never fully decrypted, or was cut off and padded,
// plays its first minutes and then nothing; only decoding shows it, and a
// copy-only import never decodes. Six 8-second samples catch that for a
// few MB read and a moment's CPU.

const (
	damageSamples = 6
	sampleSec     = 8
)

// Damaged reports the first sample point where a book's audio (a folder
// or one file) can't be decoded, in seconds from the start of the book (the
// damage may start earlier), or -1 if every sample decoded. Samples are
// placed proportionally across the whole book, so a multi-file book is
// sampled across its files.
func Damaged(ctx context.Context, path string) (float64, error) {
	audio, _, err := Collect(path)
	if err != nil {
		return -1, err
	}
	type file struct {
		path       string
		start, dur float64
	}
	var files []file
	var total float64
	for _, f := range audio {
		p, err := ffprobe(ctx, f)
		if err != nil {
			return -1, err
		}
		files = append(files, file{f, total, p.Duration})
		total += p.Duration
	}
	if total <= 0 {
		return -1, nil
	}
	// 2%, 18%, 34%, 50%, 66%, 82%: early enough to catch a book that breaks
	// after its opening, and none in the last seconds of a file.
	for i := range damageSamples {
		at := total * (0.02 + 0.16*float64(i))
		for _, f := range files {
			if at >= f.start+f.dur && f.start+f.dur < total {
				continue
			}
			off := max(0, min(at-f.start, f.dur-sampleSec-1))
			bad, err := sampleBad(ctx, f.path, off)
			if err != nil {
				return -1, err
			}
			if bad {
				return f.start + off, nil
			}
			break
		}
	}
	return -1, nil
}

// sampleBad decodes sampleSec seconds from off. Decoding needs an output,
// so the audio is encoded at a token bitrate and thrown away.
func sampleBad(ctx context.Context, path string, off float64) (bool, error) {
	cmd := exec.CommandContext(ctx, "ffmpeg", "-nostdin", "-hide_banner", "-nostats", "-loglevel", "error",
		"-ss", strconv.FormatFloat(off, 'f', 2, 64), "-i", path, "-t", strconv.Itoa(sampleSec),
		"-map", "0:a:0", "-c:a", "aac", "-b:a", "16k", "-f", "null", "-")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	// A few glitches at a seek point are normal; a broken stretch is dozens.
	if bytes.Count(stderr.Bytes(), []byte("Invalid data found")) > 5 || bytes.Count(stderr.Bytes(), []byte("Error submitting packet")) > 5 {
		return true, nil
	}
	if err != nil && damaged(stderr.String()) {
		return true, nil
	}
	return false, nil
}
