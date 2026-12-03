package scanner

import (
	"testing"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// The language fold, kept with the scanner so every caller reads the same
// answer the catalogue records.
//
// What they guard is that every spelling of a language becomes one value. EPUBs
// state en, en-US, eng and en-GB, and their sidecars add
// "English" and "En"; unfolded, each of those is a different language and
// nothing downstream can compare on the column.

// opfFiles is one ebook stating its own language, the way EPUBs do. Source must be "opf": OPFTags reads nothing else.
func opfFiles(language string) []MediaFile {
	return []MediaFile{{
		Path: "C. J. Cutcliffe Hyne/The Lost Continent/The Lost Continent.epub",
		Tags: Tags{Source: "opf", Language: language},
	}}
}

// proseFiles is an ebook whose metadata CLAIMS one language and whose text
// reads as another — the disagreement this whole path exists to resolve.
func proseFiles(claim, prose string) []MediaFile {
	return []MediaFile{{
		Path: "Robert Louis Stevenson/Treasure Island/Treasure Island.epub",
		Tags: Tags{Source: "opf", Language: claim, TextLanguage: prose},
	}}
}

// The recorded language reaches the catalogue FOLDED, or the column keeps six
// spellings of one language and nothing downstream can query it.
func TestStatedLanguageIsFolded(t *testing.T) {
	if got := StatedLanguage(&Sidecar{Language: "en-US"}); got != "en" {
		t.Errorf("StatedLanguage(en-US) = %q, want en", got)
	}
	if got := StatedLanguage(&Sidecar{Language: "English"}); got != grouping.NormalizeLanguage("eng") {
		t.Errorf("two spellings of English disagreed after folding")
	}
	// A directory with no sidecar at all is the common case for a download, and
	// the gate calls straight through to here.
	if got := StatedLanguage(nil); got != "" {
		t.Errorf("StatedLanguage(nil) = %q, want empty", got)
	}
}

// Folded on the way out of the FILE too. EPUBs state "en-US" and "eng"
// as well as "en"; unfolded, each is a different language.
func TestFileLanguageIsFolded(t *testing.T) {
	for _, spelling := range []string{"en-US", "eng", "EN", "en-GB"} {
		if got := FileLanguage(opfFiles(spelling)); got != "en" {
			t.Errorf("FileLanguage(%q) = %q, want en", spelling, got)
		}
	}
	if got := FileLanguage(nil); got != "" {
		t.Errorf("FileLanguage(nil) = %q, want empty", got)
	}
}

// And on the way out of the PROSE, so a detected code and a stated one are
// comparable. DetectLanguage already emits folded codes; this is the guard that
// they stay that way through this layer.
func TestProseLanguageIsFolded(t *testing.T) {
	if got := ProseLanguage(proseFiles("ru", "en-US")); got != "en" {
		t.Errorf("ProseLanguage(en-US) = %q, want en", got)
	}
	if got := ProseLanguage(nil); got != "" {
		t.Errorf("ProseLanguage(nil) = %q, want empty", got)
	}
}

// THE ORDER IS THE POINT, and it is grounded rather than chosen: the prose is
// the book, the file's package document beats a sidecar written by whatever
// made the wrong match, and the sidecar is last because it is the only claim an
// audiobook has.
func TestLanguagePrefersTheProseThenTheFileThenTheSidecar(t *testing.T) {
	// `Treasure Island` claims ru and reads as English — a book that
	// contradicts itself, as real files do.
	d := DirectoryScan{Sidecar: &Sidecar{Language: "pl"}}
	if got := Language(d, proseFiles("ru", "en")); got != "en" {
		t.Errorf("prose lost to a claim: %q", got)
	}

	// No prose: the file's own statement beats the sidecar. Eight foreign EPUBs
	// state their language in their OPF and NOT ONE carries a sidecar saying so.
	if got := Language(d, opfFiles("es")); got != "es" {
		t.Errorf("the file's own claim lost to the sidecar: %q", got)
	}

	// An audiobook reaches none of the OPF path, so the sidecar is all there is.
	if got := Language(d, []MediaFile{{Path: "a/b/01.m4b"}}); got != "pl" {
		t.Errorf("the sidecar was not used when nothing else spoke: %q", got)
	}
}

// SILENCE IS AN ANSWER: an audio tag frame has no language field worth
// trusting, so an audiobook with no sidecar states nothing at all. A fold
// that guessed here would have ingest overwriting a good stored value with a
// bad one.
func TestLanguageIsEmptyWhenNothingStatesOne(t *testing.T) {
	d := DirectoryScan{}
	if got := Language(d, []MediaFile{{Path: "a/b/01.m4b"}}); got != "" {
		t.Errorf("Language with no evidence = %q, want empty", got)
	}
	if got := Language(d, nil); got != "" {
		t.Errorf("Language with no files = %q, want empty", got)
	}
}

// OPFTags takes the FIRST file carrying a package document and ignores the
// rest: one book, one statement about itself. A directory holding .epub,
// .azw3, .mobi and .pdf has exactly one of them able to speak.
func TestOPFTagsReadsOnlyThePackageDocument(t *testing.T) {
	files := []MediaFile{
		{Path: "b.azw3", Tags: Tags{Source: "filename", Language: "de"}},
		{Path: "b.epub", Tags: Tags{Source: "opf", Language: "en"}},
		{Path: "c.epub", Tags: Tags{Source: "opf", Language: "fr"}},
	}
	if got := OPFTags(files).Language; got != "en" {
		t.Errorf("OPFTags picked %q, want the first opf source (en)", got)
	}
	if got := OPFTags([]MediaFile{{Path: "01.m4b", Tags: Tags{Source: "id3"}}}); got.Language != "" {
		t.Errorf("an audiobook produced OPF tags: %+v", got)
	}
}
