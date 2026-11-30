package files

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Sidecar is Audiobookshelf's metadata.json, the one definition llibro reads
// (library scan, clean-up) and writes (imports, merges).
type Sidecar struct {
	Title         string           `json:"title"`
	Subtitle      string           `json:"subtitle,omitempty"`
	Authors       []string         `json:"authors"`
	Narrators     []string         `json:"narrators"`
	Series        []string         `json:"series"` // "Name #N"
	Genres        []string         `json:"genres"`
	PublishedYear string           `json:"publishedYear,omitempty"`
	PublishedDate string           `json:"publishedDate,omitempty"`
	Publisher     string           `json:"publisher,omitempty"`
	Description   string           `json:"description,omitempty"`
	ISBN          string           `json:"isbn,omitempty"`
	ASIN          string           `json:"asin,omitempty"`
	Language      string           `json:"language,omitempty"`
	Explicit      bool             `json:"explicit"`
	Abridged      bool             `json:"abridged"`
	Chapters      []SidecarChapter `json:"chapters"`
}

type SidecarChapter struct {
	ID    int     `json:"id"`
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Title string  `json:"title"`
}

// ReadSidecar reads dir/metadata.json: the typed fields, plus every field as
// written (so a rewrite keeps ones llibro doesn't know, like ABS "tags").
func ReadSidecar(dir string) (Sidecar, map[string]any, error) {
	var sc Sidecar
	b, err := os.ReadFile(filepath.Join(dir, "metadata.json"))
	if err != nil {
		return sc, nil, err
	}
	if err := json.Unmarshal(b, &sc); err != nil {
		return sc, nil, err
	}
	var raw map[string]any
	json.Unmarshal(b, &raw)
	return sc, raw, nil
}

// Round3 keeps chapter times to the millisecond.
func Round3(f float64) float64 { return float64(int64(f*1000+0.5)) / 1000 }
