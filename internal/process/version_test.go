package process

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestVersionNames(t *testing.T) {
	lotr := "J. R. R. Tolkien/The Lord of the Rings/Book 1 - The Fellowship of the Ring"
	for _, c := range []struct{ title, folder, label string }{
		{"The Fellowship of the Ring", lotr + " (Andy Serkis)", "Andy Serkis"},
		{"The Fellowship of the Ring", lotr, ""},
		{"The Fellowship of the Ring", lotr + " (other version, 12h 3m)", "other version, 12h 3m"},
		// Part of the title, not a version's label.
		{"Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)", "Book 1 - Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)", ""},
	} {
		if got := FolderLabel(c.title, c.folder); got != c.label {
			t.Errorf("FolderLabel(%q, %q) = %q, want %q", c.title, c.folder, got, c.label)
		}
	}
	if got := AlbumWith("The Hobbit", "Andy Serkis"); got != "The Hobbit (Andy Serkis)" {
		t.Errorf("AlbumWith: %q", got)
	}
	// The title already names the narrator: no need to say it twice.
	if got := AlbumWith("Harry Potter and the Philosopher's Stone (Narrated by Stephen Fry)", "Stephen Fry"); got != "" {
		t.Errorf("AlbumWith (named): %q", got)
	}
	if got := VersionLabels([]string{"Rob Inglis", "Andy Serkis"}); !slices.Equal(got, []string{"Rob Inglis", "Andy Serkis"}) {
		t.Errorf("labels: %v", got)
	}
	if got := VersionLabels([]string{"", "Jim Dale", "James Dale"}); !slices.Equal(got, []string{"Version 1", "Version 2", "Version 3"}) {
		t.Errorf("labels (unknown, shared): %v", got)
	}
	if base, l := SplitLabel(lotr+" (Rob Inglis)", "Rob Inglis"); base != lotr || l != "Rob Inglis" {
		t.Errorf("SplitLabel: %q %q", base, l)
	}
	if base, l := SplitLabel("X/Book 1 - Holes (Full-Cast Edition)", "Kerry Beyer"); base != "X/Book 1 - Holes (Full-Cast Edition)" || l != "" {
		t.Errorf("SplitLabel (title): %q %q", base, l)
	}
}

// A full-cast (or dramatized, abridged) copy is named for its edition.
func TestEditionVersions(t *testing.T) {
	hp := "J.K. Rowling/Harry Potter/Book 1 - Harry Potter and the Sorcerer's Stone, Book 1"
	if l := CopyLabel("Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)", "J.K. Rowling/Harry Potter (Full-Cast Editions)/Book 1 - x", "Hugh Laurie, Matthew Macfadyen"); l != "Full Cast" {
		t.Errorf("CopyLabel (full cast) = %q", l)
	}
	if l := CopyLabel("Harry Potter and the Sorcerer's Stone, Book 1", hp, "Jim Dale"); l != "Jim Dale" {
		t.Errorf("CopyLabel (narration) = %q", l)
	}
	// "Full Cast" and "Ensemble Cast" are different versions, not one surname
	if got := VersionLabels([]string{"Ensemble Cast", "Full Cast", "Andy Serkis"}); !slices.Equal(got, []string{"Ensemble Cast", "Full Cast", "Andy Serkis"}) {
		t.Errorf("labels: %v", got)
	}
	// The title says it already: the album needs no "(Full Cast)"
	fc := "Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)"
	if a := AlbumWith(fc, "Full Cast"); a != "" {
		t.Errorf("AlbumWith: %q", a)
	}
	if l := FolderLabel(fc, hp+" (Full Cast)"); l != "" {
		t.Errorf("FolderLabel: %q", l)
	}
	if !IsVersionLabel("Full Cast", "Full Cast") || IsVersionLabel("Full-Cast Edition", "Various") {
		t.Error("IsVersionLabel: a copy's edition label is its own; a title's \"(Full-Cast Edition)\" isn't")
	}
	if base, l := SplitLabel(hp+" (Full Cast)", "Full Cast"); base != hp || l != "Full Cast" {
		t.Errorf("SplitLabel: %q %q", base, l)
	}
}

// SyncAlbum changes the album tag to match the folder, and nothing else.
func TestSyncAlbum(t *testing.T) {
	needFFmpeg(t)
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "Book 4 - The Twist of a Knife (Rory Kinnear)")
	os.MkdirAll(dir, 0o755)
	file := filepath.Join(dir, "The Twist of a Knife.m4b")
	if err := RetagMP4("testdata/chaptered.m4b", file, meta, "testdata/mp3book/cover.jpg"); err != nil {
		t.Fatal(err)
	}
	before, _ := ffprobe(ctx, file)
	tagsBefore := tags(t, file)
	audio := audioOnly(t, file)

	if changed, err := SyncAlbum(file); err != nil || !changed {
		t.Fatalf("SyncAlbum: %v %v", changed, err)
	}
	got := tags(t, file)
	if got["album"] != "The Twist of a Knife (Rory Kinnear)" {
		t.Fatalf("album %q", got["album"])
	}
	for k, v := range tagsBefore {
		if k != "album" && got[k] != v {
			t.Errorf("tag %s changed: %q → %q", k, v, got[k])
		}
	}
	after, _ := ffprobe(ctx, file)
	if !bytes.Equal(audio, audioOnly(t, file)) || len(after.Chapters) != len(before.Chapters) || !after.HasCover {
		t.Fatal("audio, chapters or cover changed")
	}
	if changed, _ := SyncAlbum(file); changed {
		t.Fatal("changed again with nothing to change")
	}
	// Back to one copy: plain folder, the title again.
	plain := filepath.Join(filepath.Dir(dir), "Book 4 - The Twist of a Knife")
	os.Rename(dir, plain)
	if changed, err := SyncAlbum(filepath.Join(plain, "The Twist of a Knife.m4b")); err != nil || !changed {
		t.Fatalf("SyncAlbum (plain): %v %v", changed, err)
	}
	if a := tags(t, filepath.Join(plain, "The Twist of a Knife.m4b"))["album"]; a != "The Twist of a Knife" {
		t.Fatalf("album %q", a)
	}
	if ents, _ := os.ReadDir(plain); len(ents) != 1 {
		t.Fatalf("left files behind: %v", ents)
	}
}
