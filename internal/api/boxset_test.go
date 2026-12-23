package api

import "testing"

func TestIsBoxSet(t *testing.T) {
	for _, c := range []struct {
		title, seq string
		want       bool
	}{
		{"The Eye of the World", "1", false},
		{"New Spring", "0.5", false},
		{"Edgedancer", "2.5", false},
		{"Book 1984", "", false},
		{"The Collection", "4", false},
		{"The Lord of the Rings", "1-3", true},
		{"The Stormlight Archive, Books 1-3", "", true},
		{"The Expanse Boxed Set", "", true},
	} {
		if got := isBoxSet(c.title, c.seq); got != c.want {
			t.Errorf("%q %q: %v", c.title, c.seq, got)
		}
	}
}
