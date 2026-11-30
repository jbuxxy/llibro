package indexer

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jbuxxy/llibro/internal/work"
)

// Target is the book a release must match.
type Target struct {
	Title      string
	Subtitle   string
	Authors    []string
	Series     []work.Series
	RuntimeMin int
	Language   string // "english", …
	Abridged   bool
	Narrators  []string
	// NeedNarrator: only releases naming the narrator qualify (a request
	// for a specific version of a book you already have).
	NeedNarrator bool
	// Have are the copies of the book already in the library: a release
	// that names one of their narrators, or is their length, is one of them.
	Have []Held
}

// Held is one copy of the book already in the library.
type Held struct {
	Narrator   string
	RuntimeMin int
}

// Verdict is how a release fits the target. Reject is empty when it's usable.
type Verdict struct {
	Release
	Score  int    `json:"score"`
	Reject string `json:"reject,omitempty"`
	Format string `json:"format"` // m4b | m4a | mp3 | flac | ""
	Kbps   int    `json:"kbps,omitempty"`
	// Collection: several books in one release. Usable (llibro splits it
	// on import) but ranked below any single-book release.
	Collection bool `json:"collection,omitempty"`
	// Note says how a usable release was judged when it isn't plain: the
	// narrator confirmed by its length, or left to check after download.
	Note string `json:"note,omitempty"`
	// Minutes is the release's length when its name gives it away (a stated
	// running time, or size at a stated bitrate); 0 = unknown.
	Minutes int `json:"minutes,omitempty"`
}

var (
	reStatedKbps = regexp.MustCompile(`(\d{2,3})\s?kbps`)
	// A running time in the name: "10h 35m", "10 hrs 35 mins", "10:35:12".
	reHoursMins = regexp.MustCompile(`\b(\d{1,2})\s?(?:h|hrs?|hours?)\.?\s?(\d{1,2})\s?(?:m|mins?|minutes?)\b`)
	// A narrator named in the release: "read by X", "narrated by X", or a
	// person's name alone in brackets: "(Rob Inglis)".
	reReadBy    = regexp.MustCompile(`(?i)\b(?:read|narrated|performed)\s+by\s+([\p{L}.' -]{3,40}?)(?:\s*[\])\-–,|]|$)`)
	reBracketed = regexp.MustCompile(`[(\[]\s*(\p{Lu}[\p{L}.'-]+(?:\s+\p{Lu}[\p{L}.'-]+){1,2})\s*[)\]]`)
	reClock     = regexp.MustCompile(`\b(\d{1,2}):([0-5]\d):[0-5]\d\b`)
	// Several books in one release: "Trilogy", "Box Set", "Books 1-3",
	// "Vol. 1-4", or two titles joined with "+".
	reBundle    = regexp.MustCompile(`\b(trilogy|tetralogy|quadrilogy|collection|box ?set|boxset|omnibus|anthology|complete (series|saga|works)|books? \d+ ?(-|–|to|&) ?\d+|vols?\.? ?\d+ ?(-|–|to) ?\d+)\b| \+ `)
	reNumbered  = regexp.MustCompile(`(?:\b(?:book|bk|vol|volume|no|number)\.?\s*|#)(\d{1,3}(?:\.\d)?)\b`)
	reEbookWord = regexp.MustCompile(`\b(epub|pdf|mobi|azw3?|ebook|e-book|kindle)\b`)
	reAudioWord = regexp.MustCompile(`\b(mp3|m4b|m4a|aac|flac|ogg|opus|audiobook|audio book|unabridged|narrated|read by)\b`)
	langWords   = map[string]*regexp.Regexp{
		"german":  regexp.MustCompile(`\b(german|deutsch|ger)\b|hörbuch|horbuch`),
		"french":  regexp.MustCompile(`\b(french|francais|vf|fre)\b|livre audio`),
		"spanish": regexp.MustCompile(`\b(spanish|espanol|castellano|spa)\b|audiolibro`),
		"italian": regexp.MustCompile(`\b(italian|italiano|ita)\b|audiolibro`),
		"dutch":   regexp.MustCompile(`\b(dutch|nederlands|luisterboek)\b`),
	}
	reGermanWords = regexp.MustCompile(`\b(der|die|das|des|dem|den|und|ein|eine)\b`)
	stop          = map[string]bool{"the": true, "a": true, "an": true, "of": true, "and": true, "to": true, "in": true, "on": true}
)

