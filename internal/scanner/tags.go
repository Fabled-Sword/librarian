// Package scanner reads what is on disk and turns it into the facts the
// grouping engine and the catalogue need: per-file identity, tags, a probe, and
// candidate assemblies.
//
// It owns FILES. It deliberately does not decide which files constitute a book —
// that is internal/grouping's job, and keeping the two apart is what stops path
// layout leaking back into identity.
//
// Tag and container parsing is written here rather than imported. That is a
// deliberate call and the reason is narrow: the audio_stream_sha256 fingerprint
// needs the byte OFFSET where audio payload begins — past an ID3v2 header, past
// FLAC metadata blocks, at the mdat atom — and no tag library exposes it. Once
// that parsing exists the tags are a few dozen more lines off the same buffers,
// and the module keeps exactly one dependency.
package scanner

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"html"
	"io"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// OwnRecordMeta names the <meta> element that carries Fabled Librarian's own
// record of a book inside the metadata.opf it writes. Its presence is how a
// scan tells that file from one another program wrote.
const OwnRecordMeta = "fabledlibrarian:record"

// Tags is what the grouping signals and the metadata subsystem read off a file.
// Fields are empty when absent; absence is a fact the engine treats as SILENT
// rather than as disagreement, so it must not be faked.
type Tags struct {
	Title       string
	Album       string
	Artist      string
	AlbumArtist string
	Composer    string // narrator, in every audiobook tagger seen in the wild
	Genre       string
	Year        string
	Track       string // "7" or "7/38"
	Disc        string

	// Below here is what an EPUB's OPF states and an audio tag frame has no
	// room for. One struct for "what this file says about itself", rather than
	// two that callers would have to choose between.
	//
	// An EPUB nearly always states a title, a creator and a language; most
	// carry a publisher and a date, and many a description, a contributor, an
	// identifier that is really an ISBN, or a subject. A file that is not a
	// readable zip is a quiet miss.
	Publisher string
	// Language is what the package document CLAIMS, verbatim.
	Language string
	// TextLanguage is what the book's own prose turns out to be in, detected
	// from a sample of the spine rather than from any claim.
	//
	// The two are separate fields because their DISAGREEMENT is the useful
	// signal: Audiobookshelf matching an English book to a foreign edition
	// writes a foreign Language over English prose, and collapsing these into
	// one field would destroy the only evidence that happened. Empty when the
	// sample did not support a verdict, which is a real answer and not an error.
	TextLanguage string
	Description  string
	Subjects     []string
	Contributors []string
	// ISBNs are the dc:identifier values that turned out to BE ISBNs. An OPF
	// identifier is just as often a uuid, a DOI or a Calibre row id, so the
	// filtering happens here where the format is known rather than in ingest.
	ISBNs []string
	// Identifiers is every dc:identifier whose KIND could be told, ISBNs
	// included: a Goodreads, OpenLibrary or Google Books id says which book
	// this is as plainly as an ISBN does, and the ISBN-only reading threw
	// those away. Standalone Calibre OPFs carry Goodreads ids most often,
	// then ISBNs, OpenLibrary and Google Books ids.
	Identifiers []Identifier

	// Creators is every dc:creator, where Artist is only the first.
	//
	// Co-authorship is why both exist. "Edgar Rice Burroughs" filed under his own
	// folder is not a misfiled book when the file also names Agnes Ward —
	// and a check reading only the first creator calls it one.
	Creators []string
	// Narrators are the package's creators and contributors with the MARC
	// relator role "nrt". Kept out of Creators, which answers "who wrote it".
	Narrators []string
	// Subtitle is dc:subtitle: not in OPF 2.0, but Audiobookshelf writes and
	// reads it.
	Subtitle string
	// OwnRecord is set when the package carries Fabled Librarian's own record
	// (see OwnRecordMeta). Such a file is a projection of the catalogue, so a
	// scan never reads it back as evidence about the book.
	OwnRecord bool

	// Series is what the book says it belongs to, and where in it.
	//
	// Some EPUBs carry `calibre:series`, a few carry EPUB 3's
	// `belongs-to-collection`, and most carry NEITHER. That gap is the reason this is a useful field and NOT a
	// source of truth: without series, a folder named for a series is easily
	// mistaken for a mislabeled book.
	//
	// The sparsity cuts both ways: where it IS stated it is authoritative, and
	// it is the only thing that can put an ebook in a series at all. The ebook
	// library is filed flat as Author/Book, so FiledSeries reaches none of it.
	Series string
	// SeriesIndex is the position as STATED — "7", "7.0", "1.5". Kept as text
	// because a novella is genuinely 1.5 and a provider writes it either way.
	SeriesIndex string

	// Source records which tag block the values came from. Kept because
	// "ID3v1 only" is a meaningfully different level of trust from "ID3v2",
	// and because some directories have nothing else.
	Source string
}

// Identifier is one dc:identifier, with its scheme in the catalogue's own
// vocabulary (identifier_schemes): isbn10, isbn13, goodreads, olid,
// google_books, asin.
type Identifier struct {
	Scheme string
	Value  string
}

func (t Tags) empty() bool {
	return t.Title == "" && t.Album == "" && t.Artist == "" &&
		t.AlbumArtist == "" && t.Track == ""
}

