package process

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/work"
)

// A copy cut off by a restart leaves a .part behind; the resumed import
// writes over it instead of failing.
func TestPlaceFileOverLeftoverPart(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.m4b")
	os.WriteFile(src, []byte("the whole book"), 0o644)
	dst := filepath.Join(dir, "book", "Book.m4b")
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(filepath.Join(filepath.Dir(dst), ".llibro-Book.m4b.part"), []byte("half a book and then some more bytes"), 0o644)
	if err := PlaceFile(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dst); string(b) != "the whole book" {
		t.Fatalf("got %q", b)
	}
}

// A book in two series goes by the one asked for, whatever order they came in.
func TestPreferSeries(t *testing.T) {
	pub := work.Series{Name: "The Chronicles of Narnia (Publication Order)", Sequence: "1-7"}
	pref := work.Series{Name: "The Chronicles of Narnia (Author's Preferred Order)", Sequence: "1-7"}
	m := Meta{Title: "The Chronicles of Narnia Complete Audio Collection", Authors: []string{"C. S. Lewis"},
		Series: PreferSeries([]work.Series{pub, pref}, func(n string) bool { return n == pref.Name })}
	if got := FolderFor(m); !strings.Contains(got, "Author's Preferred Order") {
		t.Fatalf("folder %q", got)
	}
	if got := PreferSeries([]work.Series{pub, pref}, func(string) bool { return false }); got[0] != pub {
		t.Fatalf("nothing preferred: order changed to %v", got)
	}
}
