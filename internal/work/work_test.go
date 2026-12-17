package work

import (
	"fmt"
	"slices"
	"testing"
)

func shares(a, b []string) bool {
	for _, k := range a {
		if slices.Contains(b, k) {
			return true
		}
	}
	return false
}

// Real records from the library and Audible (2026-11-26).
func TestSameBook(t *testing.T) {
	cases := []struct {
		name string
		a, b Item
	}{
		{
			"two US editions of Close to Death (B0C91T72CM / B0C43NPGKD)",
			Item{Title: "Close to Death", Subtitle: "A Novel", Authors: []string{"Anthony Horowitz"}, Series: []Series{{"A Hawthorne and Horowitz Mystery", "5"}}},
			Item{Title: "Close to Death", Subtitle: "the Sunday Times bestseller and mind-bending murder mystery from the bestselling crime writer", Authors: []string{"Anthony Horowitz"}, Series: []Series{{"A Hawthorne and Horowitz Mystery", "5"}}},
		},
		{
			"folder name only vs Audible (A Line to Kill)",
			Item{Title: "A Line to Kill", Authors: []string{"Anthony Horowitz"}},
			Item{Title: "A Line to Kill: A Novel", Authors: []string{"Anthony Horowitz"}, Series: []Series{{"A Hawthorne and Horowitz Mystery", "3"}}},
		},
		{
			"pre-RMAB folder 'Book 1 Dungeon Crawler Carl' vs Audible",
			Item{Title: "Book 1 Dungeon Crawler Carl", Authors: []string{"Matt Dinniman"}},
			Item{Title: "Dungeon Crawler Carl", Subtitle: "Dungeon Crawler Carl, Book 1", Authors: []string{"Matt Dinniman"}, Series: []Series{{"Dungeon Crawler Carl", "1"}}},
		},
		{
			"HWFWM 11: Audible title vs folder name",
			Item{Title: "He Who Fights with Monsters 11: A LitRPG Adventure", Subtitle: "He Who Fights with Monsters, Book 11", Authors: []string{"Shirtaloon", "Travis Deverell"}},
			Item{Title: "He Who Fights with Monsters 11 A LitRPG Adventure", Authors: []string{"Shirtaloon"}},
		},
		{
			"Emma M. Lion with and without the colon",
			Item{Title: "The Unselected Journals of Emma M. Lion: Vol. 5", Authors: []string{"Beth Brower"}},
			Item{Title: "The Unselected Journals of Emma M. Lion Vol. 5", Authors: []string{"Beth Brower"}},
		},
		{
			"initials and curly apostrophes",
			Item{Title: "Harry Potter and the Sorcerer’s Stone", Authors: []string{"J.K. Rowling"}},
			Item{Title: "Harry Potter and the Sorcerer's Stone", Authors: []string{"J. K. Rowling"}},
		},
		{
			"translator credit ignored",
			Item{Title: "The Odyssey", Authors: []string{"Homer, Emily Wilson - translator"}},
			Item{Title: "The Odyssey", Authors: []string{"Homer"}},
		},
		{
			"Tolkien initials",
			Item{Title: "The Hobbit", Authors: []string{"J. R. R. Tolkien"}},
			Item{Title: "The Hobbit", Authors: []string{"J.R.R. Tolkien"}},
		},
		{
			"Audible's \"Series: Book\" title vs the book's own name",
			Item{Title: "How to Train Your Dragon: How to Be a Pirate", Authors: []string{"Cressida Cowell"}, Series: []Series{{"How to Train Your Dragon", "2"}}},
			Item{Title: "How to Be a Pirate", Authors: []string{"Cressida Cowell"}},
		},
		{
			"a full-cast production is a version of the book",
			Item{Title: "Harry Potter and the Deathly Hallows (Full-Cast Edition)", Authors: []string{"J.K. Rowling"}, Series: []Series{{"Harry Potter (Full-Cast Editions)", "7"}}},
			Item{Title: "Harry Potter and the Deathly Hallows, Book 7", Authors: []string{"J.K. Rowling"}, Series: []Series{{"Harry Potter", "7"}}},
		},
		{
			"so is an abridged one",
			Item{Title: "Timeline", Authors: []string{"Michael Crichton"}, Abridged: true},
			Item{Title: "Timeline", Authors: []string{"Michael Crichton"}},
		},
	}
	for _, c := range cases {
		ka, kb := Keys(c.a), Keys(c.b)
		if !shares(ka, kb) {
			t.Errorf("%s: should be the same book\n  a=%v\n  b=%v", c.name, ka, kb)
		}
	}
}