// readTags dispatches on extension. Container sniffing would be better and is
// not worth it here: the scanner already filters by extension to decide what is
// media at all, so a mislabelled file is a different problem than this one.
func readTags(f *os.File, size int64, ext string) (Tags, error) {
	switch strings.ToLower(ext) {
	case ".mp3":
		t, err := readID3v2(f)
		if err == nil && !t.empty() {
			return t, nil
		}
		// ID3v1 is not a historical curiosity to skip: some directories
		// carry tags ONLY in the 128-byte trailer, and a
		// v2-only reader reports it as untagged and drops to filenames for
		// nothing.
		return readID3v1(f, size)
	case ".flac":
		return readFLACComment(f)
	case ".m4a", ".m4b", ".mp4":
		return readMP4Tags(f, size)
	case ".epub":
		return readEPUB(f, size)
	case ".mobi", ".azw3", ".azw":
		// One container, three names: AZW3 is KF8 in the same PalmDB wrapper,
		// with the same MOBI header and EXTH block (ebookmeta.go), and
		// AZW is MOBI under Amazon's older name.
		return readMOBI(f, size)
	case ".ogg", ".opus":
		return readOggComment(f)
	case ".pdf":
		return readPDF(f, size)
	}
	return Tags{}, nil
}

// maxOPFBytes bounds the package document.
//
// A real OPF is a few kilobytes — even a large one is under 200 KB. This is not a guess at a normal size but a refusal to read an
// unbounded amount out of an archive whose header claimed otherwise.
const maxOPFBytes = 4 << 20

// The bounds on reading a book's own prose.
//
// Every one of these is a REFUSAL rather than a guess at a normal size. This is
// the first thing in the scanner that opens the payload instead of the
// container, and readTags runs on every file on every scan (see ReadFile) —
// ahead of the KnownHashes reuse, which skips hashing and not tag reading. So
// this cost is paid per EPUB per scan, and it is bounded here rather than
// cached: the package document is already re-parsed unconditionally on that same
// path, which makes this a constant factor on existing work rather than a new
// class of it.
const (
	// maxSpineDocs is how many documents are opened before giving up. A sample
	// is not improved by reading the whole novel.
	maxSpineDocs = 12
	// maxDocBytes bounds ONE decompressed document, so an archive whose header
	// claims a chapter is a gigabyte does not get to say so.
	maxDocBytes = 1 << 20
	// wantSampleBytes is the amount of stripped text that counts as enough.
	wantSampleBytes = 16 << 10
	// minDocChars is the stripped length below which a document is passed over
	// as front matter rather than counted.
	minDocChars = 200
)

// sampleProse reads enough of a book's text to tell what language it is in.
//
// IN SPINE ORDER, not manifest order: the manifest is a bag of files that holds
// the cover image and the stylesheet beside chapter one, while the spine is the
// reading order the publisher declared.
//
// Short documents are SKIPPED rather than counted, which is how this walks past
// front matter without needing to know how much of it there is. A cover page, a
// title page and a dedication run to a few dozen characters each; a verdict read
// off "Copyright © 2013 by the author" would be a verdict about a copyright
// line, and English boilerplate at the front of a translated novel is exactly
// the trap. A chapter runs to thousands.
//
// Every failure is a SKIP, never an error. A spine entry naming a file the
// archive does not hold is common in the wild, and one bad entry must not cost
// the book its other eleven.
func sampleProse(z *zip.Reader, opf string, href map[string]string, order []string) string {
	var b strings.Builder
	opened := 0
	for _, id := range order {
		if b.Len() >= wantSampleBytes || opened >= maxSpineDocs {
			break
		}
		h := href[id]
		if h == "" {
			continue
		}
		rc, err := z.Open(resolveHref(opf, h))
		if err != nil {
			continue
		}
		raw, err := io.ReadAll(io.LimitReader(rc, maxDocBytes))
		// Closed explicitly rather than deferred: a defer in a loop holds every
		// handle open until the function returns, and this loop opens twelve.
		rc.Close()
		if err != nil {
			continue
		}
		opened++
		text := strings.TrimSpace(stripMarkup(string(raw)))
		if len(text) < minDocChars {
			continue
		}
		b.WriteString(text)
		b.WriteByte('\n')
	}
	return b.String()
}

// resolveHref turns a manifest href into the name the archive stores it under.
//
// RELATIVE TO THE PACKAGE DOCUMENT, which is the part that is easy to get wrong
// and silent when wrong: the OPF usually sits at `OEBPS/content.opf` and its
// hrefs read `Text/chapter1.xhtml`, so resolving them against the archive root
// finds nothing and every book comes back with no detected language at all.
//
// Percent-escapes are undone and fragments dropped because a manifest href is a
// URI reference — `chapter%201.xhtml#start` names the entry `chapter 1.xhtml`.
func resolveHref(opf, ref string) string {
	if unescaped, err := url.PathUnescape(ref); err == nil {
		ref = unescaped
	}
	if i := strings.IndexAny(ref, "#?"); i >= 0 {
		ref = ref[:i]
	}
	if dir := path.Dir(opf); dir != "." && dir != "/" {
		return path.Clean(dir + "/" + ref)
	}
	return path.Clean(ref)
}

