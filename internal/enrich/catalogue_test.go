package enrich

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// planOwned is the one decision in the bibliography pass that could tie the
// wrong book's files to a title, so it is pinned without a database.

func uuidOf(b byte) pgtype.UUID { return pgtype.UUID{Bytes: [16]byte{b}, Valid: true} }

func hc(id, title string, readers int, ids ...string) providers.CatalogueBook {
	b := providers.CatalogueBook{Provider: "hardcover", ID: id, Title: title, Readers: readers}
	for _, v := range ids {
		b.Identifiers = append(b.Identifiers, providers.Identifier{Scheme: "isbn13", Value: v})
	}
	return b
}

func TestAnIdentifierMatchBeatsATitleMatch(t *testing.T) {
	// The shelf's folder title is the split-part form; only the ISBN says which
	// Hardcover record it is.
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: uuidOf(1), Title: "1, part 3 - A Princess of Mars", Identifiers: []string{"9780000000170"}}}
	books := []providers.CatalogueBook{
		hc("10", "A Princess of Mars", 90000, "9780000000170"),
		hc("11", "1, part 3 - A Princess of Mars", 0),
	}
	plan := planOwned(books, owned)
	if len(plan) != 1 || plan["10"] != uuidOf(1) {
		t.Errorf("plan = %v, want the ISBN's book", plan)
	}
}

// A duplicate record's ISBN identifies its CANONICAL book: the audiobook ISBN on
// the shelf is often only on a duplicate.
func TestADuplicatesIdentifierIdentifiesItsCanonicalBook(t *testing.T) {
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: uuidOf(1), Title: "Journey to the Center of the Earth (Unabridged)", Identifiers: []string{"9780000000286"}}}
	dup := hc("21", "Journey to the Center of the Earth", 0, "9780000000286")
	dup.CanonicalID = "20"
	plan := planOwned([]providers.CatalogueBook{hc("20", "Journey to the Center of the Earth", 4100), dup}, owned)
	if len(plan) != 1 || plan["20"] != uuidOf(1) {
		t.Errorf("plan = %v, want the canonical book 20", plan)
	}
}

// Two works on the shelf that are one book — the audiobook and the ebook the
// grouping never merged — cannot both take its record, and a work already
// linked is left to be found by its id.
func TestABookTakesOneWorkAndALinkedWorkIsNotReplanned(t *testing.T) {
	owned := []dbq.ListOwnedWorksByAuthorRow{
		{WorkID: uuidOf(1), Title: "The Monster Men"},
		{WorkID: uuidOf(2), Title: "The Monster Men"},
		{WorkID: uuidOf(3), Title: "The Outlaw of Torn", ProviderID: "60"},
	}
	plan := planOwned([]providers.CatalogueBook{hc("50", "The Monster Men", 50000), hc("60", "The Outlaw of Torn", 40000)}, owned)
	if len(plan) != 1 || plan["50"] != uuidOf(1) {
		t.Errorf("plan = %v, want The Monster Men once and The Outlaw of Torn left to its id", plan)
	}
}

// A TRANSLATION IS NOT THE BOOK. Hardcover models a translation as its
// own book, under the author's own name, often with the English title still in
// it — so it is title-alike to the book on the shelf and can be more-read than
// the original if the original's own record is already taken.
//
// Without the rule, a The Time Machine audiobook comes out of the pass titled
// `下 - The Time Machine` in the series `タイム・マシン`,
// because the EPUB (a separate work) has already claimed the English record.

func inLanguage(b providers.CatalogueBook, langs ...string) providers.CatalogueBook {
	b.Languages = langs
	return b
}

func TestATranslationDoesNotTakeTheOwnedBookFromItsOriginal(t *testing.T) {
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: uuidOf(1), Title: "The Time Machine"}}
	plan := planOwned([]providers.CatalogueBook{
		inLanguage(hc("80", "The Time Machine", 100), "ja"),
		inLanguage(hc("81", "The Time Machine", 12), "en"),
	}, owned)
	if len(plan) != 1 || plan["81"] != uuidOf(1) {
		t.Errorf("plan = %v, want the English record even though it is read less", plan)
	}
}

// AND WHEN THE TRANSLATION IS ALL THAT IS LEFT, nothing is matched. An
// unmatched work keeps the title its own files gave it and gains no series,
// which is right; a match would rename the book on the shelf.
func TestATranslationAloneMatchesNothing(t *testing.T) {
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: uuidOf(1), Title: "The Time Machine"}}
	// Both titled in English, as Hardcover's records of a translation often
	// are: a Japanese volume can carry the English title too. A
	// translated title would be no test at all, because it is not title-alike
	// and would be passed over anyway.
	plan := planOwned([]providers.CatalogueBook{
		inLanguage(hc("82", "The Time Machine", 90), "ja"),
		inLanguage(hc("83", "The Time Machine", 50000), "en"),
	}, []dbq.ListOwnedWorksByAuthorRow{
		owned[0],
		{WorkID: uuidOf(2), Title: "The Time Machine"},
	})
	if len(plan) != 1 || plan["83"] != uuidOf(1) {
		t.Errorf("plan = %v, want only the English record taken", plan)
	}
}

// ABSENCE IS NOT EVIDENCE OF ABSENCE. Most Hardcover records state no language
// at all, and a book with nothing said about it must still match — otherwise
// the guard would unmatch nearly the whole catalogue.
func TestABookWithNoStatedLanguageStillMatches(t *testing.T) {
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: uuidOf(1), Title: "The Monster Men"}}
	plan := planOwned([]providers.CatalogueBook{hc("84", "The Monster Men", 50000)}, owned)
	if len(plan) != 1 || plan["84"] != uuidOf(1) {
		t.Errorf("plan = %v, want the book with no stated language", plan)
	}
}

// FALSIFIER: the guard is about titles, not about books. A reader
// who owns a translation and whose files carry its ISBN gets the translation —
// a shared identifier is hard evidence about one edition, and a language guess
// must not overrule it.
func TestAnIdentifierStillMatchesATranslation(t *testing.T) {
	owned := []dbq.ListOwnedWorksByAuthorRow{{WorkID: uuidOf(1), Title: "タイム・マシン", Identifiers: []string{"9780000000392"}}}
	plan := planOwned([]providers.CatalogueBook{
		inLanguage(hc("85", "The Time Machine", 90, "9780000000392"), "ja"),
	}, owned)
	if len(plan) != 1 || plan["85"] != uuidOf(1) {
		t.Errorf("plan = %v, want the identifier to stand", plan)
	}
}