// Evaluate scores one release for the target.
// Evaluate scores one release for the target.
func Evaluate(t Target, r Release) Verdict { return newMatcher(t).evaluate(r) }

// matcher holds everything about the target that every release is compared
// against, worked out once per search instead of once per release.
type matcher struct {
	t       Target
	core    string
	tokens  []string
	need    int
	surname string
	series  []string // normalized series names
	want    string   // wanted book number in its series
	wantEd  string
	lang    string
	readers []string // narrators' surnames, normalized
}

func newMatcher(t Target) *matcher {
	m := &matcher{t: t}
	core, num := work.TitleKey(t.Title, t.Subtitle)
	m.core = core
	m.tokens = significant(core)
	if len(m.tokens) == 0 {
		m.tokens = strings.Fields(core)
	}
	m.need = int(math.Ceil(float64(len(m.tokens)) * 0.85))
	m.surname = lastWord(work.PrimaryAuthor(t.Authors))
	for _, s := range t.Series {
		if n := work.Normalize(work.StripBrackets(s.Name)); n != "" {
			m.series = append(m.series, n)
		}
	}
	// "Harry Potter 1-7 - Jim Dale" is this series even when Audible files
	// it under another name.
	if lead := work.Normalize(titleLead(t.Title)); lead != "" && !slices.Contains(m.series, lead) {
		m.series = append(m.series, lead)
	}
	m.want = num
	for _, s := range t.Series {
		if s.Sequence != "" {
			m.want = work.NormSeq(s.Sequence)
			break
		}
	}
	m.wantEd = work.Edition(work.Item{Title: t.Title, Subtitle: t.Subtitle, Series: t.Series, Abridged: t.Abridged})
	for _, n := range t.Narrators {
		if s := lastWord(work.Normalize(n)); s != "" {
			m.readers = append(m.readers, s)
		}
	}
	m.lang = strings.ToLower(t.Language)
	if m.lang == "" {
		m.lang = "english"
	}
	return m
}

// unescape undoes indexers' backslash-escaping (The Pirate Bay sends
// "Sorcerer\'s Stone"), which otherwise splits words when matching.
var unescape = strings.NewReplacer(`\'`, "'", `\"`, `"`, `\&`, "&")

