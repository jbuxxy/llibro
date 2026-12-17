// Package work decides when two audiobook records are the same book.
//
// A book (the work) is not an edition: one book can have several ASINs and
// ISBNs (US/UK releases, re-recordings, ISBN vs ASIN). RMAB keyed folders by
// edition and ended up with two copies of the same book. Here every record
// gets a small set of keys, and two records sharing any key are one book:
//
//	a:<author>|t:<title>[#n]|e:<edition>       always
//	a:<author>|s:<series>#<seq>|e:<edition>    for each series with a position
//
// <edition> is empty for a normal reading and set for productions that are
// genuinely different listens (full-cast, dramatized, abridged), so those
// never collapse into the plain narration.
package work

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// Item is what a record knows about its book.
type Item struct {
	Title    string
	Subtitle string
	Authors  []string
	Series   []Series
	Abridged bool
}

type Series struct {
	Name     string
	Sequence string // "5", "1.5"; empty if unknown
}

// Edition labels a production that is a different listen from the plain
// narration. Empty for ordinary unabridged readings.
func Edition(it Item) string {
	hay := strings.ToLower(it.Title + " " + it.Subtitle)
	for _, s := range it.Series {
		hay += " " + strings.ToLower(s.Name)
	}
	switch {
	case IsFullCast(hay):
		return "fullcast"
	case IsDrama(hay):
		return "drama"
	case it.Abridged || IsAbridged(hay):
		return "abridged"
	}
	return ""
}

// EditionLabel names an edition (from Edition) as a version of the book is
// named: "Full Cast", "Dramatized", "Abridged"; "" for a plain narration.
func EditionLabel(edition string) string {
	switch edition {
	case "fullcast":
		return "Full Cast"
	case "drama":
		return "Dramatized"
	case "abridged":
		return "Abridged"
	}
	return ""
}

// CopyEdition is the edition of one copy of a book, from its title and
// where it's kept ("Harry Potter (Full-Cast Editions)/…").
func CopyEdition(title, folder string) string {
	return Edition(Item{Title: title, Subtitle: folder})
}

// IsFullCast, IsDrama and IsAbridged spot production markers in lower-case
// text (titles, release names).
func IsFullCast(low string) bool { return reFullCast.MatchString(low) }
func IsDrama(low string) bool    { return reDrama.MatchString(low) }
func IsAbridged(low string) bool { return reAbridged.MatchString(low) }

var (
	reFullCast = regexp.MustCompile(`full[\s-]?cast`)
	reDrama    = regexp.MustCompile(`dramati[sz](ed|ation)|radio (drama|play)|bbc radio|audio drama`)
	reAbridged = regexp.MustCompile(`(^|[^n])\babridged\b`)
)

// Keys returns the identity keys for a record, most specific first. A record
// with no usable author or title returns nil (it can't be matched safely).
// A full-cast, dramatized or abridged production is a version of the book,
// like another narration, so the edition isn't part of the key. (Keys still
// end in "|e:", the form they were first stored in.)
func Keys(it Item) []string {
	author := PrimaryAuthor(it.Authors)
	title, num := TitleKey(it.Title, it.Subtitle)
	if t := seriesPrefixed(it); t != "" {
		title = t
	}
	if author == "" || title == "" {
		return nil
	}
	ed := "|e:"
	var keys []string
	for _, s := range it.Series {
		name := Normalize(stripBrackets(s.Name))
		seq := normSeq(s.Sequence)
		if name == "" || seq == "" {
			continue
		}
		keys = append(keys, "a:"+author+"|s:"+name+"#"+seq+ed)
	}
	t := "a:" + author + "|t:" + title
	if num != "" {
		t += "#" + num
	}
	keys = append(keys, t+ed)
	slices.Sort(keys)
	return slices.Compact(keys)
}

// seriesPrefixed is the title key of the book named after the colon in
// "Series: Book" ("How to Train Your Dragon: How to Be a Pirate"), "" for
// any other title. Before the colon is only the series' name, which every
// book in it shares: keyed by that, all the books were one. A volume number
// after the colon ("Emma M. Lion: Vol. 5") is left to TitleKey.
func seriesPrefixed(it Item) string {
	main, after, ok := strings.Cut(it.Title, ":")
	if !ok {
		return ""
	}
	if _, num := TitleKey(it.Title, it.Subtitle); num != "" {
		return ""
	}
	m := stripArticle(Normalize(stripBrackets(main)))
	for _, s := range it.Series {
		if stripArticle(Normalize(stripBrackets(s.Name))) == m {
			if core, num := TitleKey(after, ""); core != "" && num == "" {
				return core
			}
			return ""
		}
	}
	return ""
}

