package grouping

import (
	"strings"
	"testing"
)

// What reaches the review queue, and what does not. Two books paired by nothing
// but stated runtimes within 2%, sharing no identifier, title or audio, are not
// a question: the engine decides, and a person sees the rare leftovers.

// runtimeTwins are two unrelated books whose stated runtimes happen to land
// within the pairing tolerance, each with one file and no audio in common.
func runtimeTwins() (Subject, Subject) {
	a := Subject{
		ID: "a", Dir: "Jack London/The Sea-Wolf", StatedRuntimeSeconds: 28800, FilesComplete: true,
		Files: []File{{ID: "a1", Path: "The Sea-Wolf (1).mp3", StreamHash: "audio-of-the sea-wolf"}},
	}
	b := Subject{
		ID: "b", Dir: "Jack London/The Star Rover", StatedRuntimeSeconds: 29000, FilesComplete: true,
		Files: []File{{ID: "b1", Path: "Star Rover (1).mp3", StreamHash: "audio-of-the-star-rover"}},
	}
	return a, b
}

func TestACoincidenceOfLengthIsNotAQuestion(t *testing.T) {
	a, b := runtimeTwins()
	got := Reconcile(a, b)

	// The case has to actually pair, or this test proves nothing about the
	// verdict that follows pairing.
	if len(got.Paired) == 0 {
		t.Fatal("the two subjects did not pair at all; this test is not exercising the verdict")
	}
	if got.Relation != RelationDistinct {
		t.Errorf("relation = %s at %.2f — two books of similar length sharing no identifier, "+
			"no title and no audio are not a question for a person: %v",
			got.Relation, got.Confidence, got.Reasons)
	}
	if got.Auto {
		t.Error("distinct was marked auto; there is nothing to apply")
	}
}

// The control, and the reason this is a narrowing rather than a blanket pass:
// the same two subjects, now sharing a title, must still ask.
func TestTwoEditionsOfOneTitleStillAsk(t *testing.T) {
	a, b := runtimeTwins()
	a.Identity.Title, b.Identity.Title = "The Monster Men", "The Monster Men"

	got := Reconcile(a, b)
	if got.Relation != RelationVariant {
		t.Errorf("relation = %s, want variant — one title, two different recordings is exactly "+
			"what a person should rule on: %v", got.Relation, got.Reasons)
	}
}

// An identifier is a claim about the books too.
func TestASharedIdentifierStillAsks(t *testing.T) {
	a, b := runtimeTwins()
	a.Identity.ISBN, b.Identity.ISBN = "9780000000361", "9780000000361"

	got := Reconcile(a, b)
	if got.Relation == RelationDistinct {
		t.Errorf("a shared ISBN was discarded as a coincidence of length: %v", got.Reasons)
	}
}

// And a fingerprint that matches is the strongest claim of all: it must not be
// possible for the runtime rule to swallow a half-proven duplicate.
func TestAMatchingFingerprintStillAsks(t *testing.T) {
	a, b := runtimeTwins()
	// Two files each, one matching pair — enough to pair on audio, not enough
	// to prove the whole set.
	a.Files = append(a.Files, File{ID: "a2", Path: "The Sea-Wolf (2).mp3", StreamHash: "shared"})
	b.Files = append(b.Files, File{ID: "b2", Path: "Star Rover (2).mp3", StreamHash: "shared"})

	got := Reconcile(a, b)
	if got.Relation == RelationDistinct {
		t.Errorf("a matching audio fingerprint was discarded: %v", got.Reasons)
	}
}

// --- formats -----------------------------------------------------------------
//
// An EPUB and an audiobook of one book are two editions of one work. Getting
// this wrong is not a cosmetic misfiling: Applier.Apply answers RelationSame by
// absorbing the loser's files as duplicates and REMOVING its edition, so a
// person confirming "same" on such a card deletes their EPUB.

// oneBookTwoFormats is an audiobook and an ebook of the same title, one in an
// audiobook library and one in an ebook library.
func oneBookTwoFormats() (Subject, Subject) {
	audio := Subject{
		ID: "a", Dir: "H. G. Wells/The Time Machine", Format: "audiobook", FilesComplete: true,
		Identity: Identity{Title: "The Time Machine", Authors: []string{"H. G. Wells"}},
		Files:    []File{{ID: "a1", Path: "The Time Machine (1).m4b", StreamHash: "the-recording"}},
	}
	text := Subject{
		ID: "b", Dir: "H. G. Wells/The Time Machine", Format: "ebook", FilesComplete: true,
		Identity: Identity{Title: "The Time Machine", Authors: []string{"H. G. Wells"}},
		Files:    []File{{ID: "b1", Path: "The Time Machine.epub", ContentHash: "the-epub"}},
	}
	return audio, text
}