func (m *matcher) evaluate(r Release) Verdict {
	t := m.t
	r.Title = unescape.Replace(r.Title)
	v := Verdict{Release: r}
	low := strings.ToLower(r.Title)
	norm := " " + work.Normalize(r.Title) + " "
	v.Format = format(low)

	reject := func(why string) Verdict { v.Reject = why; return v }

	// Several books in one release (unless a collection is what was asked for).
	collection := reBundle.MatchString(low) && !reBundle.MatchString(" "+strings.ToLower(t.Title+" "+t.Subtitle)+" ")
	namedCollection := collection // says so in its name, not just big

	// Must be the right book; a collection may be named for its series
	// instead ("The Lord of the Rings Trilogy" for The Two Towers).
	found := 0
	for _, tok := range m.tokens {
		if strings.Contains(norm, " "+tok+" ") {
			found++
		}
	}
	hasAuthor := m.surname != "" && strings.Contains(norm, " "+m.surname+" ")
	hasSeries := slices.ContainsFunc(m.series, func(n string) bool { return strings.Contains(norm, " "+n+" ") })
	hasReader := slices.ContainsFunc(m.readers, func(s string) bool { return strings.Contains(norm, " "+s+" ") })
	// The series named with its author or narrator.
	seriesBy := hasSeries && (hasAuthor || hasReader)
	// Named for the series and author but not the book, and far bigger
	// than one book (3x its length at ~96 kbps): the series in one release
	// ("The Lord of the Rings - Andy Serkis", 4 GB). Less than that is more
	// likely another single book of the series ("Harry Potter and the
	// Deathly Hallows - Stephen Fry", 1 GB, when Book 1 is wanted).
	if found < m.need && seriesBy && t.RuntimeMin > 0 && r.Size > int64(float64(t.RuntimeMin*60)*96000/8*3) {
		collection = true
	}
	if found < m.need && !(collection && seriesBy) {
		return reject("title doesn't match")
	}
	// No author or series: still the book when its narrator is named, or
	// when a title of three or more significant words is all there ("Harry
	// Potter and the Sorcerers Stone Audio Book"). A short or common title
	// alone could be anyone's.
	distinctive := len(m.tokens) >= 3 && found == len(m.tokens)
	if !hasAuthor && !hasSeries && !hasReader && !distinctive {
		return reject("author not in the release name")
	}

	// The right book in a series: "Book 2" when we want book 3 is wrong.
	if m.want != "" {
		// A name that says it's a set ("Books 1-7") can hold this book; one
		// that names another book ("[V0] Book 7 - …") can't, however big.
		if got := numbersIn(low, m.core); len(got) > 0 && !slices.Contains(got, m.want) && !namedCollection {
			return reject(fmt.Sprintf("a different book in the series (%s)", strings.Join(got, ", ")))
		}
	}

	// The narration: required for a version request, preferred otherwise.
	// Release names often leave the narrator out, so without it the length
	// decides: from the name when it gives one away, else after download.
	// (A collection's length is several books': it says nothing here.)
	if !collection {
		v.Minutes = statedMinutes(low, r.Size)
	}
	lengthFits := fits(v.Minutes, t.RuntimeMin)
	unsure := false
	if m.t.NeedNarrator && len(m.readers) > 0 && !hasReader {
		for _, h := range m.t.Have {
			if s := lastWord(work.Normalize(h.Narrator)); s != "" && strings.Contains(norm, " "+s+" ") {
				return reject(fmt.Sprintf("names %s: the version you already have", h.Narrator))
			}
		}
		if who := m.namedReader(r.Title); who != "" {
			return reject(fmt.Sprintf("read by %s, not the narrator you asked for", who))
		}
		switch {
		case lengthFits:
			v.Note = fmt.Sprintf("Narrator not named, but its length (%s) fits the version you asked for", hm(v.Minutes))
		case v.Minutes > 0 && slices.ContainsFunc(m.t.Have, func(h Held) bool { return fits(v.Minutes, h.RuntimeMin) }):
			return reject(fmt.Sprintf("its length (%s) is the version you already have", hm(v.Minutes)))
		case v.Minutes > 0 && t.RuntimeMin > 0:
			return reject(fmt.Sprintf("its length (%s) isn't the version you asked for (%s)", hm(v.Minutes), hm(t.RuntimeMin)))
		default:
			unsure = true
			v.Note = "Narrator not named: Llibro checks its length once it's downloaded, and tries another release if it's the wrong one"
		}
	}

	v.Collection = collection

	// Not an ebook, the same production, the right language.
	if reEbookWord.MatchString(low) && !reAudioWord.MatchString(low) {
		return reject("ebook, not audio")
	}
	if len(r.Categories) > 0 && !slices.ContainsFunc(r.Categories, func(c int) bool { return c == 3030 || c == 3000 || c >= 100000 }) &&
		slices.ContainsFunc(r.Categories, func(c int) bool { return c >= 7000 && c < 8000 }) {
		return reject("ebook category")
	}
	switch {
	case work.IsFullCast(low) && m.wantEd != "fullcast":
		return reject("full-cast production, not the narration you asked for")
	case work.IsDrama(low) && m.wantEd != "drama":
		return reject("dramatization")
	case work.IsAbridged(low) && m.wantEd != "abridged":
		return reject("abridged")
	case m.wantEd == "fullcast" && !work.IsFullCast(low):
		return reject("not the full-cast edition")
	}
	// German titles without a language tag: several German articles.
	if m.lang != "german" && len(reGermanWords.FindAllString(" "+low+" ", -1)) >= 2 {
		return reject("german edition")
	}
	for l, re := range langWords {
		if l != m.lang && re.MatchString(low) {
			return reject(l + " edition")
		}
	}

	// Big enough to hold the whole book.
	if t.RuntimeMin > 0 && r.Size > 0 {
		v.Kbps = int(float64(r.Size) * 8 / 1000 / float64(t.RuntimeMin*60))
		if m := reStatedKbps.FindStringSubmatch(low); m != nil {
			stated, _ := strconv.Atoi(m[1])
			switch {
			case stated > 0 && float64(v.Kbps) < float64(stated)*0.8:
				return reject(fmt.Sprintf("incomplete: says %d kbps, size fits %d", stated, v.Kbps))
			case stated > 0 && float64(v.Kbps) > float64(stated)*1.8 && !collection:
				// Far more audio than one book at the stated bitrate.
				return reject(fmt.Sprintf("too large for one book: says %d kbps, size fits %d", stated, v.Kbps))
			}
		}
		switch {
		case v.Kbps < 24:
			return reject(fmt.Sprintf("too small for a %s book (%d kbps)", hours(t.RuntimeMin), v.Kbps))
		case v.Kbps > 2000:
			return reject("far too large: probably not this book")
		}
	}
	if r.Protocol == "torrent" && r.Seeders == 0 {
		return reject("no seeders")
	}

	// Preference among good matches.
	v.Score = map[string]int{"m4b": 30, "m4a": 25, "mp3": 15, "flac": 8}[v.Format]
	if v.Format == "" {
		v.Score = 10
	}
	switch {
	case v.Kbps >= 48 && v.Kbps <= 192:
		v.Score += 10
	case v.Kbps >= 24 && v.Kbps < 48:
		v.Score += 3
	case v.Kbps > 400:
		v.Score -= 5
	}
	if r.Protocol == "usenet" {
		v.Score += 12 // no seeders to wait on
	} else {
		switch {
		case r.Seeders >= 20:
			v.Score += 12
		case r.Seeders >= 5:
			v.Score += 8
		case r.Seeders >= 2:
			v.Score += 4
		}
	}
	if hasAuthor && hasSeries {
		v.Score += 2
	}
	// Identity first, in tiers 100 points apart: a release shown to be the
	// recording asked for (narrator named and length fitting, then either)
	// outranks any less certain one, whatever its format, bitrate, seeders
	// or indexer: those only order releases within a tier.
	tier := 2 // nothing known either way
	switch {
	case hasReader && lengthFits:
		tier = 4
		v.Note = fmt.Sprintf("Narrator named and its length (%s) fits", hm(v.Minutes))
	case hasReader:
		tier = 3
	case lengthFits:
		tier = 3
		if v.Note == "" {
			v.Note = fmt.Sprintf("Its length (%s) fits the version you asked for", hm(v.Minutes))
		}
	case unsure:
		tier = 1 // might be the version you already have
	case v.Minutes > 0 && t.RuntimeMin > 0:
		// Another edition's length (a version request already rejected it).
		tier = 0
		v.Note = fmt.Sprintf("Its length (%s) is another edition's: you asked for %s", hm(v.Minutes), hm(t.RuntimeMin))
	}
	v.Score += tier * 100
	if r.Protocol == "torrent" && r.Size == 0 {
		v.Score -= 10 // can't tell whether it's complete
	}
	if r.NoPeers {
		v.Score -= 30
	}
	if collection {
		v.Score -= 40 // only when no single-book release will do
	}
	// Indexer priority (lower is preferred): AudioBookBay at 1 vs the default
	// 25 is worth about as much as a better format.
	v.Score += max(0, (50-r.Priority)/2)
	return v
}