func TestDifferentBooks(t *testing.T) {
	cases := []struct {
		name string
		a, b Item
	}{
		{
			"Emma M. Lion Vol. 5 vs Vol. 8",
			Item{Title: "The Unselected Journals of Emma M. Lion: Vol. 5", Authors: []string{"Beth Brower"}, Series: []Series{{"The Unselected Journals of Emma M. Lion", "5"}}},
			Item{Title: "The Unselected Journals of Emma M. Lion Vol. 8", Authors: []string{"Beth Brower"}, Series: []Series{{"The Unselected Journals of Emma M. Lion", "8"}}},
		},
		{
			"HWFWM 10 vs 11",
			Item{Title: "He Who Fights with Monsters 10", Authors: []string{"Shirtaloon"}},
			Item{Title: "He Who Fights with Monsters 11: A LitRPG Adventure", Authors: []string{"Shirtaloon"}},
		},
		{
			"same title, different author",
			Item{Title: "Odyssey", Authors: []string{"Stephen Fry"}},
			Item{Title: "The Odyssey", Authors: []string{"Homer"}},
		},
		{
			"How to Train Your Dragon 1 vs 2 (Audible's \"Series: Book\" titles)",
			Item{Title: "How to Train Your Dragon", Authors: []string{"Cressida Cowell"}, Series: []Series{{"How to Train Your Dragon", "1"}}},
			Item{Title: "How to Train Your Dragon: How to Be a Pirate", Authors: []string{"Cressida Cowell"}, Series: []Series{{"How to Train Your Dragon", "2"}}},
		},
		{
			"How to Train Your Dragon 2 vs 3, no sequence",
			Item{Title: "How to Train Your Dragon: How to Be a Pirate", Authors: []string{"Cressida Cowell"}, Series: []Series{{"How to Train Your Dragon", ""}}},
			Item{Title: "A How to Train Your Dragon: A Hero's Guide to Deadly Dragons", Authors: []string{"Cressida Cowell"}, Series: []Series{{"How to Train Your Dragon", ""}}},
		},
		{
			"DCC book 1 vs book 2",
			Item{Title: "Dungeon Crawler Carl", Subtitle: "Dungeon Crawler Carl, Book 1", Authors: []string{"Matt Dinniman"}, Series: []Series{{"Dungeon Crawler Carl", "1"}}},
			Item{Title: "Carl's Doomsday Scenario", Subtitle: "Dungeon Crawler Carl, Book 2", Authors: []string{"Matt Dinniman"}, Series: []Series{{"Dungeon Crawler Carl", "2"}}},
		},
	}
	for _, c := range cases {
		ka, kb := Keys(c.a), Keys(c.b)
		if shares(ka, kb) {
			t.Errorf("%s: should be different books\n  a=%v\n  b=%v", c.name, ka, kb)
		}
	}
}

func TestTitleKey(t *testing.T) {
	for _, c := range []struct{ title, sub, core, num string }{
		{"1984", "", "1984", ""},
		{"Catch-22", "", "catch 22", ""},
		{"Ready Player Two", "", "ready player two", ""},
		{"The Thursday Murder Club", "", "thursday murder club", ""},
		{"Sunrise on the Reaping (The Hunger Games)", "", "sunrise on the reaping", ""},
		{"48 Laws of Power", "", "48 laws of power", ""},
	} {
		core, num := TitleKey(c.title, c.sub)
		if core != c.core || num != c.num {
			t.Errorf("TitleKey(%q) = %q,%q want %q,%q", c.title, core, num, c.core, c.num)
		}
	}
}