func TestTwoFormatsOfOneBookAreEditionsAndNeverOneEdition(t *testing.T) {
	audio, text := oneBookTwoFormats()
	got := Reconcile(audio, text)

	if len(got.Paired) == 0 {
		t.Fatal("the two subjects did not pair at all; this test is not exercising the verdict")
	}
	if got.Relation != RelationVariant {
		t.Errorf("relation = %s at %.2f, want variant — an EPUB and an audiobook are two "+
			"editions of one work, and `same` would delete one of them: %v",
			got.Relation, got.Confidence, got.Reasons)
	}
	// AND LINKED WITHOUT ASKING, because both are filed under H. G. Wells, so a
	// person sees only the rare real question instead of a chore per title.
	if !got.Auto {
		t.Errorf("not auto — one author, two formats, so this is one work and nobody "+
			"needs to be asked: %v", got.Reasons)
	}
}

// A shared identifier across the two formats is a real claim about the book, so
// it asks more confidently — but it is still a question.
func TestASharedIdentifierAcrossFormatsAsksMoreConfidently(t *testing.T) {
	audio, text := oneBookTwoFormats()
	audio.Identity.ISBN, text.Identity.ISBN = "9780000000156", "9780000000156"

	// Authors cleared, so this measures the identifier on its own.
	audio.Identity.Authors, text.Identity.Authors = nil, nil

	got := Reconcile(audio, text)
	if got.Relation != RelationVariant {
		t.Fatalf("relation = %s, want variant: %v", got.Relation, got.Reasons)
	}
	if got.Confidence <= 0.4 {
		t.Errorf("confidence = %.2f — a shared ISBN across formats is stronger evidence "+
			"than a shared title alone", got.Confidence)
	}
	if got.Auto {
		t.Error("marked auto on an identifier alone; the automatic link is " +
			"keyed on the filed author")
	}
}

// FALSIFIER: the rule is about DIFFERING formats. One recording filed twice is
// proven identical and merged automatically, whether both sides say they are
// audiobooks or neither says anything (absence is not a difference).
func TestOneRecordingFiledTwiceIsTheSameEditionWhateverItsFormatSays(t *testing.T) {
	for _, formats := range [][2]string{{"audiobook", "audiobook"}, {"", ""}} {
		a, b := oneBookTwoFormats()
		a.Format, b.Format = formats[0], formats[1]
		b.Files = []File{{ID: "b1", Path: "The Time Machine (1).m4b", StreamHash: "the-recording"}}

		got := Reconcile(a, b)
		if got.Relation != RelationSame || !got.Auto {
			t.Errorf("formats %q: relation = %s auto = %v, want an automatic `same` — one "+
				"recording filed twice is proven identical: %v", formats, got.Relation, got.Auto, got.Reasons)
		}
	}
}

// THE FILED AUTHORS DECIDE whether two formats of one title link themselves.
// A dropped middle name or an inverted name is still the same person; an
// unknown author is not an agreement, and one shared word is not a name.
func TestTheFiledAuthorsDecideWhetherTwoFormatsLinkThemselves(t *testing.T) {
	for _, tc := range []struct {
		audio, text string
		auto        bool
	}{
		{"John Cooke", "John Esten Cooke", true},
		{"Harriet Stowe", "Harriet E. Beecher Stowe", true},
		{"Burroughs, Edgar Rice", "Edgar Rice Burroughs", true},
		// A book filed loose at the root has no filed author.
		{"", "", false},
		{"H. G. Wells", "", false},
		{"", "H. G. Wells", false},
		{"Twain", "Kathryn Twain", false},
	} {
		a, b := oneBookTwoFormats()
		a.Identity.Authors, b.Identity.Authors = []string{tc.audio}, []string{tc.text}

		got := Reconcile(a, b)
		if got.Auto != tc.auto {
			t.Errorf("%q vs %q: relation = %s auto = %v, want auto = %v: %v",
				tc.audio, tc.text, got.Relation, got.Auto, tc.auto, got.Reasons)
		}
		if tc.auto && got.Relation != RelationVariant {
			t.Errorf("%q vs %q: relation = %s, want variant", tc.audio, tc.text, got.Relation)
		}
	}
}

