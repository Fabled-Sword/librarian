package enrich

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Which edition keeps an identifier two of them claim: the one whose
// catalogued book is the book Hardcover says the identifier names.
func TestAnIdentifierGoesToTheBookItNames(t *testing.T) {
	named := func(books ...int) []providers.HardcoverEdition {
		var out []providers.HardcoverEdition
		for _, b := range books {
			out = append(out, providers.HardcoverEdition{ID: b * 10, BookID: b})
		}
		return out
	}
	for _, c := range []struct {
		name            string
		claimant, owner int
		names           []providers.HardcoverEdition
		want            identifierOutcome
	}{
		// The ISBN names the claimant's book, so the holder's data is wrong.
		{"the claimant's book", 101, 102, named(101), identifierOutcome{Give: true, Verdict: "another_book"}},
		// The ISBN names the holder's book, so the claimant carries another book's number.
		{"the holder's book", 201, 202, named(202), identifierOutcome{Verdict: "another_book"}},
		{"one book in two places", 55, 55, named(55), identifierOutcome{Verdict: "same_book"}},
		// A two-book collection's ISBN on a single volume names neither.
		{"neither book", 12, 13, named(301), identifierOutcome{Verdict: "no_book_here"}},
		{"Hardcover holds no such number", 12, 13, nil, identifierOutcome{Verdict: "no_book_here"}},
		// A book the catalogue never matched proves nothing, even when the
		// identifier names "book 0".
		{"neither catalogued", 0, 0, named(0), identifierOutcome{Verdict: "no_book_here"}},
		{"only the claimant catalogued", 7, 0, named(7), identifierOutcome{Give: true, Verdict: "another_book"}},
	} {
		if got := settleIdentifier(c.claimant, c.owner, c.names); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}
