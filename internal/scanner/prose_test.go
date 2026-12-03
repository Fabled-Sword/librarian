package scanner

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// Reaching the prose inside an EPUB, which is the half of language detection
// that can fail quietly. grouping.DetectLanguage is tested on strings; these
// tests are about getting it the right string out of a zip.
//
// The failure this guards against is SILENT and total: resolve a manifest href
// against the wrong directory and every book comes back with no detected
// language at all — not an error, not a wrong answer, just a feature that never
// fires. Nothing downstream can tell that apart from "no book disagrees".

// chapter is enough running text to clear sampleProse's front-matter floor.
const chapter = "<html><body><p>The house at the end of the road was empty for " +
	"many years, and the children who lived in the village would not go near it. " +
	"There was a story that the man who had built it never left, and that he " +
	"waited in the dark for someone to open the door. It was not a story anyone " +
	"believed, but on winter evenings with the wind in the trees they told it " +
	"again, and each time it grew a little longer in the telling.</p></body></html>"

// epub builds an in-memory archive. Entries are given exactly as named, so a
// test can put the package document in a subdirectory and see whether hrefs
// resolve relative to it.
func epub(t *testing.T, entries map[string]string) *zip.Reader {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, body := range entries {
		f, err := w.Create(name)
		if err != nil {
			t.Fatalf("create %q: %v", name, err)
		}
		if _, err := f.Write([]byte(body)); err != nil {
			t.Fatalf("write %q: %v", name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatalf("reopen zip: %v", err)
	}
	return z
}

// THE CASE THAT FAILS SILENTLY. The package document sits at OEBPS/content.opf
// and its hrefs read "Text/ch1.xhtml", so resolving against the archive root
// looks for "Text/ch1.xhtml", finds nothing, and returns an empty sample.
func TestProseIsFoundRelativeToThePackageDocument(t *testing.T) {
	z := epub(t, map[string]string{
		"OEBPS/content.opf":    "<package/>",
		"OEBPS/Text/ch1.xhtml": chapter,
	})
	got := sampleProse(z, "OEBPS/content.opf",
		map[string]string{"c1": "Text/ch1.xhtml"}, []string{"c1"})
	if !strings.Contains(got, "the children who lived in the village") {
		t.Errorf("sample = %q; the chapter was not reached from the OPF's own directory", got)
	}
}

// Front matter is walked past by being SHORT, without anyone counting how many
// documents of it there are. A cover page and a dedication run to a few dozen
// characters; the verdict must come off the chapter.
func TestFrontMatterIsSkippedAndTheChapterIsRead(t *testing.T) {
	z := epub(t, map[string]string{
		"content.opf": "<package/>",
		"cover.xhtml": "<html><body><p>Cover</p></body></html>",
		"title.xhtml": "<html><body><p>Copyright © 2013</p></body></html>",
		"ch1.xhtml":   chapter,
	})
	got := sampleProse(z, "content.opf", map[string]string{
		"cv": "cover.xhtml", "ti": "title.xhtml", "c1": "ch1.xhtml",
	}, []string{"cv", "ti", "c1"})

	if strings.Contains(got, "Copyright") {
		t.Errorf("sample = %q; front matter was counted as prose", got)
	}
	if !strings.Contains(got, "winter evenings") {
		t.Errorf("sample = %q; the chapter was not reached", got)
	}
}

// A spine entry naming a file the archive does not hold is common in the wild.
// One bad entry must not cost the book its other documents — the loop skips,
// never aborts.
func TestAMissingSpineEntryDoesNotLoseTheRest(t *testing.T) {
	z := epub(t, map[string]string{
		"content.opf": "<package/>",
		"ch1.xhtml":   chapter,
	})
	got := sampleProse(z, "content.opf", map[string]string{
		"gone": "nowhere.xhtml", "c1": "ch1.xhtml",
	}, []string{"gone", "c1"})
	if !strings.Contains(got, "winter evenings") {
		t.Errorf("sample = %q; a missing spine entry aborted the walk", got)
	}
}

// Spine order, not manifest order. The manifest holds the cover image and the
// stylesheet as readily as chapter one, so a reader that walked it would sample
// whatever the packager happened to list first.
func TestOnlySpineItemsAreRead(t *testing.T) {
	z := epub(t, map[string]string{
		"content.opf": "<package/>",
		"ch1.xhtml":   chapter,
		"notes.xhtml": "<html><body><p>" + strings.Repeat("marginalia ", 60) + "</p></body></html>",
	})
	got := sampleProse(z, "content.opf", map[string]string{
		"c1": "ch1.xhtml", "nt": "notes.xhtml",
	}, []string{"c1"})
	if strings.Contains(got, "marginalia") {
		t.Errorf("sample = %q; a manifest item outside the spine was read", got)
	}
}

func TestResolveHrefAgainstThePackageDocument(t *testing.T) {
	for _, tc := range []struct{ opf, ref, want string }{
		{"OEBPS/content.opf", "Text/ch1.xhtml", "OEBPS/Text/ch1.xhtml"},
		{"content.opf", "ch1.xhtml", "ch1.xhtml"},
		// A manifest href is a URI reference, so it is percent-escaped and may
		// carry a fragment. Both name the same entry.
		{"OEBPS/content.opf", "Text/chapter%201.xhtml", "OEBPS/Text/chapter 1.xhtml"},
		{"OEBPS/content.opf", "Text/ch1.xhtml#start", "OEBPS/Text/ch1.xhtml"},
		{"OEBPS/content.opf", "../Text/ch1.xhtml", "Text/ch1.xhtml"},
	} {
		if got := resolveHref(tc.opf, tc.ref); got != tc.want {
			t.Errorf("resolveHref(%q, %q) = %q, want %q", tc.opf, tc.ref, got, tc.want)
		}
	}
}

// SCRIPT AND STYLE ARE DROPPED WHOLE, and this is the test with teeth. Their
// contents are not prose but are full of words, and CSS and JavaScript keywords
// are close enough to English to tilt a short sample toward it — which would
// read a foreign book as English and silence exactly the case the feature
// exists for.
func TestScriptAndStyleAreNotProse(t *testing.T) {
	got := stripMarkup(`<style>.the { font: on; }</style>` +
		`<script>var the = "of and to in that"; </script>` +
		`<p>Real text</p>`)
	for _, leaked := range []string{"var", "font", "{"} {
		if strings.Contains(got, leaked) {
			t.Errorf("stripMarkup leaked %q from a script or style block: %q", leaked, got)
		}
	}
	if !strings.Contains(got, "Real text") {
		t.Errorf("stripMarkup dropped the prose along with the markup: %q", got)
	}
}

// A tag boundary is a WORD boundary. "<p>end</p><p>Start" must not read as one
// word "endStart", which loses two tokens and invents a third that is in no
// language's list.
func TestTagsBecomeSpacesNotNothing(t *testing.T) {
	got := stripMarkup("<p>end</p><p>Start</p>")
	if strings.Contains(got, "endStart") {
		t.Errorf("stripMarkup welded two words together: %q", got)
	}
	if !strings.Contains(got, "end") || !strings.Contains(got, "Start") {
		t.Errorf("stripMarkup = %q, want both words present", got)
	}
}

func TestEntitiesBecomeTheCharactersAReaderSees(t *testing.T) {
	if got := stripMarkup("<p>caf&#233; &amp; cr&egrave;me</p>"); !strings.Contains(got, "café & crème") {
		t.Errorf("stripMarkup = %q, want the decoded text", got)
	}
}

// Malformed markup cannot cost the sample. A great many EPUBs are not
// well-formed, and this is why the reduction is a scan rather than an XML
// parse — encoding/xml would refuse the document outright.
func TestUnterminatedMarkupStillYieldsWhatItHad(t *testing.T) {
	if got := stripMarkup("<p>Real text</p><p"); !strings.Contains(got, "Real text") {
		t.Errorf("stripMarkup = %q; an unclosed tag discarded the prose before it", got)
	}
	if got := stripMarkup("<script>never closed"); strings.Contains(got, "never closed") {
		t.Errorf("stripMarkup = %q; an unclosed script block leaked its contents", got)
	}
}
