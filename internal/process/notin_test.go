package process

import (
	"strings"
	"testing"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/requests"
)

func TestNotInCollection(t *testing.T) {
	r := requests.Request{Title: "Ender's Game", ASIN: "B002V5A12Y", RuntimeMin: 717}
	seg := func(title string, min float64) Segment {
		return Segment{Start: 0, End: min * 60, Book: Candidate{Product: audible.Product{Title: title, ASIN: "X"}}}
	}
	got := notInCollection(r, []Segment{seg("Speaker for the Dead", 900), seg("Ender's Game", 671)}).Error()
	if !strings.Contains(got, "11h 11m long") || !strings.Contains(got, "11h 57m") {
		t.Errorf("other edition: %q", got)
	}
	got = notInCollection(r, []Segment{seg("Speaker for the Dead", 900), seg("Xenocide", 1300)}).Error()
	if !strings.Contains(got, "isn't one of the 2 books") {
		t.Errorf("missing book: %q", got)
	}
}
