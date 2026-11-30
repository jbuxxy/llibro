package indexer

import (
	"context"
	"testing"

	"github.com/jbuxxy/llibro/internal/download"
)

// A magnet-only torrent with no size gets one from MagnetSize, and is scored
// again with it.
func TestFillSizesLooksUpMagnets(t *testing.T) {
	m := newMatcher(Target{Title: "The Hobbit", Authors: []string{"J. R. R. Tolkien"}, RuntimeMin: 510, Language: "english"})
	magnet := "magnet:?xt=urn:btih:09d90ed04f5f40c3d2a9c9c65f5ab5bbfc1acc3e"
	vs := []Verdict{m.evaluate(Release{Title: "The Hobbit - J. R. R. Tolkien", Protocol: "torrent", MagnetURL: magnet, Seeders: 5})}
	if vs[0].Reject != "" {
		t.Fatalf("expected usable before the size is known, got %q", vs[0].Reject)
	}
	asked := ""
	s := &Store{MagnetSize: func(_ context.Context, mg string) (int64, error) { asked = mg; return 280 << 20, nil }}
	s.fillSizes(context.Background(), m, vs)
	if asked != magnet {
		t.Fatalf("MagnetSize got %q", asked)
	}
	if vs[0].Size != 280<<20 {
		t.Fatalf("size not filled: %d", vs[0].Size)
	}
}

// A dead magnet (no peer answers) and an unknown size both rank below an
// otherwise equal release whose size checks out.
func TestDeadMagnetRanksLower(t *testing.T) {
	m := newMatcher(Target{Title: "The Hobbit", Authors: []string{"J. R. R. Tolkien"}, RuntimeMin: 510, Language: "english"})
	known := m.evaluate(Release{Title: "The Hobbit - J. R. R. Tolkien [M4B]", Protocol: "torrent", Size: 400 << 20, Seeders: 1})
	unknown := m.evaluate(Release{Title: "The Hobbit - J. R. R. Tolkien [M4B]", Protocol: "torrent", Seeders: 1})
	dead := []Verdict{unknown}
	s := &Store{MagnetSize: func(context.Context, string) (int64, error) { return 0, download.ErrNoPeers }}
	dead[0].MagnetURL = "magnet:?xt=urn:btih:09d90ed04f5f40c3d2a9c9c65f5ab5bbfc1acc3e"
	s.fillSizes(context.Background(), m, dead)
	if !(known.Score > unknown.Score && unknown.Score > dead[0].Score) || !dead[0].NoPeers {
		t.Fatalf("scores known %d, unknown %d, dead %d (noPeers %v)", known.Score, unknown.Score, dead[0].Score, dead[0].NoPeers)
	}
}