// stripMarkup reduces an XHTML document to the words a reader would see.
//
// Deliberately not an XML parse. A great many EPUBs in the wild are not
// well-formed, and encoding/xml would refuse them outright — losing the sample
// over a stray `&` in the publisher's boilerplate. This cannot fail.
//
// <script> and <style> are dropped WHOLE. Their contents are not prose but are
// full of words, and CSS selectors and JavaScript keywords are close enough to
// English to tilt the count on a short sample.
//
// Every tag becomes a SPACE rather than nothing: `<p>end</p><p>Start` must not
// read as one word "endStart", which would cost two tokens and invent a third.
func stripMarkup(s string) string {
	var b strings.Builder
	b.Grow(len(s) / 2)
	for i := 0; i < len(s); {
		if s[i] != '<' {
			b.WriteByte(s[i])
			i++
			continue
		}
		end := i + 8
		if end > len(s) {
			end = len(s)
		}
		switch lower := strings.ToLower(s[i:end]); {
		case strings.HasPrefix(lower, "<script"):
			i = skipElement(s, i, "script")
		case strings.HasPrefix(lower, "<style"):
			i = skipElement(s, i, "style")
		default:
			j := strings.IndexByte(s[i:], '>')
			if j < 0 {
				// An unclosed '<' is the end of anything readable.
				return html.UnescapeString(b.String())
			}
			b.WriteByte(' ')
			i += j + 1
		}
	}
	return html.UnescapeString(b.String())
}

// skipElement returns the index just past an element's closing tag, or the end
// of the document when it never closes.
func skipElement(s string, i int, name string) int {
	rest := strings.ToLower(s[i:])
	end := strings.Index(rest, "</"+name)
	if end < 0 {
		return len(s)
	}
	j := strings.IndexByte(s[i+end:], '>')
	if j < 0 {
		return len(s)
	}
	return i + end + j + 1
}

// readEPUB reads the Dublin Core block out of an EPUB's package document.
//
// An EPUB is a zip. `META-INF/container.xml` names the OPF, and the OPF carries
// the metadata. Only those two entries are read; the book's text is never
// touched.
// opfMeta is one <meta> element, in BOTH of the spellings that exist.
//
// EPUB 2 and Calibre write `<meta name="calibre:series" content="Name"/>` —
// the value is an attribute. EPUB 3 writes `<meta property="belongs-to-
// collection" id="c01">Name</meta>` and refines it with siblings that point
// back at the id. One struct reads both rather than two parsers that could
// disagree about which one a file is using.
type opfMeta struct {
	Name     string `xml:"name,attr"`
	Content  string `xml:"content,attr"`
	Property string `xml:"property,attr"`
	Refines  string `xml:"refines,attr"`
	ID       string `xml:"id,attr"`
	Value    string `xml:",chardata"`
}

// seriesFromMetas is the series a book says it belongs to, and where in it.
//
// EPUB 3 FIRST, for one reason that matters: it carries a `collection-type`,
// which is the only thing that can say "this is a boxed SET, not a series".
// A library can hold `Tarzan Series (Book 4 & 5) …
// 2 Books Collection Set` — a shop's bundle. Filing that as a series would
// invent one and put two unrelated books in it.
//
// Empty for most EPUBs, which is the whole reason this is
// a useful signal and not a source of truth.
func seriesFromMetas(metas []opfMeta) (name, index string) {
	for _, m := range metas {
		if !strings.EqualFold(m.Property, "belongs-to-collection") {
			continue
		}
		n := strings.TrimSpace(m.Value)
		if n == "" {
			continue
		}
		if t := refinedBy(metas, m.ID, "collection-type"); t != "" && !strings.EqualFold(t, "series") {
			continue
		}
		return n, refinedBy(metas, m.ID, "group-position")
	}
	// Calibre's spelling, which is what most series-bearing EPUBs carry
	// rather than belongs-to-collection.
	for _, m := range metas {
		switch {
		case strings.EqualFold(m.Name, "calibre:series"):
			if n := strings.TrimSpace(m.Content); n != "" {
				name = n
			}
		case strings.EqualFold(m.Name, "calibre:series_index"):
			index = strings.TrimSpace(m.Content)
		}
	}
	// A position with no series is not half an answer, it is no answer — and
	// storing one would put a book at "7" of nothing.
	if name == "" {
		return "", ""
	}
	return name, index
}

// refinedBy is the value of the meta that REFINES the element with this id.
//
// EPUB 3's refinement pointer is written "#id", and an element with no id can
// be refined by nothing — so an empty id matches nothing rather than matching
// every unrefined meta in the file.
func refinedBy(metas []opfMeta, id, property string) string {
	if id == "" {
		return ""
	}
	for _, m := range metas {
		if strings.EqualFold(m.Property, property) && strings.TrimPrefix(m.Refines, "#") == id {
			return strings.TrimSpace(m.Value)
		}
	}
	return ""
}

func readEPUB(f *os.File, size int64) (Tags, error) {
	z, err := zip.NewReader(f, size)
	if err != nil {
		return Tags{}, err
	}
	path, err := opfPath(z)
	if err != nil {
		return Tags{}, err
	}
	rc, err := z.Open(path)
	if err != nil {
		return Tags{}, err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxOPFBytes))
	if err != nil {
		return Tags{}, err
	}
	pkg, t, err := parsePackage(raw)
	if err != nil {
		return Tags{}, err
	}

	// WHAT THE BOOK IS WRITTEN IN, as opposed to what it says it is written in.
	//
	// Last, and the only part of this function that opens anything beyond the
	// package document. A book whose text cannot be reached — an encrypted
	// container, a spine that names files the archive does not hold — still
	// keeps every field above, because this returns "" rather than an error.
	// The claim and the prose are kept in separate fields on purpose: their
	// disagreement is the evidence that a matcher wrote a foreign edition's
	// metadata over an English book.
	href := make(map[string]string, len(pkg.Manifest.Items))
	for _, it := range pkg.Manifest.Items {
		href[it.ID] = it.Href
	}
	order := make([]string, 0, len(pkg.Spine.ItemRefs))
	for _, ref := range pkg.Spine.ItemRefs {
		order = append(order, ref.IDRef)
	}
	t.TextLanguage = grouping.DetectLanguage(sampleProse(z, path, href, order))
	return t, nil
}

