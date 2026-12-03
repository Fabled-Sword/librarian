package scanner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Both fixtures are real Calibre files, byte for byte apart from a shortened
// description (Edgar Rice Burroughs's Under the Moons of Mars and Abraham Merritt's Quisante).
// A fixture written from what a
// Calibre OPF ought to look like would not have carried the raw HTML inside
// dc:description, and that is the part that broke.
const secretHistoryOPF = `<?xml version="1.0"  encoding="UTF-8"?>
<package version="2.0" xmlns="http://www.idpf.org/2007/opf" >
    <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
        <dc:title>Under the Moons of Mars</dc:title>
        <dc:language>eng</dc:language>
        <dc:identifier opf:scheme="goodreads">28698036</dc:identifier>
        <dc:creator opf:file-as="Burroughs, Edgar Rice" opf:role="aut">Edgar Rice Burroughs</dc:creator>
        <dc:identifier opf:scheme="ISBN">9780000000309</dc:identifier>
        <dc:date>2016-01-26</dc:date>
        <dc:description>Also available in <a href="https://books.example.com/1001" title="The Mad King: The Caspak Collection" rel="nofollow noopener">The Mad King: The Caspak Collection</a>.<br /><br /><i>Barsoom: Under the Moons of Mars</i> is a companion story to the original Barsoom trilogy.</dc:description>
        <meta content="8" name="calibre:rating"/>
        <meta content="The Barsoom Saga" name="calibre:series"/>
        <meta content="3.5" name="calibre:series_index"/>
        <guide>
                <reference href="Under the Moons of Mars - Edgar Rice Burroughs.jpg" type="cover" title="Cover"/>
            </guide>
        </metadata>
    </package>`

const quisanteOPF = `<?xml version="1.0"  encoding="UTF-8"?>
<package version="2.0" xmlns="http://www.idpf.org/2007/opf" >
    <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
        <dc:title>Quisante</dc:title>
        <dc:language>eng</dc:language>
        <dc:identifier opf:scheme="OpenLibrary">OL17381295W</dc:identifier>
        <dc:creator opf:file-as="Merritt, Abraham" opf:role="aut">Abraham Merritt</dc:creator>
        <dc:date>2013</dc:date>
        <guide>
                <reference href="Quisante - Abraham Merritt.jpg" type="cover" title="Cover"/>
            </guide>
        </metadata>
    </package>`

func writeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAStandaloneOPFIsReadWithEveryIdentifierItNames(t *testing.T) {
	p := writeFile(t, t.TempDir(), "Under the Moons of Mars - Edgar Rice Burroughs.opf", secretHistoryOPF)

	got, err := ReadPackageFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Title != "Under the Moons of Mars" || got.Artist != "Edgar Rice Burroughs" || got.Year != "2016" {
		t.Errorf("title %q, author %q, year %q", got.Title, got.Artist, got.Year)
	}
	if got.Series != "The Barsoom Saga" || got.SeriesIndex != "3.5" {
		t.Errorf("series %q #%q", got.Series, got.SeriesIndex)
	}
	want := map[string]string{"goodreads": "28698036", "isbn13": "9780000000309"}
	for _, id := range got.Identifiers {
		if want[id.Scheme] == id.Value {
			delete(want, id.Scheme)
		}
	}
	if len(want) != 0 {
		t.Errorf("missing identifiers %v; got %v", want, got.Identifiers)
	}
	if got.Source != "opf-file" {
		t.Errorf("source = %q", got.Source)
	}
}

// The linked and italicised titles are words in the description. A string
// field skips child elements and their text, and kept "Also available in . is
// a companion story".
func TestADescriptionWrittenAsHTMLKeepsItsWords(t *testing.T) {
	p := writeFile(t, t.TempDir(), "x.opf", secretHistoryOPF)
	got, err := ReadPackageFile(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Also available in The Mad King: The Caspak Collection",
		"Barsoom: Under the Moons of Mars is a companion story",
	} {
		if !strings.Contains(got.Description, want) {
			t.Errorf("description %q lacks %q", got.Description, want)
		}
	}
	if strings.ContainsAny(got.Description, "<>") {
		t.Errorf("markup left in: %q", got.Description)
	}
}

func TestAnEscapedHTMLDescriptionIsStrippedToo(t *testing.T) {
	opf := strings.Replace(quisanteOPF, "<dc:date>",
		"<dc:description>&lt;p&gt;The final &lt;i&gt;installment&lt;/i&gt;.&lt;/p&gt;</dc:description><dc:date>", 1)
	got, err := ReadPackageFile(writeFile(t, t.TempDir(), "x.opf", opf))
	if err != nil {
		t.Fatal(err)
	}
	if got.Description != "The final installment ." {
		t.Errorf("description = %q", got.Description)
	}
}

