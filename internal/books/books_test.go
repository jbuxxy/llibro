package books

import (
	"context"
	"sync"
	"testing"

	"github.com/jbuxxy/llibro/internal/store/storetest"
	"github.com/jbuxxy/llibro/internal/work"
)

func rec(title, author, asin, isbn string, series ...work.Series) Record {
	return Record{Item: work.Item{Title: title, Authors: []string{author}, Series: series}, ASIN: asin, ISBN: isbn}
}

func count(t *testing.T, s *Store, table string) int {
	t.Helper()
	var n int
	if err := s.DB.QueryRow(context.Background(), "SELECT count(*) FROM "+table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestResolveSameBookAcrossEditions(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db}
			hh5 := work.Series{Name: "A Hawthorne and Horowitz Mystery", Sequence: "5"}
			a, err := s.Resolve(ctx, rec("Close to Death", "Anthony Horowitz", "B0C91T72CM", "", hh5))
			if err != nil {
				t.Fatal(err)
			}
			b, err := s.Resolve(ctx, rec("Close to Death", "Anthony Horowitz", "B0C43NPGKD", "", hh5))
			if err != nil {
				t.Fatal(err)
			}
			if a != b {
				t.Fatalf("two editions became two books: %d, %d", a, b)
			}
			// A third record known only by an edition id still lands on it.
			c, err := s.Resolve(ctx, Record{ASIN: "B0C43NPGKD"})
			if err != nil || c != a {
				t.Fatalf("by ASIN only: %d, %v", c, err)
			}
			if n := count(t, s, "books"); n != 1 {
				t.Fatalf("books = %d", n)
			}
		})
	}
}

func TestResolveMergesBooksWhenLinked(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db}
			// Known only by ISBN folder token, then only by title: two books…
			x, _ := s.Resolve(ctx, Record{ISBN: "144346564X"})
			y, _ := s.Resolve(ctx, rec("A Line to Kill", "Anthony Horowitz", "", ""))
			if x == y {
				t.Fatal("unlinked records merged early")
			}
			// …until a record carries both: they become one.
			z, err := s.Resolve(ctx, rec("A Line to Kill: A Novel", "Anthony Horowitz", "", "144346564X"))
			if err != nil {
				t.Fatal(err)
			}
			if z != min(x, y) {
				t.Fatalf("merged into %d, want oldest %d", z, min(x, y))
			}
			if n := count(t, s, "books"); n != 1 {
				t.Fatalf("books = %d", n)
			}
			id, ok, _ := s.Lookup(ctx, Record{ISBN: "144346564X"})
			if !ok || id != z {
				t.Fatalf("lookup after merge: %d %v", id, ok)
			}
		})
	}
}

func TestDifferentBooksStayApart(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db}
			s5, _ := s.Resolve(ctx, rec("The Unselected Journals of Emma M. Lion: Vol. 5", "Beth Brower", "B0FF5ZVQ1T", ""))
			s8, _ := s.Resolve(ctx, rec("The Unselected Journals of Emma M. Lion Vol. 8", "Beth Brower", "B0FF5HKLY3", ""))
			if s5 == s8 {
				t.Fatal("Vol. 5 and Vol. 8 merged")
			}
		})
	}
}

// Many concurrent resolves of the same book must produce exactly one book.
func TestParallelResolveMakesOneBook(t *testing.T) {
	ctx := context.Background()
	for name, db := range storetest.DBs(t) {
		t.Run(name, func(t *testing.T) {
			s := &Store{DB: db}
			var wg sync.WaitGroup
			errs := make(chan error, 16)
			for i := range 16 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					asin := []string{"B0C91T72CM", "B0C43NPGKD"}[i%2]
					_, err := s.Resolve(ctx, rec("Close to Death", "Anthony Horowitz", asin, ""))
					errs <- err
				}()
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			if n := count(t, s, "books"); n != 1 {
				t.Fatalf("books = %d, want 1", n)
			}
		})
	}
}

func TestIDFromToken(t *testing.T) {
	for tok, want := range map[string][2]string{
		"B0C43NPGKD":    {"B0C43NPGKD", ""},
		"144346564X":    {"144346564X", ""},
		"0062930931":    {"0062930931", ""},
		"9798349123344": {"", "9798349123344"},
		"Carl":          {"", ""},
		"Adventures":    {"", ""},
	} {
		a, i := IDFromToken(tok)
		if a != want[0] || i != want[1] {
			t.Errorf("%s → %q %q", tok, a, i)
		}
	}
}
