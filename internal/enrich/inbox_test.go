package enrich

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// A REAL "THINGS TO LOOK AT" LIST. Seven books
// carded because their file names another book than their record; these are
// the ones where the record was right and the card should never have opened.

func TestASeriesPositionIsNoWitness(t *testing.T) {
	w := scanner.Witness{Title: "Sherlock Holmes, Book 18", Authors: []string{"Arthur Conan Doyle"}}
	if namesTitleAndAuthor(w) {
		t.Errorf("%q was read as naming a book", w.Title)
	}
	// The falsifier: a number in a book's own name is not a position.
	for _, title := range []string{"Tales of Soldiers and Civilians", "The Oakdale Affair", "Catch-22"} {
		if !namesTitleAndAuthor(scanner.Witness{Title: title, Authors: []string{"Somebody"}}) {
			t.Errorf("%q was read as a position", title)
		}
	}
}

func TestAVolumeNamedUnderItsSeriesIsThatVolume(t *testing.T) {
	file := scanner.Witness{Title: "Doctor Ox and Other Stories: The Dead City & The Dark Earth Below", Authors: []string{"Jules Verne"}}
	if namesAnotherBookBySameAuthor(file, "Doctor Ox and Other Stories, Volume 2", "", []string{"Jules Verne"}) {
		t.Errorf("%q was carded against its own volume", file.Title)
	}
	// The falsifiers: the prose novel is not the graphic volume, and a fused
	// record is still caught.
	for _, c := range [][2]string{
		{"Beyond Thirty (Prose Version)", "Beyond Thirty, Vol. 2"},
		{"The Oakdale Affair", "The Lost Princess"},
		{"The Purchase of the North Pole (Unabridged)", "Ralph 124C 41+"},
	} {
		w := scanner.Witness{Title: c[0], Authors: []string{"Edgar Rice Burroughs"}}
		if !namesAnotherBookBySameAuthor(w, c[1], "", []string{"Edgar Rice Burroughs"}) {
			t.Errorf("%q against %q: no card", c[0], c[1])
		}
	}
}
