package enrich

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The rules that decide a book's Hardcover book and edition, without a
// database: which evidence names the book, when two pieces disagree, and which
// edition fits the format.

func hcEd(id, book, format int, via string) providers.HardcoverEdition {
	return providers.HardcoverEdition{ID: id, BookID: book, ReadingFormat: format, Via: via}
}

func TestAnAudiobooksASINNamesItsListenedEdition(t *testing.T) {
	got := pickHardcoverBook("audiobook", 467611,
		[]providers.HardcoverEdition{hcEd(30385446, 467611, providers.HardcoverFormatListened, "asin")}, true)
	if got.State != "linked" || got.Book != 467611 || got.Edition != 30385446 || got.How != "asin" {
		t.Errorf("got %+v", got)
	}
}

func TestAPrintISBNOnAnAudiobookNamesTheBookButNotTheEdition(t *testing.T) {
	// The ISBN is the paperback's: right book, wrong format. The book stands;
	// the edition is left for the default to fill.
	got := pickHardcoverBook("audiobook", 0,
		[]providers.HardcoverEdition{hcEd(3134360, 386446, providers.HardcoverFormatRead, "isbn")}, true)
	if got.State != "linked" || got.Book != 386446 || got.Edition != 0 || got.How != "book" {
		t.Errorf("got %+v", got)
	}
}

func TestAnEbookPrefersTheEbookEditionOverPrint(t *testing.T) {
	got := pickHardcoverBook("ebook", 0, []providers.HardcoverEdition{
		hcEd(1, 9, providers.HardcoverFormatRead, "isbn"),
		hcEd(2, 9, providers.HardcoverFormatEbook, "isbn"),
	}, true)
	if got.Edition != 2 {
		t.Errorf("edition = %d, want the ebook edition 2 (%+v)", got.Edition, got)
	}
}

func TestTheCatalogueMatchStandsWhenThereAreNoIdentifiers(t *testing.T) {
	got := pickHardcoverBook("ebook", 55, nil, false)
	if got.State != "linked" || got.Book != 55 || got.Edition != 0 {
		t.Errorf("got %+v", got)
	}
}

func TestIdentifiersAndTheCatalogueDisagreeingIsAmbiguousNotAGuess(t *testing.T) {
	got := pickHardcoverBook("ebook", 55,
		[]providers.HardcoverEdition{hcEd(1, 77, providers.HardcoverFormatEbook, "isbn")}, true)
	if got.State != "ambiguous" || got.Book != 0 || got.Reason == "" {
		t.Errorf("got %+v", got)
	}
}

func TestTwoBooksFromTheIdentifiersAreSettledByTheCatalogueOrLeftAmbiguous(t *testing.T) {
	hits := []providers.HardcoverEdition{
		hcEd(1, 77, providers.HardcoverFormatEbook, "isbn"),
		hcEd(2, 88, providers.HardcoverFormatListened, "asin"),
	}
	if got := pickHardcoverBook("ebook", 77, hits, true); got.State != "linked" || got.Book != 77 || got.Edition != 1 {
		t.Errorf("with the catalogue naming one: %+v", got)
	}
	if got := pickHardcoverBook("ebook", 0, hits, true); got.State != "ambiguous" {
		t.Errorf("with nothing to settle it: %+v", got)
	}
}

func TestNothingNamingABookIsUnmatchedWithItsReason(t *testing.T) {
	bare := pickHardcoverBook("ebook", 0, nil, false)
	unheld := pickHardcoverBook("ebook", 0, nil, true)
	if bare.State != "unmatched" || unheld.State != "unmatched" || bare.Reason == unheld.Reason {
		t.Errorf("bare %+v, unheld %+v — both unmatched, for different reasons", bare, unheld)
	}
}

// The identifier's book is the catalogue's when the title agrees as
// stated and an author is shared — and not when the title differs, which is
// Tarzan of the Apes Prime carrying Tarzan of the Apes' ISBN.
func TestTheIdentifiersBookIsTheCataloguesOnlyByTitleAndAuthor(t *testing.T) {
	chatrian := []providers.Credit{{Name: "Erckmann-Chatrian"}}
	if !sameBookAsWork(providers.CatalogueBook{Title: "Waterloo", Authors: chatrian},
		"Waterloo", []string{"Erckmann Chatrian"}) {
		t.Error("Waterloo is not Waterloo")
	}
	burroughs := []providers.Credit{{Name: "Edgar Rice Burroughs"}}
	if sameBookAsWork(providers.CatalogueBook{Title: "Tarzan of the Apes", Authors: burroughs},
		"Tarzan of the Apes Prime", []string{"Edgar Rice Burroughs"}) {
		t.Error("Tarzan of the Apes was taken for Tarzan of the Apes Prime")
	}
	if sameBookAsWork(providers.CatalogueBook{Title: "Waterloo", Authors: burroughs},
		"Waterloo", []string{"Erckmann-Chatrian"}) {
		t.Error("another author's book of the same name was taken for it")
	}
	got := pickHardcoverBook("ebook", 55,
		[]providers.HardcoverEdition{hcEd(1, 77, providers.HardcoverFormatEbook, "isbn")}, true)
	if got.Named != 77 {
		t.Errorf("named = %d, want the identifiers' book", got.Named)
	}
}
