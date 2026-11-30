package library

import (
	"strings"
	"testing"
)

func chapters(lengths ...float64) []Chapter {
	var out []Chapter
	at := 0.0
	for i, l := range lengths {
		out = append(out, Chapter{Start: at, End: at + l, Title: "Chapter " + string(rune('A'+i))})
		at += l
	}
	return out
}

func TestLengthCause(t *testing.T) {
	min := func(h, m int) int { return (h*60 + m) * 60 }
	dutch := []Chapter{{0, 60, "Proloog"}, {60, 900, "Op het eerste gezicht"}, {900, 2000, "Een open boek"}, {2000, 3000, "Het fenomeen"}, {3000, 3100, "Producentgegevens"}}
	// Like Ready Player One: Audible's chapters (a short part marker folded
	// into the next one, a few seconds trimmed), then even slices.
	ref := chapters(1441, 16, 2337, 1607, 1416, 853, 1440, 1216, 1519, 1792)
	broken := []Chapter{{0, 1433, "Chapter 1"}, {1433, 3789, "Chapter 2"}, {3789, 5396, "Chapter 3"}, {5396, 6812, "Chapter 4"}, {6812, 7664, "Chapter 5"},
		{7664, 9235, "Chapter 6"}, {9235, 10806, "Chapter 7"}, {10806, 12377, "Chapter 8"}, {12377, 13948, "Chapter 9"}, {13948, 18000, "Chapter 10"}}
	for _, c := range []struct {
		name         string
		audio        int
		runtimes     []int
		mine, theirs []Chapter
		want         string
	}{
		{"Twilight in Dutch", min(14, 50), []int{min(12, 51)}, dutch, nil, CauseLanguage},
		{"Ready Player One, broken after chapter 5", 18000, []int{14000}, broken, ref, CauseChapters},
		{"chapters that line up all the way aren't broken", 13137, []int{8000}, ref, ref, CauseLong},
		{"The Final Empire at 1.25x", min(19, 45), []int{min(24, 39)}, nil, nil, CauseSpeed},
		{"Holes at 0.8x", min(5, 45), []int{min(4, 37)}, nil, nil, CauseSpeed},
		{"Jurassic Park at 1.1x", min(13, 47), []int{min(15, 10)}, nil, nil, CauseSpeed},
		{"abridged", min(4, 0), []int{min(12, 0)}, nil, nil, CauseShort},
		{"two books in one", min(25, 0), []int{min(12, 0)}, nil, nil, CauseLong},
		{"The Hunger Games, older recording", min(11, 11), []int{min(10, 35)}, chapters(4500, 4500, 4500, 4500), nil, CauseOther},
		{"English chapters aren't a language problem", min(11, 11), []int{min(10, 35)}, []Chapter{{0, 1, "The Reaping"}, {1, 2, "Part I: The Tributes"}, {2, 3, "In the Arena"}}, nil, CauseOther},
	} {
		got := lengthCause(c.audio, c.runtimes, c.mine, c.theirs)
		if got.Kind != c.want || got.Note == "" {
			t.Errorf("%s: got %+v, want %s", c.name, got, c.want)
		}
	}
	if got := lengthCause(18000, nil, broken, ref).Note; !strings.HasPrefix(got, "The first 5 chapters end exactly where Audible's do") {
		t.Errorf("chapters note: %s", got)
	}
	if got := lengthCause(1, nil, append(dutch, Chapter{3100, 3200, "Het_vervolg_van_het"}), nil).Note; !strings.Contains(got, "“Op het eerste gezicht”") {
		t.Errorf("language note: %s", got)
	}
	if got := lengthCause(min(19, 45), []int{min(24, 39)}, nil, nil).Note; got != "It's exactly 0.8× the length of Audible's 24 h 39 m: the audio was probably sped up to 1.25× when it was copied, so it plays too fast." {
		t.Errorf("speed note: %s", got)
	}
}
