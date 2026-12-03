package ingest

import (
	"context"
	"strings"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

const montgomeryDir = "L. M. Montgomery/Anne of Avonlea"

// byCreators is a file stating its own author(s), which is the only thing this
// check reads. Only readEPUB fills Creators, so an audiobook reaches none of
// this — see TestAnAudiobookIsNeverAccused.
func byCreators(relPath, hash string, creators ...string) scanner.MediaFile {
	return scanner.MediaFile{
		Path:        "/media/books/" + montgomeryDir + "/" + relPath,
		RelPath:     relPath,
		ContentHash: hash,
		Tags:        scanner.Tags{Source: "opf", Creators: creators},
	}
}

func montgomeryScan() scanner.DirectoryScan { return scanner.DirectoryScan{Dir: montgomeryDir} }

// THE CASE, verbatim from the library's disk: `L. M. Montgomery/Anne of Avonlea`
// holds a file whose dc:creator is "Burroughs, Edgar Rice". NormalizePerson folds
// surname-first, so the comparison is against "edgarriceburroughs".
func TestAFileByAnotherAuthorIsCaught(t *testing.T) {
	wrong, files := misfiledByAuthor(montgomeryScan(),
		[]scanner.MediaFile{byCreators("Anne of Avonlea - L. M. Montgomery.epub", "h1", "Burroughs, Edgar Rice")})

	if len(wrong) != 1 || !wrong["h1"] {
		t.Fatalf("wrong = %v, want the file keyed by its content hash", wrong)
	}
	if len(files) != 1 {
		t.Fatalf("files = %+v, want the one disagreeing file", files)
	}
}

// Series folders that the TITLE check called mislabeled and this one
// must not. Each file is genuinely by the author it is filed under; the
// folder is named for a series, which is not a disagreement about anything.
func TestASeriesFolderIsNotAnAccusation(t *testing.T) {
	for _, tc := range []struct{ dir, creator string }{
		{"Stanley Weyman/Zenda", "Stanley Weyman"},
		{"Jules Verne/Voyages Extraordinaires #1-4", "Verne, Jules"},
		{"Jack London/South Sea Tales", "Jack London"},
		{"Edgar Rice Burroughs/Tarzan Series (Book 4 & 5)", "Edgar Rice Burroughs"},
	} {
		d := scanner.DirectoryScan{Dir: tc.dir}
		wrong, _ := misfiledByAuthor(d, []scanner.MediaFile{byCreators("b.epub", "h1", tc.creator)})
		if len(wrong) != 0 {
			t.Errorf("%q by %q was accused; the folder is a series, not another book", tc.dir, tc.creator)
		}
	}
}

// CO-AUTHORSHIP, in both spellings it actually takes. Reading only the first
// creator accuses co-authored books; reading them all and testing
// containment does not. These are the kind it stops accusing.
func TestACoAuthoredBookIsNotMisfiled(t *testing.T) {
	// Two dc:creator elements — The Wrecker, The Lighthouse at the End of the World.
	d := scanner.DirectoryScan{Dir: "Edgar Rice Burroughs/The Wrecker"}
	wrong, _ := misfiledByAuthor(d,
		[]scanner.MediaFile{byCreators("a.epub", "h1", "Walter Scott", "Edgar Rice Burroughs")})
	if len(wrong) != 0 {
		t.Errorf("a book co-authored across two dc:creator elements was accused: %v", wrong)
	}

	// ONE creator string carrying both, as an ebook's single dc:creator often
	// does. Equality alone would accuse these; containment is why it does
	// not.
	wrong, _ = misfiledByAuthor(d,
		[]scanner.MediaFile{byCreators("b.epub", "h2", "Edgar Rice Burroughs & Agnes Ward")})
	if len(wrong) != 0 {
		t.Errorf("a book naming both authors in one string was accused: %v", wrong)
	}
}

// An audiobook reaches none of this, and the gate is that only readEPUB fills
// Creators. It matters: an audiobook's Artist tag is frequently the NARRATOR,
// and a rule reading that would accuse a whole library of real books.
func TestAnAudiobookIsNeverAccused(t *testing.T) {
	d := scanner.DirectoryScan{Dir: "Jack London/The Call of the Wild/5 - The Valley of the Moon (2015)"}
	track := scanner.MediaFile{
		Path: "/media/audiobooks/x/01.mp3", RelPath: "01.mp3", ContentHash: "h1",
		Tags: scanner.Tags{Source: "ID3v2", Artist: "Riley Shaw", Title: "Chapter 1"},
	}
	if wrong, _ := misfiledByAuthor(d, []scanner.MediaFile{track}); len(wrong) != 0 {
		t.Errorf("an audiobook track was accused from its narrator tag: %v", wrong)
	}
}

// A flat root has no author folder, so there is nothing to disagree with.
func TestNoAuthorFolderIsNoClaim(t *testing.T) {
	d := scanner.DirectoryScan{Dir: "Anne of Avonlea"}
	if wrong, _ := misfiledByAuthor(d, []scanner.MediaFile{byCreators("a.epub", "h1", "Burroughs, Edgar Rice")}); len(wrong) != 0 {
		t.Errorf("a folder with no author segment produced a claim: %v", wrong)
	}
}

// The WIRING: addressed by its own kind, and keyed to the folder that made it.
func TestAMisfiledAuthorIsReportedUnderItsOwnKind(t *testing.T) {
	in, q := ingestWith()
	in.reportMisfiledAuthors(context.Background(), uid(7), montgomeryDir,
		[]scanner.MediaFile{byCreators("Anne of Avonlea - L. M. Montgomery.epub", "h1", "Burroughs, Edgar Rice")})

	alerts := alertsOfKind(q, kindAuthorProvenance)
	if len(alerts) != 1 {
		t.Fatalf("%s alerts = %d, want 1: %+v", kindAuthorProvenance, len(alerts), q.alerts)
	}
	if got, want := alerts[0].FieldName, authorProvenanceField(montgomeryDir); got != want {
		t.Errorf("field = %q, want %q — the folder is IN the key, or two folders "+
			"holding one payload withdraw each other's cards", got, want)
	}
	msg := string(alerts[0].Detail)
	for _, want := range []string{"Anne of Avonlea - L. M. Montgomery.epub", "Burroughs, Edgar Rice",
		"L. M. Montgomery", "Nothing was deleted"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the alert should mention %q, got %q", want, msg)
		}
	}
}

