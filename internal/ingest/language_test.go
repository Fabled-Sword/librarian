package ingest

import (
	"context"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// No card is raised over a language claim: a file claiming `ru` under a
// sidecar claiming `en` is as likely an English novel with wrong metadata as a
// Russian book. These tests pin the SILENCES: six spellings of English,
// absence, a non-OPF tag, and the folds.

func langDir(sidecarLanguage string) scanner.DirectoryScan {
	return scanner.DirectoryScan{
		Dir:     "Jack London/The Call of the Wild/1 - The Call of the Wild (2007)",
		Sidecar: &scanner.Sidecar{Title: "The Call of the Wild", Language: sidecarLanguage},
	}
}

// opfFiles is one ebook stating its own language, the way nearly every EPUB
// does. Source must be "opf": scanner.OPFTags reads nothing else.
func opfFiles(language string) []scanner.MediaFile {
	return []scanner.MediaFile{{
		Path: "C. J. Cutcliffe Hyne/The Lost Continent. Tom 6: Atlantis/Atlantis.epub",
		Tags: scanner.Tags{Source: "opf", Language: language},
	}}
}

// proseFiles is an ebook whose metadata CLAIMS one language and whose text
// reads as another — the disagreement this whole path exists to resolve.
func proseFiles(claim, prose string) []scanner.MediaFile {
	return []scanner.MediaFile{{
		Path: "Robert Louis Stevenson/Treasure Island/Treasure Island.epub",
		Tags: scanner.Tags{Source: "opf", Language: claim, TextLanguage: prose},
	}}
}

// ingestWith is an ingester over a fake. A book's language is read off the
// book alone; what languages a person wants is on their account.
func ingestWith() (*Ingester, *fakeQ) {
	q := &fakeQ{}
	return &Ingester{Q: q, Target: Target{Format: "audiobook"}}, q
}

func onlyLanguageWritten(t *testing.T, q *fakeQ) string {
	t.Helper()
	if len(q.languageWrites) != 1 {
		t.Fatalf("language writes = %d, want exactly 1: %+v", len(q.languageWrites), q.languageWrites)
	}
	got := q.languageWrites[0].Language
	if got == nil {
		t.Fatal("the language was written as NULL, which erases what a previous scan established")
	}
	return *got
}

// THE CASE FROM THE MEASURED SHELF, verbatim. `Treasure Island`
// declares `ru` in its own package document and is an English novel — verified
// by reading its prose, not inferred from its title. The old check raised a card
// on exactly this and asked a person to adjudicate it.
func TestTheProseOutranksTheClaim(t *testing.T) {
	in, q := ingestWith()
	in.recordLanguage(context.Background(), scanner.DirectoryScan{Dir: "Robert Louis Stevenson/Treasure Island"},
		proseFiles("ru", "en"), uid(7))

	if got := onlyLanguageWritten(t, q); got != "en" {
		t.Errorf("recorded %q, want \"en\" — the book's own text beats what its metadata claims", got)
	}
	if len(q.alerts) != 0 {
		t.Errorf("a decidable fact produced %d card(s): %+v", len(q.alerts), q.alerts)
	}
}

// FALSIFIES THE ABOVE. "always record en" would satisfy it, and so
// would "always prefer the prose even when it says nothing". A genuinely foreign
// book whose prose agrees with its claim is still recorded foreign — and still
// without a card, because being foreign is a fact and not a question.
func TestAGenuinelyForeignBookIsRecordedForeignAndNotCarded(t *testing.T) {
	in, q := ingestWith()
	in.recordLanguage(context.Background(),
		scanner.DirectoryScan{Dir: "C. J. Cutcliffe Hyne/The Lost Continent. Tom 6: Atlantis"},
		proseFiles("pl", "pl"), uid(7))

	if got := onlyLanguageWritten(t, q); got != "pl" {
		t.Errorf("recorded %q, want \"pl\"", got)
	}
	if len(q.alerts) != 0 {
		t.Errorf("a foreign book raised %d card(s); the language is a fact, not a question: %+v",
			len(q.alerts), q.alerts)
	}
}

// An audiobook has no prose to read, so the claim is all there is and it is
// still recorded. Without this the whole audio library would stop having a
// language the moment prose became the preferred evidence.
func TestAClaimIsRecordedWhenThereIsNoProse(t *testing.T) {
	in, q := ingestWith()
	in.recordLanguage(context.Background(), langDir("English"), nil, uid(7))

	if got := onlyLanguageWritten(t, q); got != "en" {
		t.Errorf("recorded %q, want \"en\" folded from \"English\"", got)
	}
}

// A CONFIDENT SIDECAR DOES NOT WIN. The thing that writes a sidecar is the
// thing that made the wrong match, so "the sidecar says en" is not evidence
// against the book's own package document. Eight foreign EPUBs state their
// language in their OPF and not one carries a sidecar saying so.
func TestTheFilesOwnClaimOutranksTheSidecar(t *testing.T) {
	in, q := ingestWith()
	d := langDir("en")
	in.recordLanguage(context.Background(), d, opfFiles("pl"), uid(7))

	if got := onlyLanguageWritten(t, q); got != "pl" {
		t.Errorf("recorded %q, want \"pl\" — the file's own metadata beats the sidecar's", got)
	}
}

// Nothing stated and nothing readable writes NOTHING, rather than writing NULL.
// Erasing a language a previous scan established would be a correction made out
// of ignorance, and many editions state no language at all.
func TestNothingStatedWritesNothing(t *testing.T) {
	for _, quiet := range []string{"", "   ", "und", "UND"} {
		in, q := ingestWith()
		in.recordLanguage(context.Background(), langDir(quiet), nil, uid(7))
		if len(q.languageWrites) != 0 {
			t.Errorf("%q produced a write: %+v", quiet, q.languageWrites)
		}
	}

	in, q := ingestWith()
	in.recordLanguage(context.Background(), scanner.DirectoryScan{Dir: "Author/Book"}, nil, uid(7))
	if len(q.languageWrites) != 0 {
		t.Errorf("a directory with no sidecar and no files produced a write: %+v", q.languageWrites)
	}
}

// Only an OPF states a language worth trusting. An audio tag has no language
// frame, and anything that turns up in one is not evidence about the edition.
func TestANonOPFTagStatesNothing(t *testing.T) {
	in, q := ingestWith()
	files := []scanner.MediaFile{{
		Path: "Jack London/The Call of the Wild/01.mp3",
		Tags: scanner.Tags{Source: "ID3v2", Language: "ru", TextLanguage: "ru"},
	}}
	in.recordLanguage(context.Background(), scanner.DirectoryScan{Dir: "Author/Book"}, files, uid(7))
	if len(q.languageWrites) != 0 {
		t.Errorf("an audio tag's language was recorded as the edition's: %+v", q.languageWrites)
	}
}

// NO CARD, FOR ANY SHAPE. The one assertion that would have stopped the old
// check from ever shipping, written so that re-adding a raise anywhere in this
// path fails here rather than on a running instance.
func TestNoLanguageCardIsEverRaised(t *testing.T) {
	for _, tc := range []struct {
		name  string
		d     scanner.DirectoryScan
		files []scanner.MediaFile
	}{
		{"prose contradicts the claim", langDir("en"), proseFiles("ru", "en")},
		{"genuinely foreign", langDir("pl"), proseFiles("pl", "pl")},
		{"foreign claim, no prose", langDir("ru"), nil},
		{"foreign file claim, no prose", langDir("en"), opfFiles("es")},
		{"nothing stated", langDir(""), nil},
		{"no sidecar at all", scanner.DirectoryScan{Dir: "Author/Book"}, opfFiles("fr")},
	} {
		in, q := ingestWith()
		in.recordLanguage(context.Background(), tc.d, tc.files, uid(7))
		if len(q.alerts) != 0 {
			t.Errorf("%s raised %d card(s): %+v", tc.name, len(q.alerts), q.alerts)
		}
	}
}

// AND THE CARDS THAT ALREADY EXIST GO. The old check raised these for as long
// as it existed; every one is now answerable from the file, so none is a
// person's to dismiss. A claim the engine can raise and cannot lower is a claim
// that accumulates.
func TestAStaleLanguageCardIsWithdrawn(t *testing.T) {
	in, q := ingestWith()
	ed := uid(7)
	q.openAlert("edition", ed, fieldLanguage, kindScanWarning)

	in.recordLanguage(context.Background(), langDir("en"), nil, ed)

	if q.alertIsOpen(ed, fieldLanguage) {
		t.Error("the old language card is still open after a scan that can answer it")
	}
}

// Withdrawn even when this scan has nothing to say — a book that now reads as
// nothing at all still must not keep a card nobody can act on.
func TestAStaleCardGoesEvenWhenNothingIsRecorded(t *testing.T) {
	in, q := ingestWith()
	ed := uid(7)
	q.openAlert("edition", ed, fieldLanguage, kindScanWarning)

	in.recordLanguage(context.Background(), scanner.DirectoryScan{Dir: "Author/Book"}, nil, ed)

	if len(q.languageWrites) != 0 {
		t.Fatalf("precondition changed: this case should write nothing, got %+v", q.languageWrites)
	}
	if q.alertIsOpen(ed, fieldLanguage) {
		t.Error("a card survived a scan that recorded nothing; it can never be withdrawn now")
	}
}
