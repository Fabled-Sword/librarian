package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

// Every creator, not the first: a co-authored book names both, and a check
// that read only one would call The Lighthouse at the End of the World misfiled under Jules Verne.
func TestEmbeddedReadsEveryCreatorOfAnEPUB(t *testing.T) {
	opf := `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/">
    <dc:title>The Lighthouse at the End of the World</dc:title>
    <dc:creator>Guy de Maupassant</dc:creator>
    <dc:creator>Jules Verne</dc:creator>
  </metadata>
</package>`
	p := writeEPUB(t, t.TempDir(), "blade.epub", "content.opf", opf)

	got, err := Embedded(p)
	if err != nil {
		t.Fatal(err)
	}
	if a := got.Authors; len(a) != 2 || a[0] != "Guy de Maupassant" || a[1] != "Jules Verne" {
		t.Errorf("authors = %q, want both creators in order", a)
	}
	if got.Title != "The Lighthouse at the End of the World" {
		t.Errorf("title = %q, want the dc:title", got.Title)
	}
}

// A file that names nobody is not an error — it is no witness, which is the
// ordinary state of an untagged rip.
func TestEmbeddedOfAnUntaggedFileIsNothing(t *testing.T) {
	p := filepath.Join(t.TempDir(), "track.mp3")
	if err := os.WriteFile(p, []byte("no tags in here at all, just bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := Embedded(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Authors) != 0 || got.Title != "" {
		t.Errorf("witness = %+v, want nothing", got)
	}
}

func TestEmbeddedOfAMissingFileIsAnError(t *testing.T) {
	if _, err := Embedded(filepath.Join(t.TempDir(), "gone.epub")); err == nil {
		t.Error("no error for a file that is not there")
	}
}

// A MOBI names its book as an EPUB does, so a MOBI filed under the wrong
// book's folder can still be told apart. A PDF's title field is the printing
// software's, and stays unread.
func TestAnEbookNamesItsBookAndAPDFDoesNot(t *testing.T) {
	tags := Tags{Title: "The Outlaw of Torn", Creators: []string{"Edgar Rice Burroughs"}}
	for _, ext := range []string{".epub", ".mobi", ".AZW3"} {
		if got := WitnessOf(ext, tags).Title; got != "The Outlaw of Torn" {
			t.Errorf("%s: title = %q, want the book's own", ext, got)
		}
	}
	if got := WitnessOf(".pdf", Tags{Title: "Microsoft Word - draft.docx"}).Title; got != "" {
		t.Errorf("pdf: title = %q, want none", got)
	}
	// And audio still reads its album, never its track title.
	if got := WitnessOf(".mp3", Tags{Title: "Chapter 01", Album: "The Outlaw of Torn"}).Title; got != "The Outlaw of Torn" {
		t.Errorf("mp3: title = %q, want the album", got)
	}
}
