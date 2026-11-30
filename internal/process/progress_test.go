package process

import (
	"errors"
	"strings"
	"testing"
)

func TestDamagedMessage(t *testing.T) {
	stderr := "[aac @ 0x1] Reserved bit set.\n[aist#0:0/aac @ 0x2] [dec:aac @ 0x3] Error submitting packet to decoder: Invalid data found when processing input\n"
	if !damaged(stderr) || damaged("Error opening output file /x: Permission denied") {
		t.Fatal("damaged() misjudged")
	}
	err := damagedError(400.9)
	if !errors.Is(err, ErrDamaged) || !strings.Contains(err.Error(), "from about 0:06:40 on") {
		t.Fatalf("%v", err)
	}
}