// THE FLAP, which is what the folder-keyed field exists to stop.
//
// `L. M. Montgomery/Anne of Avonlea` and `Edgar Rice Burroughs/The Monster Men` hold ONE
// payload, so they are one edition. The first disagrees and raises; the second
// agrees and reports nothing. Under an edition-scoped key the second withdrew
// the first's card, and the two took turns — seventeen withdrawals across four
// books before anyone noticed.
func TestTwoFoldersHoldingOnePayloadDoNotFightOverOneCard(t *testing.T) {
	in, q := ingestWith()
	ed := uid(7)
	const burroughsDir = "Edgar Rice Burroughs/The Monster Men (1 of 3) [Dramatized Adaptation]"

	in.reportMisfiledAuthors(context.Background(), ed, montgomeryDir,
		[]scanner.MediaFile{byCreators("Anne of Avonlea - L. M. Montgomery.epub", "h1", "Burroughs, Edgar Rice")})
	montgomeryKey := alertKey("edition", ed, authorProvenanceField(montgomeryDir), kindAuthorProvenance)
	if !q.openAlerts[montgomeryKey] {
		t.Fatal("no card to fight over; this test proves nothing")
	}

	// The other folder agrees about the same edition, so it reports nothing.
	in.reportMisfiledAuthors(context.Background(), ed, burroughsDir, nil)

	if !q.openAlerts[montgomeryKey] {
		t.Error("the agreeing folder withdrew the disagreeing folder's card — the flap is back")
	}
}