// An OpenLibrary WORK id names every edition at once, so it is not this file's
// edition identifier. Only an edition id (OL…M) is.
func TestAnOpenLibraryWorkIDIsNotTakenAsTheEditions(t *testing.T) {
	got, err := ReadPackageFile(writeFile(t, t.TempDir(), "x.opf", quisanteOPF))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Identifiers) != 0 {
		t.Errorf("identifiers = %v, want the work id left out", got.Identifiers)
	}

	edition := strings.Replace(quisanteOPF, "OL17381295W", "OL24381235M", 1)
	got, err = ReadPackageFile(writeFile(t, t.TempDir(), "y.opf", edition))
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Identifiers) != 1 || got.Identifiers[0] != (Identifier{Scheme: "olid", Value: "OL24381235M"}) {
		t.Errorf("identifiers = %v, want the edition id", got.Identifiers)
	}
}

// The walk reads it, and a folder holding two reads as holding none: nothing
// says which of them describes the file that is here.
func TestTheWalkReadsTheOPFAndRefusesToChooseBetweenTwo(t *testing.T) {
	root := t.TempDir()
	one := filepath.Join(root, "Edgar Rice Burroughs", "Under the Moons of Mars")
	two := filepath.Join(root, "Abraham Merritt", "Quisante")
	for _, d := range []string{one, two} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, one, "Under the Moons of Mars - Edgar Rice Burroughs.opf", secretHistoryOPF)
	writeFile(t, two, "Quisante - Abraham Merritt.opf", quisanteOPF)
	writeFile(t, two, "metadata.opf", secretHistoryOPF)

	dirs, err := ScanRoot(context.Background(), root, Options{Format: "ebook"})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]DirectoryScan{}
	for _, d := range dirs {
		by[d.AbsDir] = d
	}
	if pkg := by[one].Package(); pkg == nil || pkg.Title != "Under the Moons of Mars" {
		t.Errorf("one OPF: package = %+v", pkg)
	}
	if pkg := by[two].Package(); pkg != nil {
		t.Errorf("two OPFs: package = %q, want neither chosen", pkg.Title)
	}
	if len(by[two].PackageFiles) != 2 {
		t.Errorf("two OPFs read as %d", len(by[two].PackageFiles))
	}
}

// The shape a downloader that files books with Calibre metadata writes: one
// metadata.opf beside the book, authors and narrators told apart by role.
const handedOffOPF = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" unique-identifier="uuid_id" version="2.0">
  <metadata xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:opf="http://www.idpf.org/2007/opf">
    <dc:identifier id="uuid_id" opf:scheme="uuid">0b0c5b9e-5f0a-5d8e-9a51-6f1f2b9c7d11</dc:identifier>
    <dc:identifier opf:scheme="HARDCOVER">379112</dc:identifier>
    <dc:identifier opf:scheme="ISBN">9780000000149</dc:identifier>
    <dc:title>Barchester Towers</dc:title>
    <dc:creator opf:file-as="Trollope, Anthony" opf:role="aut">Anthony Trollope</dc:creator>
    <dc:creator opf:role="nrt">Riley Shaw</dc:creator>
    <dc:language>en</dc:language>
    <dc:date>1989</dc:date>
    <meta name="calibre:series" content="Chronicles of Barsetshire"></meta>
    <meta name="calibre:series_index" content="8"></meta>
  </metadata>
