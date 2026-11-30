package discover

import (
	"context"
	"testing"

	"github.com/jbuxxy/llibro/internal/audible"
	"github.com/jbuxxy/llibro/internal/books"
	"github.com/jbuxxy/llibro/internal/store/storetest"
)

// Another edition or production of a book is the same item.
func TestItemKey(t *testing.T) {
	a := audible.Product{Title: "Harry Potter and the Sorcerer’s Stone (Full-Cast Edition)", Authors: []string{"J.K. Rowling"}}
	b := audible.Product{Title: "Harry Potter and the Sorcerer's Stone, Book 1", Authors: []string{"J. K. Rowling"}}
	c := audible.Product{Title: "Harry Potter and the Chamber of Secrets", Authors: []string{"J.K. Rowling"}}
	if itemKey(a) != itemKey(b) {
		t.Errorf("%q != %q", itemKey(a), itemKey(b))
	}
	if itemKey(a) == itemKey(c) {
		t.Error("different books share a key")
	}
}

func TestFilter(t *testing.T) {
	ctx := context.Background()
	db := storetest.DBs(t)["sqlite"]
	aud, _ := audible.New("us")
	s := &Service{DB: db, Books: &books.Store{DB: db}, Audible: aud}
	romance := []audible.Genre{{Name: "Romance", Level: 0}}
	p := func(title, author string) audible.Product {
		return audible.Product{ASIN: title, Title: title, Authors: []string{author}, Language: "english", ReleaseDate: "2020-01-01"}
	}
	in := []audible.Product{
		p("Owned Book", "A"),
		p("Fine One", "B"),
		func() audible.Product { x := p("Adult", "C"); x.Adult = true; return x }(),
		func() audible.Product { x := p("Spanish", "D"); x.Language = "spanish"; return x }(),
		func() audible.Product { x := p("Preorder", "E"); x.ReleaseDate = "2999-01-01"; return x }(),
		func() audible.Product { x := p("Kissing", "F"); x.Genres = romance; return x }(),
		p("Fine Two", "B"), p("Fine Three", "B"), // two per author
		p("Fine One", "B"), // repeat
	}
	taste := libTaste{titles: map[string]bool{titleKey("Owned Book", []string{"A"}): true}, genres: map[string]int{"Romance": 1}, books: 100}
	got := s.filter(ctx, map[int64]bool{}, taste)(in)
	var titles []string
	for _, x := range got {
		titles = append(titles, x.Title)
	}
	if len(titles) != 2 || titles[0] != "Fine One" || titles[1] != "Fine Two" {
		t.Fatalf("kept %v", titles)
	}
	// A library that reads romance gets it.
	taste.genres["Romance"] = 20
	if got := s.filter(ctx, map[int64]bool{}, taste)([]audible.Product{in[5]}); len(got) != 1 {
		t.Fatal("romance left out of a romance reader's shelves")
	}
}
