package dupes

import (
	"testing"
	"time"
)

var first = time.Date(2026, 9, 8, 21, 51, 0, 0, time.UTC)

// twoCopies is one book catalogued twice: the original linked to Hardcover,
// the second copy catalogued later in a folder marked "Edition 2", unmatched.
func twoCopies() (Copy, Copy) {
	original := Copy{
		EditionID: "8c21ab2d", Format: "ebook", LibraryID: "books",
		HardcoverBook: 103241, How: "default",
		Title: "The Warlord of Mars", Authors: []string{"Edgar Rice Burroughs"},
		Catalogued: first,
	}
	second := Copy{
		EditionID: "780c15a9", Format: "ebook", LibraryID: "books",
		Title: "The Warlord of Mars", Authors: []string{"Edgar Rice Burroughs"},
		Marker: "Edition 2", Catalogued: first.Add(20 * 24 * time.Hour),
	}
	return original, second
}

func TestTheLaterCopyOfOneBookIsTheSpare(t *testing.T) {
	original, second := twoCopies()
	for _, pair := range [][2]Copy{{original, second}, {second, original}} {
		d := Judge(pair[0], pair[1])
		if d.Verdict != SameBookTwice || d.Keep.EditionID != original.EditionID || d.Spare.EditionID != second.EditionID {
			t.Errorf("verdict %v keep %s spare %s (%s), want the second copy the spare whichever way it is asked",
				d.Verdict, d.Keep.EditionID, d.Spare.EditionID, d.Why)
		}
	}
}

// The better-matched copy is the one to keep: the later copy named its
// Hardcover edition from its own ISBN and the first was only given the book's
// default, so the first is the spare — asked either way round.
func TestTheCopyItsOwnISBNProvesIsKeptOverAnEarlierGuess(t *testing.T) {
	original, second := twoCopies()
	original.HardcoverEdition = 30432880
	second.Marker, second.HardcoverBook, second.HardcoverEdition, second.How = "", 103241, 8930239, "isbn"
	for _, pair := range [][2]Copy{{original, second}, {second, original}} {
		d := Judge(pair[0], pair[1])
		if d.Verdict != SameBookTwice || d.Keep.EditionID != second.EditionID || d.Spare.EditionID != original.EditionID {
			t.Errorf("verdict %v keep %s spare %s (%s), want the copy its own ISBN names kept",
				d.Verdict, d.Keep.EditionID, d.Spare.EditionID, d.Why)
		}
	}
	// FALSIFIER: both proven by their own ISBNs, to one edition — the first stays.
	original.How, original.HardcoverEdition = "isbn", 8930239
	if d := Judge(second, original); d.Keep.EditionID != original.EditionID {
		t.Errorf("keep %s (%s), want the first copy when both are proven", d.Keep.EditionID, d.Why)
	}
	// And a person's correction on the spare leaves the choice to them.
	original.How, original.HardcoverEdition, original.HandEdited = "default", 30432880, true
	if d := Judge(original, second); d.Verdict != LeaveBoth {
		t.Errorf("verdict %v (%s), want both left when the spare was corrected", d.Verdict, d.Why)
	}
}

// The same Hardcover book is the same book, whatever the titles say.
func TestTheSameHardcoverBookIsTheSameBook(t *testing.T) {
	a, b := twoCopies()
	b.HardcoverBook, b.Title = 103241, "Barsoom: The Warlord of Mars"
	if d := Judge(a, b); d.Verdict != SameBookTwice {
		t.Errorf("verdict %v (%s), want the later copy the spare", d.Verdict, d.Why)
	}
}

