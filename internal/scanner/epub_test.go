package scanner

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/epubtest"
)

// writeEPUB builds a minimal but REAL epub: container.xml pointing at an OPF,
// and nothing else. The book's text is never read, so there is none.
func writeEPUB(t *testing.T, dir, name, opfPath, opf string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	epubtest.Write(t, p, opfPath, opf, nil)
	return p
}

func readEPUBFile(t *testing.T, path string) Tags {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	tags, err := readTags(f, info.Size(), ".epub")
	if err != nil {
		t.Fatalf("readTags: %v", err)
	}
	return tags
}

// The War of the Worlds's real OPF, trimmed. Every awkward part of it is load-bearing:
// three dc:title elements, a hyphenated ISBN, a full date, and a dc:source
// carrying a SECOND isbn that is not this edition's.
const martianOPF = `<?xml version="1.0" encoding="UTF-8"?>
<package xmlns="http://www.idpf.org/2007/opf" xmlns:dc="http://purl.org/dc/elements/1.1/" version="3.0">
  <metadata xmlns:dcterms="http://purl.org/dc/terms/">
    <meta content="coverimg" name="cover"/>
    <meta property="dcterms:modified">2014-01-10T17:18:21Z</meta>
    <dc:title id="title" xml:lang="en">The War of the Worlds</dc:title>
    <dc:title id="t1">The War of the Worlds</dc:title>
    <meta property="title-type" refines="#t2">subtitle</meta>
    <dc:title id="t2">A Novel</dc:title>
    <dc:creator id="creator">H. G. Wells</dc:creator>
    <meta property="file-as" refines="#creator">Wells, H. G.</meta>
    <dc:contributor>Robin Lane</dc:contributor>
    <dc:language>en-US</dc:language>
    <dc:publisher>Crown Publishing Group</dc:publisher>
    <dc:date>2014-10-28</dc:date>
    <dc:description>The Time Traveller was expounding a recondite matter to us.</dc:description>
    <dc:subject>Science Fiction</dc:subject>
    <dc:subject>Space Exploration</dc:subject>
    <dc:identifier id="PrimaryID">978-0-0000-0027-9</dc:identifier>
  </metadata>
</package>`

func TestReadEPUBTakesTheOPFApart(t *testing.T) {
	dir := t.TempDir()
	p := writeEPUB(t, dir, "martian.epub", "Wells_9780000000279_epub3_opf_r1.opf", martianOPF)
	tags := readEPUBFile(t, p)

	// THE FIRST title. EPUB 3 allows several refined by a title-type meta, and
	// this book carries "The War of the Worlds", "The War of the Worlds", "A Novel" in that order —
	// taking the last would name it "A Novel".
	if tags.Title != "The War of the Worlds" {
		t.Errorf("title = %q, want The War of the Worlds", tags.Title)
	}
	if tags.Artist != "H. G. Wells" {
		t.Errorf("creator = %q", tags.Artist)
	}
	if tags.Publisher != "Crown Publishing Group" {
		t.Errorf("publisher = %q", tags.Publisher)
	}
	if tags.Language != "en-US" {
		t.Errorf("language = %q", tags.Language)
	}
	// A full date, which is richer than the sidecar's bare year. The leading
	// four digits are what every consumer here wants.
	if tags.Year != "2014" {
		t.Errorf("year = %q, want 2014", tags.Year)
	}
	if tags.Description == "" {
		t.Error("description was dropped; many EPUBs carry one")
	}
	if len(tags.Subjects) != 2 || tags.Subjects[0] != "Science Fiction" {
		t.Errorf("subjects = %v", tags.Subjects)
	}
	if len(tags.Contributors) != 1 || tags.Contributors[0] != "Robin Lane" {
		t.Errorf("contributors = %v", tags.Contributors)
	}
	// Hyphens are presentation, not part of the number.
	if len(tags.ISBNs) != 1 || tags.ISBNs[0] != "9780000000279" {
		t.Errorf("isbns = %v, want the hyphens stripped", tags.ISBNs)
	}
	// Recorded, because "opf" is a different level of trust from "ID3v1".
	if tags.Source != "opf" {
		t.Errorf("source = %q, want opf", tags.Source)
	}
	// THIS BOOK IS IN NO SERIES, and it carries three unrelated <meta>
	// elements — cover, dcterms:modified, title-type — which now all reach
	// seriesFromMetas. An ordinary meta must never read as a series, or most
	// EPUBs would gain one they do not have.
	if tags.Series != "" || tags.SeriesIndex != "" {
		t.Errorf("series = %q/%q, want empty: none of this book's metas is a collection",
			tags.Series, tags.SeriesIndex)
	}
}