func format(low string) string {
	switch {
	case strings.Contains(low, "m4b"):
		return "m4b"
	case strings.Contains(low, "m4a") || reAAC.MatchString(low):
		return "m4a"
	case strings.Contains(low, "mp3"):
		return "mp3"
	case strings.Contains(low, "flac"):
		return "flac"
	}
	return ""
}

// numbersIn finds "Book 2", "#2", "Vol. 2" and a number right after the
// title ("He Who Fights with Monsters 12").
func numbersIn(low, core string) []string {
	var out []string
	for _, m := range reNumbered.FindAllStringSubmatch(low, -1) {
		out = append(out, work.NormSeq(m[1]))
	}
	norm := work.Normalize(low)
	if i := strings.Index(norm, core+" "); core != "" && i >= 0 {
		rest := strings.Fields(norm[i+len(core):])
		if len(rest) > 0 {
			if _, err := strconv.Atoi(rest[0]); err == nil && len(rest[0]) <= 3 {
				out = append(out, work.NormSeq(rest[0]))
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func significant(core string) []string {
	var out []string
	for _, w := range strings.Fields(core) {
		if !stop[w] {
			out = append(out, w)
		}
	}
	return out
}

func lastWord(s string) string {
	f := strings.Fields(s)
	if len(f) == 0 {
		return ""
	}
	return f[len(f)-1]
}

var reAAC = regexp.MustCompile(`\baac\b`)

func hours(min int) string {
	if min < 90 {
		return fmt.Sprintf("%d-minute", min)
	}
	return fmt.Sprintf("%d-hour", (min+30)/60)
}

// statedMinutes is a release's length when its name gives it away: a running
// time ("10h 35m", "10:35:12"), or its size at a stated bitrate. 0 = unknown.
func statedMinutes(low string, size int64) int {
	if m := reHoursMins.FindStringSubmatch(low); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		return h*60 + mi
	}
	if m := reClock.FindStringSubmatch(low); m != nil {
		h, _ := strconv.Atoi(m[1])
		mi, _ := strconv.Atoi(m[2])
		if h > 0 {
			return h*60 + mi
		}
	}
	if m := reStatedKbps.FindStringSubmatch(low); m != nil && size > 0 {
		if kbps, _ := strconv.Atoi(m[1]); kbps > 0 {
			return int(float64(size) * 8 / (float64(kbps) * 1000) / 60)
		}
	}
	return 0
}

// fits: one recording's length, within 4% or 10 minutes (size estimates
// carry some overhead; narrations of one book usually differ by more).
func fits(got, want int) bool {
	if got <= 0 || want <= 0 {
		return false
	}
	d := got - want
	if d < 0 {
		d = -d
	}
	return d <= max(want*4/100, 10)
}

// namedReader is the narrator a release names, when it names one: "read by
// X", or a two- or three-word name alone in brackets that isn't the
// author, the title, the series or a format note.
func (m *matcher) namedReader(title string) string {
	if g := reReadBy.FindStringSubmatch(title); g != nil {
		return strings.TrimSpace(g[1])
	}
	for _, g := range reBracketed.FindAllStringSubmatch(title, -1) {
		words := strings.Fields(work.Normalize(g[1]))
		person := len(words) >= 2
		for _, w := range words {
			if w == m.surname || slices.Contains(m.tokens, w) || stop[w] || reAudioWord.MatchString(w) ||
				slices.ContainsFunc(m.series, func(s string) bool { return strings.Contains(" "+s+" ", " "+w+" ") }) ||
				notName[w] {
				person = false
			}
		}
		if person {
			return g[1]
		}
	}
	return ""
}

// Bracketed words that aren't a person.
var notName = map[string]bool{
	"unabridged": true, "abridged": true, "audiobook": true, "audio": true, "book": true, "edition": true, "retail": true,
	"complete": true, "series": true, "collection": true, "dramatized": true, "full": true, "cast": true, "english": true,
	"version": true, "remastered": true, "special": true, "anniversary": true, "original": true, "deluxe": true,
}

// hm writes minutes as "10h 35m".
func hm(min int) string { return fmt.Sprintf("%dh %02dm", min/60, min%60) }
