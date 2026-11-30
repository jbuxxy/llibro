package process

import (
	"bufio"
	"context"
	"io"
	"strconv"
	"strings"
	"sync"
)

// Progress reporting for long builds (an MP3 converted to .m4b takes many
// minutes): ffmpeg's own -progress output, as a fraction of the book.

type progressKey struct{}

// WithProgress returns a context whose builds report how far they've got
// (0 to 1) to fn, now and then.
func WithProgress(ctx context.Context, fn func(float64)) context.Context {
	return context.WithValue(ctx, progressKey{}, fn)
}

// tracker adds up the seconds encoded by one or more ffmpeg runs (several
// at once for a book in many files) against the book's length.
type tracker struct {
	fn    func(float64)
	total float64
	mu    sync.Mutex
	done  map[int]float64
}

func newTracker(ctx context.Context, total float64) *tracker {
	fn, _ := ctx.Value(progressKey{}).(func(float64))
	if fn == nil || total <= 0 {
		return nil
	}
	return &tracker{fn: fn, total: total, done: map[int]float64{}}
}

// part reports, for run i, the seconds encoded so far.
func (t *tracker) part(i int) func(float64) {
	if t == nil {
		return nil
	}
	return func(sec float64) {
		// Under the lock: parallel encodes report one at a time, so fn
		// needn't be safe for concurrent use.
		t.mu.Lock()
		defer t.mu.Unlock()
		t.done[i] = sec
		sum := 0.0
		for _, v := range t.done {
			sum += v
		}
		t.fn(min(0.99, sum/t.total)) // 1 is for when it's checked and in place
	}
}

// readProgress parses ffmpeg's "-progress pipe:1" lines (out_time_us=…).
func readProgress(r io.Reader, report func(float64)) {
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "out_time_us="); ok {
			if us, err := strconv.ParseInt(v, 10, 64); err == nil && us > 0 {
				report(float64(us) / 1e6)
			}
		}
	}
}