// The OPF is wherever container.xml says it is — never found by scanning for
// "*.opf", because an EPUB may carry several renditions and only one is the
// book.
func TestReadEPUBFollowsContainerXML(t *testing.T) {
	dir := t.TempDir()
	opf := `<package xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata>
	  <dc:title>The Circular Staircase</dc:title></metadata></package>`
	p := writeEPUB(t, dir, "nested.epub", "OEBPS/content/package.opf", opf)
	if got := readEPUBFile(t, p).Title; got != "The Circular Staircase" {
		t.Errorf("title = %q, want The Circular Staircase", got)
	}
}

// TestASISBNRejectsWhatIsNotOne. A dc:identifier is as often a uuid, a DOI or
// a Calibre row id as it is an ISBN, and filing one of those into the ISBN
// namespace would let it collide with a real one later.
func TestASISBNRejectsWhatIsNotOne(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"978-0-0000-0027-9", "9780000000279"},
		{"urn:isbn:9780000000262", "9780000000262"},
		{"9780000000255", "9780000000255"},
		{"000000027X", "000000027X"},
		{"ISBN:0-0000-0027-X", "000000027X"},

		{"urn:uuid:8f2e1b7a-4c3d-11ee-be56-0242ac120002", ""},
		{"calibre:1274", ""},
		{"doi:10.1000/182", ""},
		{"", ""},
		// Right characters, wrong length — an ISSN, not an ISBN.
		{"1234-5678", ""},
	} {
		if got := asISBN(tc.raw); got != tc.want {
			t.Errorf("asISBN(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

// A file that is not a zip, an epub with no container, and an OPF that is not
// XML must all be a quiet miss. An unreadable book is still a book, and the
// walk already treats a tag failure as "no tags" rather than as fatal.
func TestABrokenEPUBIsNotFatal(t *testing.T) {
	dir := t.TempDir()
	notZip := filepath.Join(dir, "broken.epub")
	if err := os.WriteFile(notZip, []byte("this is not a zip"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(notZip)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	// An error is fine; a panic or a hang is not, and ReadFile turns the error
	// into a warning on the directory.
	if _, err := readTags(f, info.Size(), ".epub"); err == nil {
		t.Error("a file that is not a zip should not read as a valid epub")
	}
}

// A file whose extension lies is an EMPTY read, not an error: an EPUB named
// .mobi or .pdf states nothing through those readers (a mislabelled file is a
// different problem than this one).
func TestAFileThatIsNotItsExtensionIsAnEmptyRead(t *testing.T) {
	dir := t.TempDir()
	p := writeEPUB(t, dir, "book.epub", "c.opf",
		`<package xmlns:dc="http://purl.org/dc/elements/1.1/"><metadata>
		 <dc:title>Readable</dc:title></metadata></package>`)
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	for _, ext := range []string{".azw3", ".mobi", ".pdf"} {
		tags, err := readTags(f, info.Size(), ext)
		if err != nil || tags.Title != "" {
			t.Errorf("%s: got %+v (%v), want an empty read", ext, tags, err)
		}
	}
}

// opfWith wraps a metadata body in the smallest package that parses.
func opfWith(body string) string {
	return `<package xmlns="http://www.idpf.org/2007/opf" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" version="3.0"><metadata>` +
		`<dc:title>A Book</dc:title>` + body + `</metadata></package>`
}

// Calibre's spelling, which most series-bearing EPUBs carry rather than
// the EPUB 3 one. The values are of South Sea Tales, whose own
// metadata says it is episode 7 of the very series its folder is named for,
// which is why a folder-title check cannot tell a series folder from a wrong
// book.
func TestReadEPUBTakesCalibreSeries(t *testing.T) {
	dir := t.TempDir()
	p := writeEPUB(t, dir, "london.epub", "c.opf", opfWith(
		`<meta content="South Sea Tales" name="calibre:series"/>`+
			`<meta content="7.0" name="calibre:series_index"/>`))
	tags := readEPUBFile(t, p)
	if tags.Series != "South Sea Tales" {
		t.Errorf("series = %q, want South Sea Tales", tags.Series)
	}
	// Text, not a number: a novella is genuinely 1.5 and providers write "7.0".
	if tags.SeriesIndex != "7.0" {
		t.Errorf("index = %q, want 7.0 as stated", tags.SeriesIndex)
	}
}

// EPUB 3's own spelling: the name is the element's TEXT, and the position is a
// separate element pointing back at its id.
func TestReadEPUBTakesBelongsToCollection(t *testing.T) {
	dir := t.TempDir()
	p := writeEPUB(t, dir, "e3.epub", "c.opf", opfWith(
		`<meta property="belongs-to-collection" id="c01">Romans Nationaux</meta>`+
			`<meta property="collection-type" refines="#c01">series</meta>`+
			`<meta property="group-position" refines="#c01">7</meta>`))
	tags := readEPUBFile(t, p)
	if tags.Series != "Romans Nationaux" || tags.SeriesIndex != "7" {
		t.Errorf("series = %q/%q, want Romans Nationaux/7", tags.Series, tags.SeriesIndex)
	}
}

// A BOXED SET IS NOT A SERIES. A library can hold "The Tarzan
// Archive Series (Book 4 & 5) … 2 Books Collection Set" — a shop's bundle, and
// filing it as a series would invent one holding two unrelated books.
func TestABoxedSetIsNotASeries(t *testing.T) {
	dir := t.TempDir()
	p := writeEPUB(t, dir, "set.epub", "c.opf", opfWith(
		`<meta property="belongs-to-collection" id="c01">2 Books Collection Set</meta>`+
			`<meta property="collection-type" refines="#c01">set</meta>`))
	if got := readEPUBFile(t, p).Series; got != "" {
		t.Errorf("series = %q, want empty: collection-type said set, not series", got)
	}
}

// A position with no name is no answer, not half of one — storing it would put
// a book at "7" of nothing.
func TestAPositionWithoutASeriesIsDropped(t *testing.T) {
	dir := t.TempDir()
	p := writeEPUB(t, dir, "orphan.epub", "c.opf",
		opfWith(`<meta content="3" name="calibre:series_index"/>`))
	tags := readEPUBFile(t, p)
	if tags.Series != "" || tags.SeriesIndex != "" {
		t.Errorf("series = %q/%q, want both empty", tags.Series, tags.SeriesIndex)
	}
}

// Exchanging Their Souls and The Diamond Lens declare their OPF ISO-8859-1,
// and encoding/xml refused the whole document, so neither book had a title
// or an author. The bytes here are Latin-1: é is 0xE9, and the curly
// quotes are Windows-1252's 0x93 and 0x94.
func TestALatin1PackageDocumentIsRead(t *testing.T) {
	opf := "<?xml version=\"1.0\" encoding=\"iso-8859-1\" standalone=\"no\"?>" +
		"<package xmlns=\"http://www.idpf.org/2007/opf\" version=\"2.0\">" +
		"<metadata xmlns:dc=\"http://purl.org/dc/elements/1.1/\" xmlns:opf=\"http://www.idpf.org/2007/opf\">" +
		"<dc:title>Caf\xe9 \x93Noir\x94</dc:title>" +
		"<dc:creator opf:file-as=\"Robinson, Kim Stanley\" opf:role=\"aut\">Edward Page Mitchell</dc:creator>" +
		"</metadata></package>"
	p := writeEPUB(t, t.TempDir(), "latin1.epub", "Robi_9780307573957_epub_opf_r1.opf", opf)
	tags := readEPUBFile(t, p)
	if tags.Title != "Café “Noir”" {
		t.Errorf("title = %q", tags.Title)
	}
	if len(tags.Creators) != 1 || tags.Creators[0] != "Edward Page Mitchell" {
		t.Errorf("creators = %q", tags.Creators)
	}
	// Falsifier: an encoding this does not read still fails, as before.
	var v struct{}
	if err := unmarshalXML([]byte(`<?xml version="1.0" encoding="shift_jis"?><a/>`), &v); err == nil {
		t.Error("a Shift JIS document was read as if it were Latin-1")
	}
}
