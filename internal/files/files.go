// Package files has the file rules shared by import, library scan and
// download handling, so they can't disagree about what counts as audio or
// what a safe name is.
package files

import (
	"path/filepath"
	"strings"
)

var audioExt = map[string]bool{
	".m4b": true, ".m4a": true, ".mp4": true, ".mp3": true, ".aac": true, ".flac": true,
	".ogg": true, ".oga": true, ".opus": true, ".wav": true, ".wma": true,
}

// IsAudio reports whether a file name has an audiobook audio extension.
func IsAudio(name string) bool { return audioExt[strings.ToLower(filepath.Ext(name))] }

var imageExt = map[string]bool{".jpg": true, ".jpeg": true, ".png": true, ".webp": true}

// IsImage reports cover-art image files.
func IsImage(name string) bool { return imageExt[strings.ToLower(filepath.Ext(name))] }

var strayExt = map[string]bool{".epub": true, ".pdf": true, ".mobi": true, ".azw3": true, ".azw": true, ".cbz": true}

// IsStray reports ebook and similar non-audio files that don't belong in an
// audiobook library.
func IsStray(name string) bool { return strayExt[strings.ToLower(filepath.Ext(name))] }

// SafeName makes one path component: no separators or characters Windows/SMB
// shares reject, no control characters, no leading/trailing dots or spaces,
// at most max bytes (cut on a character boundary).
func SafeName(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case strings.ContainsRune(`/\:*?"<>|`, r):
			return ' '
		case r < 32:
			return -1
		}
		return r
	}, s)
	s = strings.Trim(strings.Join(strings.Fields(s), " "), ". ")
	for len(s) > max {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:len(r)-1]))
	}
	if s == "" {
		s = "Untitled"
	}
	return s
}
