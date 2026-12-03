package enrich

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// Calibre states a book's title after its author and series. Read
// past them it is the catalogue's book; a book in another language, or
// another book, is still a card.
func TestACalibreTitleIsReadPastItsAuthorAndSeries(t *testing.T) {
	for _, c := range []struct {
		file, by, record string
		card             bool
	}{
		{"Rohmer, Sax - Fu Manchu 01 - Sunrise", "Rohmer, Sax", "Sun Rise", false},
		{"Rinehart, Mary Roberts - Nurse Adams 09 - Afterhouse", "Rinehart, Mary Roberts", "After House", false},
		{"Orczy, Emma - Pimpernel 02 - Lord Tony'sWife", "Orczy, Emma", "Lord Tony's Wife", false},
		{"Greentea", "Sheridan Le Fanu", "Green Tea", false},
		// The catalogue took an Italian edition, and a different
		// book is a different book however it is read.
		{"Buchan, John - Hannay 09 - Greenmantle", "Buchan, John", "L'oro perduto", true},
		{"The Oakdale Affair", "Edgar Rice Burroughs", "The Lost Princess", true},
	} {
		w := scanner.Witness{Title: c.file, Authors: []string{c.by}}
		if got := namesAnotherBookBySameAuthor(w, c.record, "", []string{c.by}); got != c.card {
			t.Errorf("%q against %q: card = %v, want %v", c.file, c.record, got, c.card)
		}
	}
}

// An audio album titled by the record's series names the series, not another
// book: Kilmeny of the Orchard and Emily Climbs both carried a card
// for "Emily of New Moon". The series is what
// settles it — the same file under a record in no series, or in another
// series, is still a card.
func TestAFileTitledByItsSeriesNamesNoOtherBook(t *testing.T) {
	w := scanner.Witness{Title: "Emily of New Moon", Authors: []string{"L. M. Montgomery"}}
	by := []string{"L. M. Montgomery"}
	for _, c := range []struct {
		record, series string
		card           bool
	}{
		{"Kilmeny of the Orchard", "Emily of New Moon", false},
		{"Emily Climbs", "Emily of New Moon", false},
		{"Kilmeny of the Orchard", "", true},
		{"The Blue Castle", "Anne of Green Gables", true},
	} {
		if got := namesAnotherBookBySameAuthor(w, c.record, c.series, by); got != c.card {
			t.Errorf("%q in series %q: card = %v, want %v", c.record, c.series, got, c.card)
		}
	}
}

// Taking a book off its record needs two witnesses that cannot both be
// innocent: the file names another author AND another book, and no folder on
// its path names the record's author. Each innocent reading leaves it alone.
func TestAWrongMatchNeedsTheFileAndTheFolderToNameAnotherBook(t *testing.T) {
	record, by := "The Hunting of the Snark", []string{"Lewis Carroll"}
	for _, c := range []struct {
		name    string
		file    scanner.Witness
		path    string
		rematch bool
	}{
		{"another author and book, in their folder",
			scanner.Witness{Title: "Twenty Years After", Authors: []string{"Alexandre Dumas"}},
			"/books/Alexandre Dumas/Twenty Years After/b.epub", true},
		{"in a folder that names the record's author, either way round",
			scanner.Witness{Title: "Twenty Years After", Authors: []string{"Alexandre Dumas"}},
			"/books/Carroll, Lewis/Twenty Years After/b.epub", false},
		{"the record's author credited beside another",
			scanner.Witness{Title: "Twenty Years After", Authors: []string{"Alexandre Dumas", "Lewis Carroll"}},
			"/books/Dumas/Twenty Years After/b.epub", false},
		{"the same book under a pen name",
			scanner.Witness{Title: "The Hunting of the Snark", Authors: []string{"C. L. Dodgson"}},
			"/books/Dodgson/The Hunting of the Snark/b.epub", false},
		{"a file that names nobody",
			scanner.Witness{Title: "Twenty Years After"},
			"/books/Dumas/Twenty Years After/b.epub", false},
		{"a file that names no title",
			scanner.Witness{Authors: []string{"Alexandre Dumas"}},
			"/books/Dumas/Twenty Years After/b.epub", false},
	} {
		if got := matchedTheWrongBook(c.file, c.path, record, by); got != c.rematch {
			t.Errorf("%s: rematch = %v, want %v", c.name, got, c.rematch)
		}
	}
}