// Falsifiers: each is a pair neither of which is a spare.
func TestACopyIsNotASpareWithoutEveryFact(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(a, b *Copy)
		want   Verdict
	}{
		{"two formats", func(a, b *Copy) { b.Format = "audiobook" }, Distinct},
		{"two libraries", func(a, b *Copy) { b.LibraryID = "other" }, Distinct},
		{"Hardcover names two books", func(a, b *Copy) { b.HardcoverBook = 7 }, Distinct},
		{"another author", func(a, b *Copy) { b.Authors = []string{"L. M. Montgomery"} }, Distinct},
		{"no author on one side", func(a, b *Copy) { b.Authors = nil }, Distinct},
		{"another title", func(a, b *Copy) { b.Title = "The Gods of Mars" }, Distinct},
		{"the metadata names two editions from their own ISBNs", func(a, b *Copy) {
			a.HardcoverEdition, a.How = 1, "isbn"
			b.HardcoverBook, b.HardcoverEdition, b.How = 103241, 2, "asin"
		}, Distinct},
		{"a folder names an edition the metadata cannot confirm", func(a, b *Copy) {
			b.Marker = "GraphicAudio"
		}, LeaveBoth},
		{"the kept copy names an edition", func(a, b *Copy) {
			a.Marker = "Dramatized Adaptation"
		}, LeaveBoth},
		{"a person corrected the later copy", func(a, b *Copy) { b.HandEdited = true }, LeaveBoth},
		{"two parts of one book — A Princess of Mars (2 of 3) and (3 of 3)", func(a, b *Copy) {
			a.PartCount, b.PartCount = 3, 3
		}, Distinct},
		{"one part beside a whole copy", func(a, b *Copy) { b.PartCount = 3 }, Distinct},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, b := twoCopies()
			c.change(&a, &b)
			if d := Judge(a, b); d.Verdict != c.want {
				t.Errorf("verdict %v (%s), want %v", d.Verdict, d.Why, c.want)
			}
		})
	}
}

// A default edition is Hardcover's guess for a copy that said nothing, so two
// different defaults prove no second edition.
func TestADefaultEditionIsNotEvidenceOfAnother(t *testing.T) {
	a, b := twoCopies()
	a.HardcoverEdition, a.How = 1, "default"
	b.HardcoverBook, b.HardcoverEdition, b.How = 103241, 2, "isbn"
	if d := Judge(a, b); d.Verdict != SameBookTwice {
		t.Errorf("verdict %v (%s), want the later copy the spare", d.Verdict, d.Why)
	}
}

// A person's correction on the KEPT copy is no reason to keep the later one.
func TestACorrectionOnTheKeptCopyLeavesTheLaterTheSpare(t *testing.T) {
	a, b := twoCopies()
	a.HandEdited = true
	if d := Judge(a, b); d.Verdict != SameBookTwice || d.Spare.EditionID != b.EditionID {
		t.Errorf("verdict %v spare %s (%s)", d.Verdict, d.Spare.EditionID, d.Why)
	}
}

// ANOTHER FORMAT IS NOT A SECOND COPY. A later copy holding only a MOBI,
// beside the shelf's EPUB+PDF copy, is not a spare: it is the MOBI's only
// copy.
func TestALaterCopyHoldingAnotherFormatIsKept(t *testing.T) {
	original, second := twoCopies()
	second.Marker = ""
	original.Containers = []string{"epub", "pdf"}
	for _, held := range [][]string{{"mobi"}, {"epub", "mobi"}, {"azw3"}} {
		second.Containers = held
		for _, pair := range [][2]Copy{{original, second}, {second, original}} {
			if d := Judge(pair[0], pair[1]); d.Verdict != LeaveBoth {
				t.Errorf("later copy holding %v: verdict %v (%s), want both kept", held, d.Verdict, d.Why)
			}
		}
	}
	// Falsifier: a later copy holding only formats the first holds is the
	// same book twice, and the spare.
	for _, held := range [][]string{{"epub"}, {"epub", "pdf"}, nil} {
		second.Containers = held
		if d := Judge(original, second); d.Verdict != SameBookTwice || d.Spare.EditionID != second.EditionID {
			t.Errorf("later copy holding %v: verdict %v (%s), want it the spare", held, d.Verdict, d.Why)
		}
	}
	// And an audiobook's formats are not this rule's: a better format
	// supersedes there.
	a, b := original, second
	a.Format, b.Format = "audiobook", "audiobook"
	a.Containers, b.Containers = []string{"mp3"}, []string{"m4b"}
	if d := Judge(a, b); d.Verdict != SameBookTwice {
		t.Errorf("audiobook: verdict %v (%s), want the later copy the spare", d.Verdict, d.Why)
	}
}