// ReadPackageFile reads an OPF package document sitting on its own beside a
// book — Calibre writes one as `Title - Author.opf` or `metadata.opf`.
//
// THE SAME FORMAT AS THE ONE INSIDE AN EPUB, so the same parser. It is the
// IDPF/W3C package document (OPF 2.0.1, or EPUB 3's): Dublin Core metadata,
// `opf:scheme` on each identifier, and Calibre's own `calibre:series` meta for
// what the standard has no field for. Only the prose is missing, since there
// is no book inside to read.
//
// A CLAIM, like the sidecar: it describes whichever copy Calibre last saw in
// this folder, which is not always the file that is here now.
func ReadPackageFile(path string) (Tags, error) {
	f, err := os.Open(path)
	if err != nil {
		return Tags{}, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxOPFBytes))
	if err != nil {
		return Tags{}, err
	}
	_, t, err := parsePackage(raw)
	if err != nil {
		return Tags{}, err
	}
	t.Source = "opf-file"
	return t, nil
}

// packageDoc is the part of an OPF package document this package reads.
type packageDoc struct {
	Metadata struct {
		// Namespaces are deliberately not pinned in these tags. encoding/xml
		// then matches on LOCAL NAME, which is what makes this work across
		// the two Dublin Core namespaces and the packagers that bind the
		// prefix in unusual places.
		Titles       []string        `xml:"title"`
		Subtitle     string          `xml:"subtitle"`
		Creators     []opfCreator    `xml:"creator"`
		Contributors []opfCreator    `xml:"contributor"`
		Publisher    string          `xml:"publisher"`
		Language     string          `xml:"language"`
		Description  innerXML        `xml:"description"`
		Dates        []string        `xml:"date"`
		Subjects     []string        `xml:"subject"`
		Identifiers  []opfIdentifier `xml:"identifier"`
		// NOTHING here was read before: the struct had no `meta` at all,
		// so calibre:series was unreachable however many files carried it.
		// That absence is what let a series folder be mistaken for a
		// mislabeled book.
		Metas []opfMeta `xml:"meta"`
	} `xml:"metadata"`
	// The manifest names every file in the book; the spine says which of
	// them are the reading order, and in what order. Both are needed to
	// reach the PROSE — the manifest alone would offer the cover image and
	// the stylesheet as readily as chapter one.
	Manifest struct {
		Items []struct {
			ID        string `xml:"id,attr"`
			Href      string `xml:"href,attr"`
			MediaType string `xml:"media-type,attr"`
			// EPUB 3 marks the cover with properties="cover-image".
			Properties string `xml:"properties,attr"`
		} `xml:"item"`
	} `xml:"manifest"`
	Spine struct {
		ItemRefs []struct {
			IDRef string `xml:"idref,attr"`
		} `xml:"itemref"`
	} `xml:"spine"`
}

// innerXML keeps an element's raw content, markup included.
type innerXML struct {
	Inner string `xml:",innerxml"`
}

// descriptionText reads a dc:description as the words a person would see.
//
// NOT AS A PLAIN STRING, and the difference shows on a real shelf.
// Calibre writes the description as HTML elements straight inside the
// XML — `Also available in <a href="…">The Mad King</a>.<br /><i>Barsoom:
// Under the Moons of Mars</i> is a companion story…` — and encoding/xml, asked for a
// string, silently skips child elements AND their text. That reading kept
// "Also available in . is a companion story", losing every linked and
// italicised title. Other packagers escape the same HTML instead
// (`&lt;p&gt;`); that is unescaped first so its tags are stripped too.
func descriptionText(inner string) string {
	s := inner
	if !strings.Contains(s, "<") {
		s = html.UnescapeString(s)
	}
	return strings.Join(strings.Fields(stripMarkup(s)), " ")
}

// opfCreator is one dc:creator or dc:contributor. The role is OPF 2's
// `opf:role` attribute, or EPUB 3's `role` meta refining the element's id.
type opfCreator struct {
	ID    string `xml:"id,attr"`
	Role  string `xml:"role,attr"`
	Value string `xml:",chardata"`
}

// role is the creator's MARC relator code, lower-cased, or "" when none is given.
func (c opfCreator) role(metas []opfMeta) string {
	if r := strings.TrimSpace(c.Role); r != "" {
		return strings.ToLower(r)
	}
	return strings.ToLower(refinedBy(metas, c.ID, "role"))
}

// opfIdentifier is one dc:identifier. The scheme attribute is OPF 2's
// `opf:scheme`; matched on local name, like everything else here, so the
// prefix a packager bound does not matter. EPUB 3 dropped the attribute in
// favour of a `urn:isbn:` prefix, which asISBN already reads.
type opfIdentifier struct {
	Scheme string `xml:"scheme,attr"`
	Value  string `xml:",chardata"`
}