// PrimaryAuthor normalizes the first real author: translators, editors and
// other credits are dropped, and initials are joined so "J.K. Rowling",
// "J. K. Rowling" and "JK Rowling" agree.
func PrimaryAuthor(authors []string) string {
	for _, a := range authors {
		for _, part := range splitAuthors(a) {
			if reCredit.MatchString(strings.ToLower(part)) {
				continue
			}
			if n := normAuthor(part); n != "" {
				return n
			}
		}
	}
	return ""
}

var reCredit = regexp.MustCompile(`\b(translator|translated|editor|edited|foreword|introduction|illustrator|narrator|contributor|adaptation|adapted)\b`)

// splitAuthors splits "A, B & C" style strings (folder names, ABS authorName).
func splitAuthors(s string) []string {
	f := func(r rune) bool { return r == ',' || r == '&' || r == ';' }
	parts := strings.FieldsFunc(strings.ReplaceAll(s, " and ", ","), f)
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func normAuthor(s string) string {
	s = stripBrackets(s)
	words := strings.Fields(Normalize(s))
	// Join runs of single letters: "j k rowling" → "jk rowling",
	// "j r r tolkien" → "jrr tolkien" (and "jk rowling" is already joined).
	var out []string
	initials := false
	for _, w := range words {
		if len(w) == 1 && initials {
			out[len(out)-1] += w
			continue
		}
		out = append(out, w)
		initials = len(w) == 1
	}
	return strings.Join(out, " ")
}

// TitleKey reduces a title to its comparable core and pulls out a volume or
// book number, so "Emma M. Lion: Vol. 5", "Emma M. Lion Vol. 5" and
// "He Who Fights with Monsters 11: A LitRPG Adventure" (subtitle "…, Book 11")
// line up with how other sources name the same book.
func TitleKey(title, subtitle string) (core, num string) {
	t := strings.ToLower(stripBrackets(title))
	main, rest, _ := strings.Cut(t, ":")

	if n, stripped, ok := takeNumber(main); ok {
		num, main = n, stripped
	} else if n, _, ok := takeNumber(rest); ok {
		num = n
	} else if n, _, ok := takeNumber(strings.ToLower(subtitle)); ok {
		num = n
	}
	main = reFiller.ReplaceAllString(main, " ")
	core = stripArticle(Normalize(main))
	if core == "" { // the whole title was a number ("1984"): keep it as the title
		core, num = Normalize(t), ""
	}
	return core, num
}

var (
	// "Vol. 5", "Volume 5", "Book 11", "Part 2", "No. 3", "#4" anywhere.
	reVolume = regexp.MustCompile(`(?:\b(?:vol(?:ume)?|book|bk|part|no|number)\.?\s*|#)(\d+(?:\.\d+)?)\b`)
	// A bare number ending the main title: "He Who Fights with Monsters 11".
	reTrailingNum = regexp.MustCompile(`\s(\d{1,3}(?:\.\d+)?)\s*$`)
	// Marketing tails that some sources fold into the title.
	reFiller = regexp.MustCompile(`\b(a|an) (litrpg|gamelit|progression fantasy|portal fantasy) (adventure|novel|series)\b|\b(a novel|a thriller|a memoir|unabridged)\s*$`)
)

func takeNumber(s string) (num, without string, ok bool) {
	s = reFiller.ReplaceAllString(s, " ")
	if m := reVolume.FindStringSubmatchIndex(s); m != nil {
		return normSeq(s[m[2]:m[3]]), s[:m[0]] + " " + s[m[1]:], true
	}
	if m := reTrailingNum.FindStringSubmatchIndex(s); m != nil {
		before := strings.TrimSpace(s[:m[0]])
		// Keep numbers that are the title itself or follow a hyphen ("Catch-22").
		if before != "" && !strings.HasSuffix(before, "-") {
			return normSeq(s[m[2]:m[3]]), before, true
		}
	}
	return "", s, false
}

func stripArticle(s string) string {
	for _, a := range []string{"the ", "a ", "an "} {
		if strings.HasPrefix(s, a) && len(s) > len(a) {
			return s[len(a):]
		}
	}
	return s
}

// NormSeq turns "05", "5.0", "Book 5" into "5"; keeps "1.5".
func NormSeq(s string) string { return normSeq(s) }

func normSeq(s string) string {
	s = strings.TrimSpace(s)
	if m := reNum.FindString(s); m != "" {
		if f, err := strconv.ParseFloat(m, 64); err == nil {
			return strconv.FormatFloat(f, 'f', -1, 64)
		}
	}
	return ""
}

var reNum = regexp.MustCompile(`\d+(?:\.\d+)?`)

var reBrackets = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]|\{[^}]*\}`)

func stripBrackets(s string) string { return reBrackets.ReplaceAllString(s, " ") }

// StripBrackets removes (…), […] and {…} groups.
func StripBrackets(s string) string { return stripBrackets(s) }

// Normalize lowercases, removes accents, turns "&" into "and", drops
// apostrophes ("Carl's" → "carls") and collapses every other run of
// punctuation and spaces into one space.
func Normalize(s string) string {
	// A transform.Chain keeps state, so each call builds its own.
	foldMarks := transform.Chain(norm.NFKD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
	s, _, _ = transform.String(foldMarks, s)
	s = strings.ToLower(s)
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case r == '\'' || r == '’' || r == '‘' || r == '`':
			continue
		case r == '&':
			if b.Len() > 0 && !space {
				b.WriteByte(' ')
			}
			b.WriteString("and ")
			space = true
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			space = false
		default:
			if b.Len() > 0 && !space {
				b.WriteByte(' ')
				space = true
			}
		}
	}
	return strings.TrimSpace(b.String())
}

