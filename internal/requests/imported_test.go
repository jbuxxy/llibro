package requests

import (
	"testing"

	"github.com/jbuxxy/llibro/internal/indexer"
)

func TestMarkImported(t *testing.T) {
	have := map[string]bool{"abc123": true, "title:easy go - michael crichton, john lange [m4b] [64 kbps]": true}
	vs := []indexer.Verdict{
		{Release: indexer.Release{Title: "Easy Go - Michael Crichton, John Lange [M4B] [64 Kbps]", GUID: "magnet:new"}, Score: 90},
		{Release: indexer.Release{Title: "Other", InfoHash: "ABC123"}, Score: 80},
		{Release: indexer.Release{Title: "Fresh", GUID: "g"}, Score: 70},
		{Release: indexer.Release{Title: "Easy Go - Michael Crichton, John Lange [M4B] [64 Kbps]"}, Reject: "ebook, not audio"},
	}
	MarkImported(vs, have)
	if vs[0].Reject == "" || vs[0].Score != 0 || vs[1].Reject == "" {
		t.Fatalf("same title or hash should be rejected: %+v %+v", vs[0], vs[1])
	}
	if vs[2].Reject != "" || vs[2].Score != 70 {
		t.Fatalf("a new release stays usable: %+v", vs[2])
	}
	if vs[3].Reject != "ebook, not audio" {
		t.Fatalf("an existing reason is kept: %q", vs[3].Reject)
	}
}
