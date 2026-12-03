package scanner

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// writeMOBI builds the smallest real MOBI: a PalmDB header naming two records,
// and record 0 holding a PalmDOC header, a MOBI header, the full name and an
// EXTH block. Nothing past record 0 is read, so there is no text.
func writeMOBI(t *testing.T, dir, name, fullName string, encoding uint32, exth map[uint32][]string) string {
	t.Helper()
	const mobiLen = 232 // the MOBI header's own length, from "MOBI" on
	var ex []byte
	count := 0
	for _, kind := range []uint32{100, 101, 104, 503, 524} {
		for _, v := range exth[kind] {
			r := make([]byte, 8)
			binary.BigEndian.PutUint32(r[0:], kind)
			binary.BigEndian.PutUint32(r[4:], uint32(8+len(v)))
			ex = append(ex, append(r, v...)...)
			count++
		}
	}
	exthHead := make([]byte, 12)
	copy(exthHead, "EXTH")
	binary.BigEndian.PutUint32(exthHead[4:], uint32(12+len(ex)))
	binary.BigEndian.PutUint32(exthHead[8:], uint32(count))

	rec := make([]byte, 16+mobiLen)
	copy(rec[16:], "MOBI")
	binary.BigEndian.PutUint32(rec[20:], mobiLen)
	binary.BigEndian.PutUint32(rec[28:], encoding)
	if len(exth) > 0 {
		binary.BigEndian.PutUint32(rec[128:], 0x40)
		rec = append(rec, exthHead...)
		rec = append(rec, ex...)
	}
	nameAt := len(rec)
	rec = append(rec, fullName...)
	binary.BigEndian.PutUint32(rec[84:], uint32(nameAt))
	binary.BigEndian.PutUint32(rec[88:], uint32(len(fullName)))

	head := make([]byte, 78+16+2)
	copy(head[60:], "BOOKMOBI")
	binary.BigEndian.PutUint16(head[76:], 2)
	start := uint32(len(head))
	binary.BigEndian.PutUint32(head[78:], start)
	binary.BigEndian.PutUint32(head[86:], start+uint32(len(rec)))
	body := append(append(head, rec...), []byte("text record")...)

	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, body, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func tagsOf(t *testing.T, p string) Tags {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, _ := f.Stat()
	tags, err := readTags(f, info.Size(), filepath.Ext(p))
	if err != nil {
		t.Fatalf("%s: %v", p, err)
	}
	return tags
}

// A Dog of Flanders's neighbour: a MOBI beside an EPUB, stating it is the
// collection rather than the story. The whole card turned on this one field.
func TestAMOBIStatesItsOwnTitleAuthorAndISBN(t *testing.T) {
	dir := t.TempDir()
	p := writeMOBI(t, dir, "South Sea Tales.mobi", "South Sea Tales", 65001, map[uint32][]string{
		100: {"Jack London"},
		101: {"Tor Books"},
		104: {"978-0-0000-0020-0"},
		524: {"en"},
	})
	got := tagsOf(t, p)
	if got.Title != "South Sea Tales" || got.Source != "mobi" {
		t.Errorf("title/source = %q/%q", got.Title, got.Source)
	}
	if !slices.Equal(got.Creators, []string{"Jack London"}) || got.Artist != "Jack London" {
		t.Errorf("creators = %v, artist %q", got.Creators, got.Artist)
	}
	if !slices.Equal(got.ISBNs, []string{"9780000000200"}) || got.Language != "en" || got.Publisher != "Tor Books" {
		t.Errorf("isbn %v, language %q, publisher %q", got.ISBNs, got.Language, got.Publisher)
	}

	// EXTH's updated title outranks the full name — it is the one a tool
	// wrote on purpose — and an AZW3 is the same container.
	p = writeMOBI(t, dir, "x.azw3", "SOUTH_SEA_TALES", 65001, map[uint32][]string{503: {"South Sea Tales"}})
	if got := tagsOf(t, p); got.Title != "South Sea Tales" {
		t.Errorf("azw3 with an updated title = %q", got.Title)
	}
	// Windows-1252, the older encoding: the curly apostrophe survives.
	p = writeMOBI(t, dir, "y.mobi", "Anne\x92s House of Dreams", 1252, nil)
	if got := tagsOf(t, p); got.Title != "Anne’s House of Dreams" {
		t.Errorf("cp1252 title = %q", got.Title)
	}
}

func writePDF(t *testing.T, dir, name, body string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// A PDF's title comes from the Info dictionary the trailer names — never the
// first /Title in the file, which is as often an outline entry ("Chapter 1").
func TestAPDFStatesItsTitleThroughItsTrailer(t *testing.T) {
	dir := t.TempDir()
	p := writePDF(t, dir, "voyages extraordinaires.pdf", "%PDF-1.4\n"+
		"4 0 obj\n<< /Title (Chapter 1) /Parent 3 0 R >>\nendobj\n"+
		"7 0 obj\n<< /Title (Voyages Extraordinaires \\(1-4\\)) /Author (Administrator) >>\nendobj\n"+
		"trailer\n<< /Size 8 /Root 1 0 R /Info 7 0 R >>\n%%EOF\n")
	got := tagsOf(t, p)
	if got.Title != "Voyages Extraordinaires (1-4)" || got.Source != "pdf" {
		t.Errorf("title = %q (%q)", got.Title, got.Source)
	}
	// The author is NOT read: "Administrator" is who made the file.
	if got.Artist != "" || len(got.Creators) != 0 {
		t.Errorf("a PDF's author was read: %q %v", got.Artist, got.Creators)
	}

	// UTF-16 behind its byte-order mark, in hex.
	p = writePDF(t, dir, "hex.pdf", "%PDF-1.7\n2 0 obj\n<< /Title <FEFF0047006F00640073> >>\nendobj\n"+
		"trailer << /Info 2 0 R >>\n")
	if got := tagsOf(t, p); got.Title != "Gods" {
		t.Errorf("hex UTF-16 title = %q", got.Title)
	}

	// The Info object compressed away: the XMP packet answers instead.
	p = writePDF(t, dir, "xmp.pdf", "%PDF-1.6\n<x:xmpmeta><rdf:RDF><rdf:Description>"+
		"<dc:title><rdf:Alt><rdf:li xml:lang=\"x-default\">The Green Flag</rdf:li></rdf:Alt></dc:title>"+
		"</rdf:Description></rdf:RDF></x:xmpmeta>\ntrailer << /Info 9 0 R >>\n")
	if got := tagsOf(t, p); got.Title != "The Green Flag" {
		t.Errorf("xmp title = %q", got.Title)
	}

	// A title that names the FILE is no title.
	p = writePDF(t, dir, "word.pdf", "%PDF-1.4\n5 0 obj\n<< /Title (Microsoft Word - draft3.docx) >>\nendobj\n"+
		"trailer << /Info 5 0 R >>\n")
	if got := tagsOf(t, p); got.Title != "" {
		t.Errorf("a file-name title was kept: %q", got.Title)
	}
}