</package>`

func scanDirs(t *testing.T, root string) map[string]DirectoryScan {
	t.Helper()
	dirs, err := ScanRoot(context.Background(), root, Options{Format: "audiobook"})
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]DirectoryScan{}
	for _, d := range dirs {
		by[d.AbsDir] = d
	}
	return by
}

func mkdir(t *testing.T, parts ...string) string {
	t.Helper()
	d := filepath.Join(parts...)
	if err := os.MkdirAll(d, 0o755); err != nil {
		t.Fatal(err)
	}
	return d
}

// A book that arrives with a metadata.opf naming it is described by it, the
// way a folder's metadata.json describes its book: the OPF is the only
// metadata such a book carries beyond its folder name and tags.
func TestAMetadataOPFThatNamesItsFolderIsTheFoldersSidecar(t *testing.T) {
	root := t.TempDir()
	dir := mkdir(t, root, "Anthony Trollope", "Barchester Towers")
	writeFile(t, dir, "metadata.opf", handedOffOPF)

	sc := scanDirs(t, root)[dir].Sidecar
	if sc == nil {
		t.Fatal("the OPF was not read as the folder's sidecar")
	}
	if sc.Title != "Barchester Towers" || strings.Join(sc.Authors, ",") != "Anthony Trollope" ||
		strings.Join(sc.Narrators, ",") != "Riley Shaw" ||
		strings.Join(sc.Series, ",") != "Chronicles of Barsetshire #8" || sc.Year != "1989" ||
		sc.ISBN != "9780000000149" || sc.Language != "en" {
		t.Errorf("sidecar = %+v", sc)
	}
}

// A narrator credited with opf:role="nrt" is not an author of the book.
func TestANarratorInAnOPFIsNotAnAuthor(t *testing.T) {
	got, err := ReadPackageFile(writeFile(t, t.TempDir(), "metadata.opf", handedOffOPF))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got.Creators, ",") != "Anthony Trollope" || got.Artist != "Anthony Trollope" {
		t.Errorf("creators = %v, artist = %q", got.Creators, got.Artist)
	}
	if strings.Join(got.Narrators, ",") != "Riley Shaw" {
		t.Errorf("narrators = %v", got.Narrators)
	}
}

// An OPF left beside a different book does not lend it its authors and series.
func TestAnOPFNamingAnotherBookIsNotTheFoldersSidecar(t *testing.T) {
	root := t.TempDir()
	dir := mkdir(t, root, "Abraham Merritt", "Quisante")
	writeFile(t, dir, "metadata.opf", secretHistoryOPF)

	d := scanDirs(t, root)[dir]
	if d.Package() == nil {
		t.Fatal("the OPF was not read at all")
	}
	if d.Sidecar != nil {
		t.Errorf("an OPF about Under the Moons of Mars became Quisante's sidecar: %+v", d.Sidecar)
	}
}

// metadata.json, where a folder has one, is still the sidecar: the OPF does not
// replace it.
func TestMetadataJSONStaysTheSidecarBesideAnOPF(t *testing.T) {
	root := t.TempDir()
	dir := mkdir(t, root, "Anthony Trollope", "Barchester Towers")
	writeFile(t, dir, "metadata.opf", handedOffOPF)
	writeFile(t, dir, "metadata.json", `{"title":"Barchester Towers","authors":["Anthony Trollope"],"narrators":["Quinn Harper"]}`)

	sc := scanDirs(t, root)[dir].Sidecar
	if sc == nil || strings.Join(sc.Narrators, ",") != "Quinn Harper" {
		t.Errorf("sidecar = %+v, want metadata.json's", sc)
	}
}

// Librarian's own metadata.opf restates the catalogue. Read back as a claim it
// would make every guess the catalogue holds look like something the files
// said, so the walk leaves it out of the evidence entirely.
func TestLibrariansOwnOPFIsNotEvidence(t *testing.T) {
	root := t.TempDir()
	dir := mkdir(t, root, "Anthony Trollope", "Barchester Towers")
	own := strings.Replace(handedOffOPF, "</metadata>",
		`<meta name="`+OwnRecordMeta+`" content="{}"></meta></metadata>`, 1)
	writeFile(t, dir, "metadata.opf", own)

	got, err := ReadPackageFile(filepath.Join(dir, "metadata.opf"))
	if err != nil || !got.OwnRecord {
		t.Fatalf("own record not recognised: %+v, %v", got, err)
	}
	d := scanDirs(t, root)[dir]
	if len(d.PackageFiles) != 0 || d.Sidecar != nil {
		t.Errorf("our own OPF was read as evidence: packages %d, sidecar %+v",
			len(d.PackageFiles), d.Sidecar)
	}
}

// A folder is still arriving while it, or a hidden temp file in it, changed
// within ArrivalSettle. The book files' own mtimes cannot say so: a copy that
// keeps each file's original mtime makes a file renamed in a second ago look
// a year old.
func TestAFolderStillBeingWrittenIsArriving(t *testing.T) {
	root := t.TempDir()
	dir := mkdir(t, root, "Anthony Trollope", "Barchester Towers")
	writeFile(t, dir, "metadata.opf", handedOffOPF)
	arriving := func(o Options) bool {
		t.Helper()
		dirs, err := ScanRoot(context.Background(), root, o)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range dirs {
			if d.AbsDir == dir {
				return d.Arriving
			}
		}
		t.Fatal("the folder was not reported")
		return false
	}
	on := Options{Format: "audiobook", ArrivalSettle: time.Minute}

	if !arriving(on) {
		t.Error("a folder written a moment ago is not arriving")
	}
	if arriving(Options{Format: "audiobook"}) {
		t.Error("arriving with the check turned off")
	}

	settle(root)
	if arriving(on) {
		t.Error("a folder nothing has touched for an hour is arriving")
	}

	// A copy in progress: its hidden temp file is being written, and the
	// folder itself last changed when that temp was created.
	tmp := writeFile(t, dir, ".copying-0123-The Book.m4b", "partial")
	past := time.Now().Add(-time.Hour)
	if err := os.Chtimes(dir, past, past); err != nil {
		t.Fatal(err)
	}
	if !arriving(on) {
		t.Error("a folder with a temp file still being written is not arriving")
	}
	if err := os.Chtimes(tmp, past, past); err != nil {
		t.Fatal(err)
	}
	if arriving(on) {
		t.Error("an hour-old hidden file kept the folder arriving")
	}
}