// ParseSeries reads "Name #5" (ABS metadata.json, RMAB) into a Series.
func ParseSeries(s string) Series {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "#"); i > 0 {
		return Series{Name: strings.TrimSpace(s[:i]), Sequence: strings.TrimSpace(s[i+1:])}
	}
	return Series{Name: s}
}

// reTitleTail is marketing text after a title: ": A LitRPG Adventure",
// ": A Novel".
var reTitleTail = regexp.MustCompile(`(?i)\s*[:\-–—]?\s*\b(?:an? (?:litrpg|gamelit|progression fantasy|portal fantasy) (?:adventure|novel|series)|a novel|a thriller|a memoir)\s*$`)

// ShortTitle is a title for folder and file names: without marketing tails
// (": A LitRPG Adventure"), "(Unabridged)", or a trailing "(Series Name)".
func ShortTitle(title, series string) string {
	t := strings.TrimSpace(title)
	t = strings.TrimSpace(regexp.MustCompile(`(?i)\s*[(\[]unabridged[)\]]\s*$`).ReplaceAllString(t, ""))
	if series != "" {
		for _, suffix := range []string{"(" + series + ")", "[" + series + "]"} {
			if len(t) > len(suffix) && strings.EqualFold(t[len(t)-len(suffix):], suffix) {
				t = strings.TrimSpace(t[:len(t)-len(suffix)])
			}
		}
	}
	if short := strings.TrimSpace(reTitleTail.ReplaceAllString(t, "")); short != "" {
		t = short
	}
	return t
}

// MainSeries picks the series a book is filed under: one that numbers it
// ("Mistborn" #1 over the unnumbered "The Cosmere"), preferring a series
// the title names ("Harry Potter" over "Wizarding World Collection" for
// "Harry Potter and the Goblet of Fire", whatever order Audible lists them
// in), then the first.
func MainSeries(title string, series []Series) (Series, bool) {
	t := " " + Normalize(title) + " "
	named := func(s Series) bool {
		n := stripArticle(Normalize(s.Name))
		return n != "" && strings.Contains(t, " "+n+" ")
	}
	for _, want := range []func(Series) bool{
		func(s Series) bool { return normSeq(s.Sequence) != "" && named(s) },
		func(s Series) bool { return normSeq(s.Sequence) != "" },
		named,
		func(Series) bool { return true },
	} {
		for _, s := range series {
			if s.Name != "" && want(s) {
				return s, true
			}
		}
	}
	return Series{}, false
}

// Placeholder chapter names: a bare number, "Track 3", "Disc 01", "CD2",
// "Part 07", "Book Title-03", "Book Title - Part 3".
var rePlaceholderChapter = regexp.MustCompile(`(?i)^(?:\d+|(?:track|disc|disk|cd|part)\s*\d+|.*?(?:[-_]\s*|\s(?:part|disc|disk|cd|track)\s*)\d{1,3})$`)

// WeakChapters reports whether a book's chapters are worth replacing:
// none (one chapter or fewer), mostly placeholder names, or so few that
// each runs over 45 minutes. "Chapter 1", "Chapter 2"… at real chapter
// breaks are fine: many books name them that way.
func WeakChapters(titles []string, totalSec float64) bool {
	if len(titles) < 2 {
		return true
	}
	if totalSec/float64(len(titles)) > 45*60 {
		return true
	}
	placeholder := 0
	for _, t := range titles {
		t = strings.TrimSpace(t)
		if rePlaceholderChapter.MatchString(t) && !strings.HasPrefix(strings.ToLower(t), "chapter") {
			placeholder++
		}
	}
	return placeholder*2 > len(titles)
}