func TestNoKeysWithoutAuthorOrTitle(t *testing.T) {
	if k := Keys(Item{Title: "Holes"}); k != nil {
		t.Fatalf("no author: %v", k)
	}
	if k := Keys(Item{Authors: []string{"Louis Sachar"}}); k != nil {
		t.Fatalf("no title: %v", k)
	}
}

func TestParseSeries(t *testing.T) {
	if s := ParseSeries("Dungeon Crawler Carl #2"); s != (Series{"Dungeon Crawler Carl", "2"}) {
		t.Fatal(s)
	}
	if s := ParseSeries("Discworld"); s != (Series{"Discworld", ""}) {
		t.Fatal(s)
	}
}

func TestShortTitle(t *testing.T) {
	for _, c := range []struct{ in, series, want string }{
		{"He Who Fights with Monsters 11: A LitRPG Adventure", "He Who Fights with Monsters", "He Who Fights with Monsters 11"},
		{"The Correspondent: A Novel", "", "The Correspondent"},
		{"Sunrise on the Reaping (The Hunger Games)", "The Hunger Games", "Sunrise on the Reaping"},
		{"Harry Potter and the Goblet of Fire (Full-Cast Edition)", "Harry Potter (Full-Cast Editions)", "Harry Potter and the Goblet of Fire (Full-Cast Edition)"},
		{"The Unselected Journals of Emma M. Lion: Vol. 1", "The Unselected Journals of Emma M. Lion", "The Unselected Journals of Emma M. Lion: Vol. 1"},
		{"A Novel", "", "A Novel"},
	} {
		if got := ShortTitle(c.in, c.series); got != c.want {
			t.Errorf("ShortTitle(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	s, _ := MainSeries("The Final Empire", []Series{{Name: "The Cosmere"}, {Name: "Mistborn", Sequence: "1"}})
	if s.Name != "Mistborn" {
		t.Errorf("MainSeries picked %q", s.Name)
	}
	// Audible lists these in either order from book to book.
	s, _ = MainSeries("Harry Potter and the Sorcerer's Stone, Book 1", []Series{{Name: "Wizarding World Collection", Sequence: "1"}, {Name: "Harry Potter", Sequence: "1"}})
	if s.Name != "Harry Potter" {
		t.Errorf("MainSeries picked %q", s.Name)
	}
}

func TestWeakChapters(t *testing.T) {
	n := func(f string, k int) []string {
		var out []string
		for i := 1; i <= k; i++ {
			out = append(out, fmt.Sprintf(f, i))
		}
		return out
	}
	hour := 3600.0
	for _, c := range []struct {
		name   string
		titles []string
		total  float64
		want   bool
	}{
		{"none", nil, 10 * hour, true},
		{"one", []string{"Twilight"}, 10 * hour, true},
		{"discs", n("The Return Of The King - Disc %02d", 16), 18 * hour, true},
		{"numbers", n("%03d", 20), 15 * hour, true},
		{"file parts", n("The River of Doubt-%02d", 10), 12 * hour, true},
		{"four for 20 hours", n("Chapter %d", 4), 20 * hour, true},
		{"chapter numbers", n("Chapter %d", 24), 9 * hour, false},
		{"numbered names", n("Sol %d", 24), 9 * hour, false},
		{"titled parts", n("Dragon Teeth - Part %d", 7), 3 * hour, true},
		{"named", []string{"Opening Credits", "The Boy Who Lived", "The Vanishing Glass", "Letters from No One"}, 2 * hour, false},
		{"real parts", []string{"Opening Credits", "Part 1: Corazón", "Part 2: Dordogne", "Part 3: Castelgard", "Part 4: La Roque", "Part 5: Marcel"}, 4 * hour, false},
	} {
		if got := WeakChapters(c.titles, c.total); got != c.want {
			t.Errorf("%s: got %v", c.name, got)
		}
	}
}
