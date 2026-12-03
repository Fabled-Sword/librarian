package enrich

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Stray and empty records. An author's Hardcover page holds copies of their
// real books ("Book 01.0 - A Study in Scarlet") and records carrying nothing at all
// ("Chat.on.MSNetwork"). Neither is a book to match a shelf book against.

func doyle(hollow bool) *catalogue {
	author := providers.Author{Provider: "hardcover", ID: "109593", Name: "Arthur Conan Doyle", ByIdentifier: true,
		Record: json.RawMessage(`{"id":109593,"name":"Arthur Conan Doyle"}`)}
	credit := []providers.Credit{{ID: "109593", Name: "Arthur Conan Doyle"}}
	holmes := func(pos string) []providers.Series {
		return []providers.Series{{Name: "Sherlock Holmes", Position: pos, Provider: "hardcover"}}
	}
	// Before this rule the copies were stored as books; one reader apiece
	// is enough to make the pass store them again, as it once did.
	readers := 0
	if !hollow {
		readers = 1
	}
	book := func(id, title string, n int, series []providers.Series) providers.CatalogueBook {
		return record(providers.CatalogueBook{ID: id, Title: title, Readers: n, AuthorCredit: true,
			Authors: credit, Series: series, Languages: []string{"en"}})
	}
	books := []providers.CatalogueBook{
		book("1", "A Study in Scarlet", 5200, holmes("1")),
		book("2", "The Sign of the Four", 4000, holmes("2")),
		book("10", "Book 01.0 - A Study in Scarlet", readers, nil),
		book("13", "Chat.on.MSNetwork", readers, nil),
		book("16", "part 1", readers, nil),
	}
	if hollow {
		// The copy a shelf book was matched to, only now in the list.
		books = append(books, book("20", "Book 02.0 - The Sign of the Four", 0, nil))
	}
	return &catalogue{
		authors: map[string]providers.Author{"Arthur Conan Doyle": author},
		books:   map[string][]providers.CatalogueBook{"109593": books},
	}
}

func TestStrayAndEmptyRecordsAreLeftOutAndAShelfBookOnOneIsKeptPostgres(t *testing.T) {
	l := newLib(t)
	// On the shelf, which is what makes Doyle an author the pass reads. Its
	// title agrees with no record, so the pass leaves it unmatched.
	shelf := l.work("Book 02.0 - The Sign of the Four", "Arthur Conan Doyle", "")

	// While the copies have a reader apiece, they read as books.
	if rep := l.runCatalogue(doyle(false)); rep.Error != "" || rep.Books != 5 {
		t.Fatalf("the records as books: %+v", rep)
	}
	// Then matched to a copy: its files are a question for a person.
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '20')`, shelf)

	// The records as Hardcover really holds them: nobody reads the copies.
	l.Exec(`UPDATE people SET bibliography_checked_at = NULL`)
	rep := l.runCatalogue(doyle(true))
	if rep.Error != "" || rep.Books != 2 {
		t.Fatalf("the records as copies: %+v", rep)
	}
	if rep.Strays != 2 || rep.Empty != 2 || rep.Kept != 1 {
		t.Errorf("strays %d empty %d kept %d; want 2 2 1", rep.Strays, rep.Empty, rep.Kept)
	}

	// Only the real books are left to match against.
	var stored []string
	if err := l.pool.QueryRow(context.Background(),
		`SELECT array_agg(external_id ORDER BY external_id) FROM bibliography_books`).Scan(&stored); err != nil ||
		len(stored) != 2 || stored[0] != "1" || stored[1] != "2" {
		t.Errorf("bibliography = %v, %v; want A Study in Scarlet and The Sign of the Four only", stored, err)
	}
	// The shelf book keeps its files and its match.
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND value = '20'`, shelf); n != 1 {
		t.Error("the shelf book matched to a copy was changed")
	}
	if n := l.Count(`SELECT count(*) FROM works`); n != 1 {
		t.Errorf("%d works, want only the book on the shelf", n)
	}
}

// A shelf book matched by title to a record Hardcover ITSELF marks a duplicate
// moves onto the real book: "The Gods of Mars: Book Two of Barsoom" (one
// reader) duplicates "The Gods of Mars" (7,188). With no other copy on the
// shelf, it takes the real book's record; with one, it joins that copy.
func TestAShelfBookMatchedToHardcoversDuplicateTakesTheRealBookPostgres(t *testing.T) {
	author := providers.Author{Provider: "hardcover", ID: "204214", Name: "Edgar Rice Burroughs", ByIdentifier: true,
		Record: json.RawMessage(`{"id":204214,"name":"Edgar Rice Burroughs"}`)}
	credit := []providers.Credit{{ID: "204214", Name: "Edgar Rice Burroughs"}}
	book := func(id, canonical, title string, readers int) providers.CatalogueBook {
		return record(providers.CatalogueBook{ID: id, CanonicalID: canonical, Title: title, Readers: readers,
			AuthorCredit: true, Authors: credit, Languages: []string{"en"}})
	}
	src := &catalogue{
		authors: map[string]providers.Author{"Edgar Rice Burroughs": author},
		books: map[string][]providers.CatalogueBook{"204214": {
			book("427383", "", "The Gods of Mars", 7188),
			book("2949643", "427383", "The Gods of Mars: Book Two of Barsoom", 1),
		}},
	}

	t.Run("alone, it takes the real record", func(t *testing.T) {
		l := newLib(t)
		shelf := l.work("The Gods of Mars: Book Two of Barsoom", "Edgar Rice Burroughs", "")
		l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '2949643')`, shelf)

		rep := l.runCatalogue(src)
		if rep.Error != "" || rep.Joined != 1 || rep.Kept != 0 {
			t.Fatalf("report: %+v", rep)
		}
		if got := l.records(shelf); len(got) != 1 || got[0] != "427383" {
			t.Errorf("the shelf book holds %q, want only the real book's record", got)
		}
		if n := l.Count(`SELECT count(*) FROM catalogue_facts WHERE work_id = $1 AND applied_at IS NULL`, shelf); n != 1 {
			t.Error("the real record is not waiting for adoption to write it")
		}

		// FALSIFIER: again, and nothing moves.
		l.Exec(`UPDATE people SET bibliography_checked_at = NULL`)
		if again := l.runCatalogue(src); again.Joined != 0 || again.Error != "" {
			t.Errorf("second run: %+v", again)
		}
		if got := l.records(shelf); len(got) != 1 || got[0] != "427383" {
			t.Errorf("the second run moved the book to %q", got)
		}
	})

	t.Run("beside a copy of the real book, it joins it", func(t *testing.T) {
		l := newLib(t)
		real := l.work("The Gods of Mars", "Edgar Rice Burroughs", "")
		l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '427383')`, real)
		shelf := l.work("The Gods of Mars: Book Two of Barsoom", "Edgar Rice Burroughs", "")
		edition := l.editionOf(shelf)
		l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '2949643')`, shelf)

		rep := l.runCatalogue(src)
		if rep.Error != "" || rep.Joined != 1 || rep.Kept != 0 {
			t.Fatalf("report: %+v", rep)
		}
		if n := l.Count(`SELECT count(*) FROM edition_works WHERE edition_id = $1 AND work_id = $2 AND ordinal = 0`, edition, real); n != 1 {
			t.Error("the shelf's copy is not an edition of the real book")
		}
		if n := l.Count(`SELECT count(*) FROM works WHERE id = $1`, shelf); n != 0 {
			t.Error("the book matched to the duplicate is still a book of its own")
		}
		if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE value = '2949643'`); n != 0 {
			t.Error("the duplicate record still names a book")
		}
	})
}