// parsePackage reads an OPF package document's metadata into Tags.
func parsePackage(raw []byte) (packageDoc, Tags, error) {
	var pkg packageDoc
	if err := unmarshalXML(raw, &pkg); err != nil {
		return pkg, Tags{}, err
	}
	m := pkg.Metadata

	t := Tags{Source: "opf"}
	// The FIRST title, never the last. EPUB 3 allows several, refined by a
	// `title-type` meta: The War of the Worlds carries "The War of the Worlds", "The War of the Worlds" and
	// "A Novel" in that order, so taking the last would name the book "A Novel".
	if len(m.Titles) > 0 {
		t.Title = strings.TrimSpace(m.Titles[0])
	}
	// EVERY author, not just the first. An author-provenance check that sees
	// only Creators[0] accuses books it should not; the ones it stops accusing
	// when it sees them all are genuinely co-authored books — The Conscript
	// (Erckmann and Chatrian), The Wrecker (Stevenson and Osbourne), The Lighthouse at the End of the World
	// (Jules and Michel Verne). Artist keeps the first for every existing caller.
	//
	// A creator with no role is an author, as OPF 2 intends; one with a role
	// other than "aut" (a narrator, an illustrator) is not.
	for _, c := range m.Creators {
		name := strings.TrimSpace(c.Value)
		if name == "" {
			continue
		}
		switch r := c.role(m.Metas); r {
		case "", "aut":
			t.Creators = append(t.Creators, name)
		case "nrt":
			t.Narrators = append(t.Narrators, name)
		}
	}
	if len(t.Creators) > 0 {
		t.Artist = t.Creators[0]
	}
	t.Subtitle = strings.TrimSpace(m.Subtitle)
	for _, meta := range m.Metas {
		if meta.Name == OwnRecordMeta {
			t.OwnRecord = true
		}
	}
	if len(m.Dates) > 0 {
		// "2014-10-28" — richer than the sidecar's bare year, and the leading
		// four digits are the part every consumer here wants.
		if d := strings.TrimSpace(m.Dates[0]); len(d) >= 4 {
			t.Year = d[:4]
		}
	}
	t.Publisher = strings.TrimSpace(m.Publisher)
	t.Language = strings.TrimSpace(m.Language)
	t.Description = descriptionText(m.Description.Inner)
	for _, s := range m.Subjects {
		if s = strings.TrimSpace(s); s != "" {
			t.Subjects = append(t.Subjects, s)
		}
	}
	for _, c := range m.Contributors {
		name := strings.TrimSpace(c.Value)
		if name == "" {
			continue
		}
		if c.role(m.Metas) == "nrt" {
			t.Narrators = append(t.Narrators, name)
			continue
		}
		t.Contributors = append(t.Contributors, name)
	}
	t.Series, t.SeriesIndex = seriesFromMetas(m.Metas)

	for _, id := range m.Identifiers {
		if isbn := asISBN(id.Value); isbn != "" {
			t.ISBNs = append(t.ISBNs, isbn)
		}
		if scheme, value := identifierOf(id); scheme != "" {
			t.Identifiers = append(t.Identifiers, Identifier{Scheme: scheme, Value: value})
		}
	}
	return pkg, t, nil
}

// identifierOf names an identifier's kind in the catalogue's vocabulary, or
// returns "" when it cannot be told. Calibre's own row ids and uuids are
// dropped: they name a row in somebody's Calibre database, not a book.
func identifierOf(id opfIdentifier) (scheme, value string) {
	v := strings.TrimSpace(id.Value)
	if v == "" {
		return "", ""
	}
	switch strings.ToLower(strings.TrimSpace(id.Scheme)) {
	case "goodreads":
		if allDigits(v) {
			return "goodreads", v
		}
	case "openlibrary", "olid":
		// An EDITION id only (OL…M). Calibre usually stores the WORK id
		// (OL…W), and a work id names every edition at once — it belongs on
		// the work, not on this file's edition.
		if strings.HasSuffix(strings.ToUpper(v), "M") {
			return "olid", strings.ToUpper(v)
		}
		return "", ""
	case "google", "googlebooks", "google_books":
		return "google_books", v
	case "amazon", "asin", "mobi-asin":
		return "asin", strings.ToUpper(v)
	}
	// Last, because an ISBN is recognisable by its shape whatever the scheme
	// attribute says — including EPUB 3's urn:isbn: form, which has none.
	if isbn := asISBN(v); isbn != "" {
		if len(isbn) == 10 {
			return "isbn10", isbn
		}
		return "isbn13", isbn
	}
	return "", ""
}

func allDigits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}