// TWO FORMATS BY TWO KNOWN AUTHORS, sharing nothing but a title, are two books.
// The falsifier, an identifier shared across two authors, is in
// TestTwoPeoplesBooksOfOneNameAreTwoBooks.
func TestTwoFormatsByDifferentAuthorsAreTwoBooks(t *testing.T) {
	a, b := oneBookTwoFormats()
	a.Identity.Authors, b.Identity.Authors = []string{"Edgar Rice Burroughs"}, []string{"L. M. Montgomery"}

	got := Reconcile(a, b)
	if got.Relation != RelationDistinct {
		t.Errorf("relation = %s, want distinct — a title is all they share: %v", got.Relation, got.Reasons)
	}
	if got.Auto {
		t.Errorf("two different authors were linked without asking: %v", got.Reasons)
	}
}

// Evidence says what was compared. An ebook has no audio, so comparing two of
// them uses the whole-file hash, and the reasons say so rather than talking of
// audio. The pair is two EBOOKS with one title, so it pairs on the title and the
// file comparison is the wording under test.
func TestTwoEbooksAreNeverSaidToShareAudio(t *testing.T) {
	a := Subject{
		ID: "a", Dir: "L. M. Montgomery/Rilla of Ingleside", Format: "ebook", FilesComplete: true,
		Identity: Identity{Title: "Rilla of Ingleside"},
		Files:    []File{{ID: "a1", Path: "Rilla of Ingleside.mobi", ContentHash: "bytes-of-the-mobi"}},
	}
	b := Subject{
		ID: "b", Dir: "L. M. Montgomery/Rilla of Ingleside (2)", Format: "ebook", FilesComplete: true,
		Identity: Identity{Title: "Rilla of Ingleside"},
		Files:    []File{{ID: "b1", Path: "Rilla of Ingleside.epub", ContentHash: "bytes-of-the-epub"}},
	}

	got := Reconcile(a, b)
	all := strings.Join(append(append([]string{}, got.Paired...), got.Reasons...), " | ")
	if strings.Contains(all, "audio") {
		t.Errorf("two ebooks were described in terms of audio: %s", all)
	}
	if strings.Contains(all, "recording") {
		t.Errorf("two ebooks whose bytes differ are different files, not different recordings: %s", all)
	}
	if !strings.Contains(all, "whole-file hash") {
		t.Errorf("the evidence should name what was actually compared: %s", all)
	}
}

// The control: two AUDIOBOOKS compared by stream hash still say so, and still
// draw the recordings conclusion — the narrowing above must not have removed
// the one case where "audio fingerprint" is true.
func TestTwoAudiobooksStillSayAudio(t *testing.T) {
	a, b := runtimeTwins()
	a.Identity.Title, b.Identity.Title = "The Monster Men", "The Monster Men"

	got := Reconcile(a, b)
	all := strings.Join(got.Reasons, " | ")
	if !strings.Contains(all, "audio fingerprint") || !strings.Contains(all, "different recordings") {
		t.Errorf("an audio comparison should still say it was one: %s", all)
	}
}

// --- two copies of one book, one format ----------------------
//
// Never linked without asking: the survivor of a link is chosen by UUID order
// and can lose the other copy's Hardcover match, so an edition exists only when
// the metadata says there are two.

func TestTwoCopiesOfOneBookInOneFormatAreNotLinkedOnTheirOwn(t *testing.T) {
	a := Subject{
		ID: "a", Dir: "Edgar Rice Burroughs/The Warlord of Mars", Format: "ebook", FilesComplete: true,
		Identity: Identity{Title: "The Warlord of Mars", Authors: []string{"Edgar Rice Burroughs"}},
		Files:    []File{{ID: "a1", Path: "The Warlord of Mars.epub", ContentHash: "one-copy"}},
	}
	b := a
	b.ID, b.Dir = "b", "Edgar Rice Burroughs/The Warlord of Mars (Edition 2)"
	b.Files = []File{{ID: "b1", Path: "The Warlord of Mars.epub", ContentHash: "another-copy"}}

	if got := Reconcile(a, b); got.Auto {
		t.Errorf("two copies of one book in one format were linked on their own: %s %v",
			got.Relation, got.Reasons)
	}
}
