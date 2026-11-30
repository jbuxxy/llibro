package process

import (
	"os"
	"path/filepath"
	"testing"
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
