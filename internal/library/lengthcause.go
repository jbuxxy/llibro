package library

import (
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/jbuxxy/llibro/internal/work"
)

// Why a copy fits no Audible edition, worked out from its audio. Stored on
// the copy (length_cause, length_note) so Cleanup can say what's wrong and
// which choice fits.
const (
	CauseLanguage = "language" // another language's edition
	CauseChapters = "chapters" // matches Audible's chapters, then goes wrong
	CauseSpeed    = "speed"    // the audio was sped up or slowed down
	CauseShort    = "short"    // far shorter: abridged or missing parts
	CauseLong     = "long"     // far longer: doubled parts or extra books
	CauseOther    = "other"    // nothing obvious: likely an older or other recording
)

// Chapter is one chapter's span, in seconds.
type Chapter struct {
	Start, End float64
	Title      string
}

// Cause is what's likely wrong with a copy of the wrong length.
type Cause struct {
	Kind string
	Note string
}

// Speeds a copy is commonly re-encoded at (playback rate baked in).
var speeds = []float64{2, 1.75, 1.5, 1.3, 1.25, 1.2, 1.1, 0.9, 0.8, 0.75}

// lengthCause explains a copy of audioSec that fits none of the editions'
// runtimes (seconds). chapters are the copy's own; ref Audible's for the
// edition it's labelled as (either may be empty).
func lengthCause(audioSec int, runtimes []int, chapters, ref []Chapter) Cause {
	if lang, sample := chapterLanguage(chapters); lang != "" {
		return Cause{CauseLanguage, fmt.Sprintf("The chapter titles are in %s (“%s”): this is a translation, not the English edition.", lang, sample)}
	}
	if n, extra := chaptersMatchThenBreak(chapters, ref); n > 0 {
		more := "longer"
		if extra < 0 {
			more, extra = "shorter", -extra
		}
		return Cause{CauseChapters, fmt.Sprintf("The first %d chapters end exactly where Audible's do, then the file goes wrong and ends up %s %s. Part of the audio is missing, doubled or out of order.", n, hm(extra), more)}
	}
	for _, rt := range runtimes {
		if rt <= 0 {
			continue
		}
		ratio := float64(rt) / float64(audioSec) // the speed the copy plays at
		for _, s := range speeds {
			if math.Abs(ratio-s)/s <= 0.005 {
				how, plays := fmt.Sprintf("sped up to %s×", trimFloat(s)), "too fast"
				if s < 1 {
					how, plays = fmt.Sprintf("slowed down to %s×", trimFloat(s)), "too slowly"
				}
				return Cause{CauseSpeed, fmt.Sprintf("It's exactly %s× the length of Audible's %s: the audio was probably %s when it was copied, so it plays %s.", trimFloat(math.Round(100/ratio)/100), hm(rt), how, plays)}
			}
		}
	}
	closest := 0
	for _, rt := range runtimes {
		if rt > 0 && (closest == 0 || absInt(rt-audioSec) < absInt(closest-audioSec)) {
			closest = rt
		}
	}
	switch {
	case closest > 0 && audioSec*10 < closest*6:
		return Cause{CauseShort, fmt.Sprintf("Well under Audible's %s: probably abridged, or missing parts.", hm(closest))}
	case closest > 0 && audioSec*10 > closest*15:
		return Cause{CauseLong, fmt.Sprintf("Far longer than Audible's %s: probably doubled parts, or more than one book.", hm(closest))}
	}
	return Cause{CauseOther, "Nothing looks broken. It's probably an older recording Audible no longer sells, or another production. Keep it if the narrator is fine with you."}
}

// chaptersMatchThenBreak finds a copy whose first chapters end where
// Audible's do, then stop lining up: it returns how many matched and how much
// longer (or shorter, negative) the copy is overall. 0 when the chapters
// don't line up at all, or never break. Chapter ends are compared rather than
// lengths, since a copy often folds Audible's short part markers ("Level
// One") into the next chapter.
func chaptersMatchThenBreak(file, ref []Chapter) (matched, extraSec int) {
	if len(file) < 4 || len(ref) < 4 {
		return 0, 0
	}
	lines := func(end float64) bool {
		for _, r := range ref {
			if math.Abs(r.End-end) <= 20 {
				return true
			}
		}
		return false
	}
	n, missed := 0, 0
	for _, c := range file[:len(file)-1] { // the last chapter ends with the audio
		if lines(c.End) {
			n, missed = n+missed+1, 0 // one odd chapter in a run is fine
			continue
		}
		if missed++; missed == 2 {
			break
		}
	}
	if n < 3 || n >= len(file)-2 {
		return 0, 0
	}
	return n, int(file[len(file)-1].End - ref[len(ref)-1].End)
}

// Common words that mark a chapter list as another language. Words shared
// with English (in, a, die, over…) are left out.
var stopwords = map[string][]string{
	"Dutch":   {"het", "een", "van", "op", "niet", "ik", "zijn", "met", "voor", "naar", "uit", "ook", "dat", "wat", "hoofdstuk", "deel", "eerste", "gegevens"},
	"German":  {"der", "das", "und", "ein", "eine", "nicht", "mit", "von", "zu", "auf", "ist", "kapitel", "teil", "ich", "dem", "den"},
	"French":  {"le", "la", "les", "et", "un", "une", "des", "du", "pas", "pour", "avec", "chapitre", "partie", "je", "est"},
	"Spanish": {"el", "los", "las", "y", "una", "del", "por", "para", "con", "capítulo", "capitulo", "parte", "que", "es"},
	"Italian": {"il", "lo", "gli", "e", "una", "della", "del", "per", "con", "capitolo", "parte", "che", "non"},
}

var english = map[string]bool{
	"the": true, "of": true, "and": true, "to": true, "a": true, "in": true, "chapter": true, "part": true,
	"is": true, "it": true, "for": true, "with": true, "on": true, "you": true, "i": true, "my": true, "at": true,
}

// chapterLanguage names the language of a chapter list when it's clearly not
// English, with one title as an example.
func chapterLanguage(chapters []Chapter) (lang, sample string) {
	words := map[string]int{}
	en := 0
	for _, c := range chapters {
		for _, w := range strings.Fields(work.Normalize(c.Title)) {
			words[w]++
			if english[w] {
				en++
			}
		}
	}
	best, bestN := "", 0
	for l, ws := range stopwords {
		n := 0
		for _, w := range ws {
			n += words[w]
		}
		if n > bestN {
			best, bestN = l, n
		}
	}
	if bestN < 3 || bestN <= en*2 {
		return "", ""
	}
	// An example title that holds one of the language's words.
	for _, c := range chapters {
		for _, w := range strings.Fields(work.Normalize(c.Title)) {
			if slices.Contains(stopwords[best], w) {
				return best, strings.Join(strings.Fields(strings.ReplaceAll(c.Title, "_", " ")), " ")
			}
		}
	}
	return best, ""
}

func hm(sec int) string {
	m := (sec + 30) / 60
	return fmt.Sprintf("%d h %02d m", m/60, m%60)
}

func trimFloat(f float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.2f", f), "0"), ".")
}
