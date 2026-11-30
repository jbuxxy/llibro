package library

import (
	"context"

	"github.com/jbuxxy/llibro/internal/abs"
)

// PruneMissingABS removes Audiobookshelf items whose folder has gone (ABS
// marks them missing; a renamed folder comes back as a new item and the old
// one lingers). ABS can't repoint an item at a new path, and a stale item
// lets ABS recreate its old folder (a Quick Match saving a cover there).
//
// Only an item that is provably replaced goes: an item ABS has present
// right now holds the same book, and every user with progress on the old
// item has progress on a present copy too (CarryABSProgress, run first,
// moves it). The files are never touched. It returns the items removed
// (with apply false, the ones that would be).
func (s *Scanner) PruneMissingABS(ctx context.Context, c *abs.Client, apply bool) ([]abs.Item, error) {
	users, err := c.Users(ctx)
	if err != nil {
		return nil, err
	}
	// Who has listened to what.
	progress := map[string]map[string]bool{} // user → item IDs with progress
	for _, u := range users {
		m := map[string]bool{}
		for _, p := range u.Progress {
			if p.EpisodeID == "" && (p.CurrentTime > 0 || p.IsFinished) {
				m[p.LibraryItemID] = true
			}
		}
		progress[u.ID] = m
	}

	libs, err := c.BookLibraries(ctx)
	if err != nil {
		return nil, err
	}
	var removed []abs.Item
	for _, lib := range libs {
		items, err := c.Items(ctx, lib.ID)
		if err != nil {
			return removed, err
		}
		// Live items by book, from ABS right now: an item counts as
		// replaced only if its book is present in ABS at this moment. (With
		// the share offline, the replacements would be missing too.)
		live := map[int64][]string{}
		missing := 0
		for _, it := range items {
			if it.Missing {
				missing++
				continue
			}
			if it.Invalid {
				continue
			}
			if book, ok, err := s.Books.Lookup(ctx, RecordFromABS(it)); err == nil && ok {
				live[book] = append(live[book], it.ID)
			}
		}
		if missing == 0 || len(live) == 0 {
			if missing > 0 {
				s.Log.Warn("audiobookshelf: nothing in a library is present; not removing anything (is the share offline?)", "library", lib.Name, "missing", missing)
			}
			continue
		}
	items:
		for _, it := range items {
			if !it.Missing {
				continue
			}
			book, ok, err := s.Books.Lookup(ctx, RecordFromABS(it))
			if err != nil || !ok || len(live[book]) == 0 {
				continue // no live copy of this book: keep it
			}
			for _, mine := range progress {
				if !mine[it.ID] {
					continue
				}
				carried := false
				for _, l := range live[book] {
					carried = carried || mine[l]
				}
				if !carried {
					continue items // someone's progress lives only here
				}
			}
			if apply {
				if err := c.DeleteItem(ctx, it.ID); err != nil {
					s.Log.Warn("audiobookshelf: couldn't remove a missing item", "path", it.RelPath, "err", err)
					continue
				}
			}
			removed = append(removed, it)
		}
	}
	if apply && len(removed) > 0 {
		s.Log.Info("audiobookshelf: removed missing items replaced by renamed folders", "items", len(removed))
	}
	return removed, nil
}