// opfPath reads META-INF/container.xml for the package document's location.
//
// Never guessed by scanning for "*.opf": an EPUB may carry several renditions,
// and container.xml is the only thing that says which one is the book.
func opfPath(z *zip.Reader) (string, error) {
	rc, err := z.Open("META-INF/container.xml")
	if err != nil {
		return "", err
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, maxOPFBytes))
	if err != nil {
		return "", err
	}
	var c struct {
		Rootfiles []struct {
			FullPath string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if err := unmarshalXML(raw, &c); err != nil {
		return "", err
	}
	for _, r := range c.Rootfiles {
		if p := strings.TrimSpace(r.FullPath); p != "" {
			return p, nil
		}
	}
	return "", errNoRootfile
}

var errNoRootfile = errors.New("epub: container.xml names no rootfile")

// asISBN pulls an ISBN out of a dc:identifier, or returns "".
//
// The values in real libraries are "978-0-0000-0027-9", "urn:isbn:9780000000262"
// and a good many uuids and Calibre row ids. Hyphens are presentation, the urn
// prefix is addressing, and neither is part of the number.
func asISBN(raw string) string {
	v := strings.TrimSpace(raw)
	if i := strings.LastIndex(strings.ToLower(v), "isbn:"); i >= 0 {
		v = v[i+len("isbn:"):]
	} else if strings.Contains(strings.ToLower(v), "urn:") {
		// A urn that is not an isbn — a uuid, most often. Not ours.
		return ""
	}
	var b strings.Builder
	for _, r := range v {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == 'X' || r == 'x':
			b.WriteRune('X')
		case r == '-' || r == ' ':
			// separators, dropped
		default:
			// A letter or symbol means this was never an ISBN.
			return ""
		}
	}
	switch s := b.String(); len(s) {
	case 10, 13:
		return s
	}
	return ""
}

// ---------------------------------------------------------------- ID3v2

func syncsafe(b []byte) int64 {
	return int64(b[0]&0x7f)<<21 | int64(b[1]&0x7f)<<14 |
		int64(b[2]&0x7f)<<7 | int64(b[3]&0x7f)
}

// id3v2Span returns the total byte length of the ID3v2 block at the head of the
// file, which is also the offset of the first audio frame. Zero when absent.
func id3v2Span(f *os.File) (int64, byte, error) {
	head := make([]byte, 10)
	if _, err := f.ReadAt(head, 0); err != nil {
		if errors.Is(err, io.EOF) {
			return 0, 0, nil
		}
		return 0, 0, err
	}
	if string(head[:3]) != "ID3" {
		return 0, 0, nil
	}
	span := 10 + syncsafe(head[6:10])
	// Flag bit 4 marks a footer, which is another 10 bytes AFTER the tag body.
	// Missing it puts the audio offset 10 bytes early, which silently changes
	// every fingerprint of every file written by a tagger that emits footers.
	if head[5]&0x10 != 0 {
		span += 10
	}
	return span, head[3], nil
}

var id3Frames = map[string]func(*Tags, string){
	"TIT2": func(t *Tags, v string) { t.Title = v },
	"TALB": func(t *Tags, v string) { t.Album = v },
	"TPE1": func(t *Tags, v string) { t.Artist = v },
	"TPE2": func(t *Tags, v string) { t.AlbumArtist = v },
	"TCOM": func(t *Tags, v string) { t.Composer = v },
	"TCON": func(t *Tags, v string) { t.Genre = v },
	"TYER": func(t *Tags, v string) { t.Year = v },
	"TDRC": func(t *Tags, v string) { t.Year = v },
	"TRCK": func(t *Tags, v string) { t.Track = v },
	"TPOS": func(t *Tags, v string) { t.Disc = v },
}

// maxTagBytes bounds how much of a tag block is read into memory.
//
// Embedded cover art routinely runs to megabytes and one reference-library file
// carries a 686 KiB ID3v2 block. The cap is generous enough for real text frames
// and small enough that a corrupt size field cannot ask for a gigabyte.
const maxTagBytes = 16 << 20

// eachID3Frame reads the tag body once and hands every frame to fn.
//
// Factored out because the cover reader walks the same frames looking for APIC,
// and the size arithmetic below is the part that is easy to get subtly wrong —
// two copies of it would eventually disagree about a v2.3 frame and truncate
// something.
//
// Only v2.3 and v2.4 are walked. v2.2's three-character ids and six-byte frame
// headers are a different layout, and nothing in practice uses it.
//
// The payload handed to fn aliases the body buffer. A caller that keeps it past
// the walk must copy it — see id3v2Picture, which does.
func eachID3Frame(f *os.File, fn func(id string, payload []byte)) error {
	span, ver, err := id3v2Span(f)
	if err != nil || span == 0 {
		return err
	}
	if span > maxTagBytes {
		span = maxTagBytes
	}
	body := make([]byte, span-10)
	if _, err := f.ReadAt(body, 10); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	for i := 0; i+10 <= len(body); {
		id := string(body[i : i+4])
		if !isFrameID(id) {
			break // padding, or the end of real frames
		}
		var size int64
		if ver >= 4 {
			size = syncsafe(body[i+4 : i+8])
		} else {
			// v2.3 sizes are plain big-endian. Reading them as syncsafe
			// silently truncates any frame over 128 bytes.
			size = int64(binary.BigEndian.Uint32(body[i+4 : i+8]))
		}
		if size <= 0 || i+10+int(size) > len(body) {
			break
		}
		fn(id, body[i+10:i+10+int(size)])
		i += 10 + int(size)
	}
	return nil
}

func readID3v2(f *os.File) (Tags, error) {
	// Asked before the walk so a file with no ID3v2 at all returns a ZERO
	// Tags rather than one stamped with a source it does not have — readTags
	// falls through to ID3v1 on an empty result, and a stray Source would not
	// change that but would lie in anything that later reads it.
	span, _, err := id3v2Span(f)
	if err != nil || span == 0 {
		return Tags{}, err
	}
	t := Tags{Source: "id3v2"}
	if err := eachID3Frame(f, func(id string, payload []byte) {
		if set, ok := id3Frames[id]; ok {
			set(&t, decodeID3Text(payload))
		}
	}); err != nil {
		return Tags{}, err
	}
	return t, nil
}

