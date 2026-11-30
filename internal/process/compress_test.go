package process

import "testing"

func TestCompress(t *testing.T) {
	plan := func(ch, br int) Plan {
		return Plan{Copy: true, Probes: []Probe{{Codec: "aac", Channels: ch, BitRate: br, SampleRate: 44100}}}
	}
	for _, c := range []struct {
		name   string
		p      Plan
		target int
		want   bool
	}{
		{"128 kbps stereo narration", plan(2, 128000), 64000, true},
		{"already near the target", plan(2, 78000), 64000, false},
		{"Atmos / 5.1 left alone", plan(6, 768000), 64000, false},
		{"off", plan(2, 128000), 0, false},
	} {
		p := c.p
		if got := p.Compress(c.target); got != c.want || (got && (p.Copy || p.Bitrate != c.target || p.Channels != 2)) {
			t.Errorf("%s: got %v %+v", c.name, got, p)
		}
	}
	if Compressible("Harry Potter and the Sorcerer's Stone (Full-Cast Edition)", "", nil) ||
		Compressible("The Hitchhiker's Guide to the Galaxy: The Primary Phase (Dramatized)", "", nil) ||
		!Compressible("Project Hail Mary", "", nil) {
		t.Error("full-cast and dramatized editions must be left alone; narration compressed")
	}
}