// And a folder still withdraws its OWN claim when it stops being true, or the
// card accumulates.
func TestAFolderWithdrawsItsOwnCardWhenItComesClean(t *testing.T) {
	in, q := ingestWith()
	ed := uid(7)
	in.reportMisfiledAuthors(context.Background(), ed, montgomeryDir,
		[]scanner.MediaFile{byCreators("Anne of Avonlea - L. M. Montgomery.epub", "h1", "Burroughs, Edgar Rice")})

	key := alertKey("edition", ed, authorProvenanceField(montgomeryDir), kindAuthorProvenance)
	if !q.openAlerts[key] {
		t.Fatal("no card to withdraw; this test proves nothing")
	}

	in.reportMisfiledAuthors(context.Background(), ed, montgomeryDir, nil)
	if q.openAlerts[key] {
		t.Error("the card is still open after this folder stopped disagreeing")
	}
}

// A slip of the keyboard in the file's own credit is not another author:
// "Lewis Carrell" on an Alice book in Lewis Carroll's folder
// was a card. The falsifiers beside it are the ones that must stay cards: a
// different person, a short name one letter from another, and two words wrong.
func TestATypoInTheAuthorIsNotAnotherAuthor(t *testing.T) {
	for _, tc := range []struct {
		folder, creator string
		agree           bool
	}{
		{"Lewis Carroll", "Lewis Carrell", true},
		{"Lewis Carroll", "Carrell, Lewis", false}, // word order differs: not one slip
		{"Edgar Rice Burroughs", "Edgar Rice Burrougsh", true},
		{"Jules Verne", "Jules Verne", true},
		{"L. M. Montgomery", "Edgar Rice Burroughs", false},
		{"Mary Lamb", "Mary Lamp", false}, // a short name is one letter from another person
		{"Lewis Carroll", "Louis Carrell", false},
		{"Jose Rizal", "José Rizal", true}, // an accent is not a letter
		{"Rene Leclerc", "René Leclerc", true},
		{"Rene Leclerc", "Rene Leblanc", false},
	} {
		got := agreesWithFolderAuthor(tc.folder, []string{tc.creator})
		if got != tc.agree {
			t.Errorf("%q in %q's folder: agrees = %v, want %v", tc.creator, tc.folder, got, tc.agree)
		}
	}
}

// A given name written as its initial is the same person: three pack
// books stayed in White Fang because "H. G. Wells" on the file did not agree with
// "Herbert George Wells" in the metadata. The falsifiers: a different surname,
// the initials in another order, an initial that begins a different name, and
// a surname that is itself only an initial.
func TestAnInitialledNameIsTheSamePerson(t *testing.T) {
	for _, tc := range []struct {
		folder, creator string
		agree           bool
	}{
		{"H. G. Wells", "Herbert George Wells", true},
		{"H. G. Wells", "Wells, Herbert George", true},
		{"Edward S. Ellis", "Edward Sylvester Ellis", true},
		{"H. Thompson Rich", "Harold Thompson Rich", true},
		{"H. G. Wells", "H. P. Lovecraft", false},
		{"G. H. Wells", "Herbert George Wells", false},
		{"H. G. Wells", "Herbert Gordon Wells", true}, // an initial says no more than its letter
		{"H. G. Wells", "Herbert Peter Wells", false},
		{"Herbert G. W.", "Herbert George Wells", false},
		{"H. G. Wells", "Herbert Wells", false},
	} {
		got := agreesWithFolderAuthor(tc.folder, []string{tc.creator})
		if got != tc.agree {
			t.Errorf("%q against %q: agrees = %v, want %v", tc.creator, tc.folder, got, tc.agree)
		}
	}
}