func isFrameID(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func decodeID3Text(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	enc, payload := b[0], b[1:]
	var s string
	switch enc {
	case 0: // ISO-8859-1
		r := make([]rune, len(payload))
		for i, c := range payload {
			r[i] = rune(c)
		}
		s = string(r)
	case 1: // UTF-16 with BOM
		s = decodeUTF16(payload, true)
	case 2: // UTF-16BE, no BOM
		s = decodeUTF16(payload, false)
	default: // 3, UTF-8
		s = string(payload)
	}
	// Multi-value frames are NUL-separated; the first value is the one meant.
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(s)
}

func decodeUTF16(b []byte, bom bool) string {
	big := true
	if bom && len(b) >= 2 {
		switch {
		case b[0] == 0xFF && b[1] == 0xFE:
			big, b = false, b[2:]
		case b[0] == 0xFE && b[1] == 0xFF:
			big, b = true, b[2:]
		}
	}
	u := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		if big {
			u = append(u, binary.BigEndian.Uint16(b[i:i+2]))
		} else {
			u = append(u, binary.LittleEndian.Uint16(b[i:i+2]))
		}
	}
	return string(utf16.Decode(u))
}

// ---------------------------------------------------------------- ID3v1

const id3v1Len = 128

// id3v1Present reports whether the file ends in an ID3v1 trailer, and is used
// by the fingerprint as well as by the tag reader.
//
// This is the 128 bytes that can separate two copies of The Beasts of Tarzan on
// every one of 140 files, while their audio is identical.
// Excluding it is the entire reason audio_stream_sha256 exists.
func id3v1Present(f *os.File, size int64) bool {
	if size < id3v1Len {
		return false
	}
	b := make([]byte, 3)
	if _, err := f.ReadAt(b, size-id3v1Len); err != nil {
		return false
	}
	return string(b) == "TAG"
}

func readID3v1(f *os.File, size int64) (Tags, error) {
	if !id3v1Present(f, size) {
		return Tags{}, nil
	}
	b := make([]byte, id3v1Len)
	if _, err := f.ReadAt(b, size-id3v1Len); err != nil {
		return Tags{}, err
	}
	latin := func(lo, hi int) string {
		r := make([]rune, 0, hi-lo)
		for _, c := range b[lo:hi] {
			if c == 0 {
				break
			}
			r = append(r, rune(c))
		}
		return strings.TrimSpace(string(r))
	}
	t := Tags{
		Source: "id3v1",
		Title:  latin(3, 33),
		Artist: latin(33, 63),
		Album:  latin(63, 93),
		Year:   latin(93, 97),
	}
	// ID3v1.1 steals the last two comment bytes for a track number: a NUL at
	// 125 means byte 126 is the track.
	if b[125] == 0 && b[126] != 0 {
		t.Track = strconv.Itoa(int(b[126]))
	}
	return t, nil
}

// ---------------------------------------------------------------- FLAC

// flacMetadataSpan returns the offset of the first audio frame, past the
// STREAMINFO/VORBIS_COMMENT/PICTURE blocks. Zero when the file is not FLAC.
func flacMetadataSpan(f *os.File) (int64, error) {
	magic := make([]byte, 4)
	if _, err := f.ReadAt(magic, 0); err != nil {
		return 0, err
	}
	if string(magic) != "fLaC" {
		return 0, nil
	}
	off := int64(4)
	hdr := make([]byte, 4)
	for {
		if _, err := f.ReadAt(hdr, off); err != nil {
			return off, nil
		}
		last := hdr[0]&0x80 != 0
		size := int64(hdr[1])<<16 | int64(hdr[2])<<8 | int64(hdr[3])
		off += 4 + size
		if last {
			return off, nil
		}
	}
}

func readFLACComment(f *os.File) (Tags, error) {
	magic := make([]byte, 4)
	if _, err := f.ReadAt(magic, 0); err != nil {
		return Tags{}, err
	}
	if string(magic) != "fLaC" {
		return Tags{}, nil
	}
	off := int64(4)
	hdr := make([]byte, 4)
	for {
		if _, err := f.ReadAt(hdr, off); err != nil {
			return Tags{}, nil
		}
		last := hdr[0]&0x80 != 0
		btype := hdr[0] & 0x7f
		size := int64(hdr[1])<<16 | int64(hdr[2])<<8 | int64(hdr[3])
		if btype == 4 { // VORBIS_COMMENT
			if size > maxTagBytes {
				return Tags{}, nil
			}
			body := make([]byte, size)
			if _, err := f.ReadAt(body, off+4); err != nil && !errors.Is(err, io.EOF) {
				return Tags{}, err
			}
			return parseVorbisComment(body), nil
		}
		off += 4 + size
		if last {
			return Tags{}, nil
		}
	}
}

