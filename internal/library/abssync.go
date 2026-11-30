package library

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/jbuxxy/llibro/internal/abs"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/work"
)

// SyncABS records every Audiobookshelf book item as a library copy and drops
// records of items ABS no longer has.
func (s *Scanner) SyncABS(ctx context.Context, c *abs.Client) (ScanResult, error) {
	start := time.Now()
	stamp := start.UTC().Format(time.RFC3339Nano)
	libs, err := c.BookLibraries(ctx)
	if err != nil {
		return ScanResult{}, err
	}
	n := 0
	seenBooks := map[int64]bool{}
	for _, lib := range libs {
		items, err := c.Items(ctx, lib.ID)
		if err != nil {
			return ScanResult{}, err
		}
		for _, it := range items {
			if it.Missing || it.Invalid {
				continue // files gone: not a copy we have
			}
			rec := RecordFromABS(it)
			var bookID *int64
			if id, err := s.Books.Resolve(ctx, rec); err == nil {
				bookID = &id
				seenBooks[id] = true
			}
			author := ""
			if len(rec.Item.Authors) > 0 {
				author = rec.Item.Authors[0]
			}
			_, err := s.DB.Exec(ctx, `INSERT INTO library_items
				(source, ref, book_id, title, author, asin, isbn, audio_files, audio_bytes, audio_formats, duration_sec, narrator, rel_path, scanned_at)
				VALUES ('abs', ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, ?)
				ON CONFLICT (source, ref) DO UPDATE SET
					book_id = excluded.book_id, title = excluded.title, author = excluded.author,
					asin = excluded.asin, isbn = excluded.isbn, audio_files = excluded.audio_files,
					audio_bytes = excluded.audio_bytes, duration_sec = excluded.duration_sec, narrator = excluded.narrator, rel_path = excluded.rel_path,
					scanned_at = excluded.scanned_at`,
				it.ID, bookID, rec.Item.Title, author, rec.ASIN, rec.ISBN,
				it.Media.NumAudioFiles, it.Media.Size, rec.DurationSec, firstName(it.Media.Metadata.NarratorName), it.RelPath, stamp)
			if err != nil {
				return ScanResult{}, err
			}
			n++
		}
	}
	res, err := s.DB.Exec(ctx, "DELETE FROM library_items WHERE source = 'abs' AND scanned_at <> ?", stamp)
	if err != nil {
		return ScanResult{}, err
	}
	removed, _ := res.RowsAffected()
	out := ScanResult{Folders: n, Removed: int(removed), Books: len(seenBooks), Ms: int(time.Since(start).Milliseconds())}
	s.Log.Info("audiobookshelf synced", "items", n, "books", out.Books, "removed", out.Removed, "ms", out.Ms)
	return out, nil
}

// RecordFromABS turns an ABS item into a book record.
func RecordFromABS(it abs.Item) books.Record {
	m := it.Media.Metadata
	item := work.Item{Title: m.Title, Subtitle: m.Subtitle, Abridged: m.Abridged}
	for _, a := range strings.Split(m.AuthorName, ",") {
		if a = strings.TrimSpace(a); a != "" {
			item.Authors = append(item.Authors, a)
		}
	}
	for _, s := range strings.Split(m.SeriesName, ",") {
		if s = strings.TrimSpace(s); s != "" {
			item.Series = append(item.Series, work.ParseSeries(s))
		}
	}
	return books.Record{Item: item, ASIN: m.ASIN, ISBN: m.ISBN, DurationSec: int(math.Round(it.Media.Duration))}
}

// firstName is the first of a comma-separated list of names.
func firstName(list string) string {
	first, _, _ := strings.Cut(list, ",")
	return strings.TrimSpace(first)
}