func parseVorbisComment(b []byte) Tags {
	t := Tags{Source: "vorbis"}
	if len(b) < 4 {
		return t
	}
	i := 4 + int(binary.LittleEndian.Uint32(b[0:4])) // skip the vendor string
	if i+4 > len(b) {
		return t
	}
	n := int(binary.LittleEndian.Uint32(b[i : i+4]))
	i += 4
	var trackNum, trackTotal string
	for k := 0; k < n && i+4 <= len(b); k++ {
		l := int(binary.LittleEndian.Uint32(b[i : i+4]))
		i += 4
		if l < 0 || i+l > len(b) {
			break
		}
		kv := string(b[i : i+l])
		i += l
		eq := strings.IndexByte(kv, '=')
		if eq < 0 {
			continue
		}
		key, val := strings.ToLower(kv[:eq]), strings.TrimSpace(kv[eq+1:])
		switch key {
		case "title":
			t.Title = val
		case "album":
			t.Album = val
		case "artist":
			t.Artist = val
		case "albumartist", "album artist":
			t.AlbumArtist = val
		case "composer":
			t.Composer = val
		case "genre":
			t.Genre = val
		case "date":
			t.Year = val
		case "discnumber":
			t.Disc = val
		// Vorbis spells these out rather than packing "n/total" into one
		// field like TRCK. Reading only "track" here dropped the signal for
		// every FLAC directory, and cost them their evidence floor.
		case "tracknumber":
			trackNum = val
		case "tracktotal", "totaltracks":
			trackTotal = val
		}
	}
	switch {
	case trackNum != "" && trackTotal != "":
		t.Track = trackNum + "/" + trackTotal
	case trackNum != "":
		t.Track = trackNum
	}
	return t
}

// ---------------------------------------------------------------- MP4 / M4B

var mp4Atoms = map[string]func(*Tags, string){
	"\xa9nam": func(t *Tags, v string) { t.Title = v },
	"\xa9alb": func(t *Tags, v string) { t.Album = v },
	"\xa9ART": func(t *Tags, v string) { t.Artist = v },
	"aART":    func(t *Tags, v string) { t.AlbumArtist = v },
	"\xa9wrt": func(t *Tags, v string) { t.Composer = v },
	"\xa9gen": func(t *Tags, v string) { t.Genre = v },
	"\xa9day": func(t *Tags, v string) { t.Year = v },
}

func readMP4Tags(f *os.File, size int64) (Tags, error) {
	t := Tags{Source: "mp4"}
	moovOff, moovSize, err := findAtom(f, 0, size, "moov")
	if err != nil || moovSize == 0 {
		return Tags{}, err
	}
	udtaOff, udtaSize, err := findAtom(f, moovOff, moovOff+moovSize, "udta")
	if err != nil || udtaSize == 0 {
		return t, nil
	}
	metaOff, metaSize, err := findAtom(f, udtaOff, udtaOff+udtaSize, "meta")
	if err != nil || metaSize == 0 {
		return t, nil
	}
	// `meta` carries a version/flags word before its children, unlike every
	// other container atom. Skipping it lands mid-atom and finds nothing.
	ilstOff, ilstSize, err := findAtom(f, metaOff+4, metaOff+metaSize, "ilst")
	if err != nil || ilstSize == 0 {
		return t, nil
	}
	off := ilstOff
	end := ilstOff + ilstSize
	for off < end {
		aSize, name, hdr, err := readAtomHeader(f, off)
		if err != nil || aSize < hdr {
			break
		}
		if set, ok := mp4Atoms[name]; ok || name == "trkn" || name == "disk" {
			// The value sits in a `data` child: 8 bytes of header plus 8 of
			// type/locale before the payload.
			payloadOff := off + hdr + 16
			payloadLen := aSize - hdr - 16
			if payloadLen > 0 && payloadLen < maxTagBytes {
				buf := make([]byte, payloadLen)
				if _, err := f.ReadAt(buf, payloadOff); err == nil {
					switch name {
					case "trkn", "disk":
						// A packed record, not text: [0]=reserved,
						// [2:4]=index, [4:6]=total.
						if len(buf) >= 6 {
							v := strconv.Itoa(int(binary.BigEndian.Uint16(buf[2:4])))
							if tot := binary.BigEndian.Uint16(buf[4:6]); tot > 0 {
								v += "/" + strconv.Itoa(int(tot))
							}
							if name == "trkn" {
								t.Track = v
							} else {
								t.Disc = v
							}
						}
					default:
						set(&t, strings.TrimSpace(strings.TrimRight(string(buf), "\x00")))
					}
				}
			}
		}
		off += aSize
	}
	return t, nil
}

// readAtomHeader returns the atom's total size, its four-character name, and
// how many bytes the header itself took.
func readAtomHeader(f *os.File, off int64) (size int64, name string, hdr int64, err error) {
	b := make([]byte, 8)
	if _, err = f.ReadAt(b, off); err != nil {
		return 0, "", 0, err
	}
	size = int64(binary.BigEndian.Uint32(b[:4]))
	name = string(b[4:8])
	hdr = 8
	if size == 1 {
		// 64-bit extended size, for an atom over 4 GiB. An m4b of a long book
		// genuinely reaches this.
		e := make([]byte, 8)
		if _, err = f.ReadAt(e, off+8); err != nil {
			return 0, "", 0, err
		}
		size = int64(binary.BigEndian.Uint64(e))
		hdr = 16
	}
	return size, name, hdr, nil
}

// findAtom scans one level for a named atom, returning the offset of its
// CONTENT and the content length.
func findAtom(f *os.File, start, end int64, want string) (int64, int64, error) {
	for off := start; off+8 <= end; {
		size, name, hdr, err := readAtomHeader(f, off)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, 0, nil
			}
			return 0, 0, err
		}
		if size < hdr {
			return 0, 0, nil
		}
		if name == want {
			return off + hdr, size - hdr, nil
		}
		off += size
	}
	return 0, 0, nil
}
