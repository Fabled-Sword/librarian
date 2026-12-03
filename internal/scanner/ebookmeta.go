package scanner

import (
	"bytes"
	"encoding/binary"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// WHAT A MOBI, AZW3 OR PDF SAYS ABOUT ITSELF.
//
// Opening only EPUBs is not enough: `A Dog of Flanders.epub` beside `A Dog of
// Flanders and Other Stories.mobi`, the collection the story belongs to,
// cannot be explained
// unless the MOBI is read too, and otherwise the card asks a person to guess
// from two file names. What a file states about itself is the evidence that answers
// "are these one book", and it is a few hundred bytes at a known place.
//
// Each reader here is a REFUSAL rather than a parser of everything: it reads
// the one header that carries the title, bounded, and anything it does not
// recognise is an empty read, never an error. A file whose extension lies is a
// different problem than this one.
//
// The Source is the format's own ("mobi", "pdf"), never "opf": the metadata
// paths that trust a publisher's package document (OPFTags, the language
// fallbacks) read Source == "opf" and must go on seeing only EPUBs.

// maxMOBIRecord bounds record 0, where the MOBI header and its EXTH block
// live. A real one is a few kilobytes.
const maxMOBIRecord = 1 << 20

func readMOBI(f *os.File, size int64) (Tags, error) {
	head := make([]byte, 78+16)
	if n, _ := f.ReadAt(head, 0); n < len(head) {
		return Tags{}, nil
	}
	if string(head[60:68]) != "BOOKMOBI" {
		return Tags{}, nil
	}
	count := binary.BigEndian.Uint16(head[76:78])
	start := int64(binary.BigEndian.Uint32(head[78:82]))
	end := size
	if count > 1 {
		end = int64(binary.BigEndian.Uint32(head[86:90]))
	}
	if start <= 0 || end <= start || end > size {
		return Tags{}, nil
	}
	if end-start > maxMOBIRecord {
		end = start + maxMOBIRecord
	}
	rec := make([]byte, end-start)
	if n, _ := f.ReadAt(rec, start); n < len(rec) {
		return Tags{}, nil
	}
	return parseMOBIHeader(rec), nil
}

// parseMOBIHeader reads record 0: the PalmDOC header, the MOBI header, and the
// EXTH block after it where a book's own metadata is.
func parseMOBIHeader(rec []byte) Tags {
	u32 := func(at int) (uint32, bool) {
		if at < 0 || at+4 > len(rec) {
			return 0, false
		}
		return binary.BigEndian.Uint32(rec[at : at+4]), true
	}
	if len(rec) < 24 || string(rec[16:20]) != "MOBI" {
		return Tags{}
	}
	t := Tags{Source: "mobi"}
	encoding, _ := u32(28)
	text := func(b []byte) string {
		if encoding == 1252 {
			return strings.TrimSpace(cp1252(b))
		}
		return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
	}
	slice := func(off, n uint32) []byte {
		if uint64(off)+uint64(n) > uint64(len(rec)) {
			return nil
		}
		return rec[off : off+n]
	}

	// The full name, which every MOBI has; EXTH's updated title (503) wins
	// when present, because it is the one a tool wrote on purpose.
	if off, ok := u32(84); ok {
		if n, ok := u32(88); ok {
			t.Title = text(slice(off, n))
		}
	}
	hlen, _ := u32(20)
	flags, _ := u32(128)
	if flags&0x40 == 0 {
		return t
	}
	exth := 16 + int(hlen)
	if exth < 16 || exth+12 > len(rec) || string(rec[exth:exth+4]) != "EXTH" {
		return t
	}
	records, _ := u32(exth + 8)
	p := exth + 12
	for i := uint32(0); i < records && p+8 <= len(rec); i++ {
		kind, _ := u32(p)
		n, _ := u32(p + 4)
		if n < 8 || uint64(p)+uint64(n) > uint64(len(rec)) {
			break
		}
		v := text(rec[p+8 : p+int(n)])
		p += int(n)
		if v == "" {
			continue
		}
		switch kind {
		case 100: // author, once per record
			t.Creators = append(t.Creators, grouping.SplitPeople([]string{v})...)
		case 101:
			t.Publisher = v
		case 104:
			if isbn := asISBN(v); isbn != "" {
				t.ISBNs = append(t.ISBNs, isbn)
			}
		case 503:
			t.Title = v
		case 524:
			t.Language = v
		}
	}
	if len(t.Creators) > 0 {
		t.Artist = t.Creators[0]
	}
	return t
}

// The Windows-1252 bytes that are not Latin-1. The rest map to themselves.
var cp1252High = [32]rune{
	'€', 0, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0, 'Ž', 0,
	0, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0, 'ž', 'Ÿ',
}

func cp1252(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		switch {
		case c >= 0x80 && c < 0xA0:
			if r := cp1252High[c-0x80]; r != 0 {
				s.WriteRune(r)
			}
		default:
			s.WriteRune(rune(c))
		}
	}
	return s.String()
}

// ---------------------------------------------------------------- PDF

// maxPDFWindow bounds each end of a PDF read for its title. The document
// information dictionary is named from the trailer at the END, and the XMP
// packet usually sits near the START; the middle is the book.
const maxPDFWindow = 1 << 20

// readPDF reads a PDF's TITLE, and only its title.
//
// Not its author, on purpose: a PDF's /Author is whoever made the file far
// more often than whoever wrote the book ("Administrator", a scanner's name),
// and the author checks downstream would accuse real books on it.
//
// The Info dictionary is found through the trailer's /Info reference rather
// than by the first "/Title" in the file: an outline entry is a /Title too,
// and "Chapter 1" is not the book. Where the Info object is compressed inside
// an object stream it cannot be reached this way, and the XMP packet — kept
// uncompressed so tools can read it — is the fallback.
func readPDF(f *os.File, size int64) (Tags, error) {
	window := func(at, n int64) []byte {
		if at < 0 {
			n += at
			at = 0
		}
		if n <= 0 {
			return nil
		}
		b := make([]byte, n)
		read, _ := f.ReadAt(b, at)
		return b[:read]
	}
	head := window(0, min(size, maxPDFWindow))
	if !bytes.HasPrefix(head, []byte("%PDF-")) {
		return Tags{}, nil
	}
	tail := head
	if size > maxPDFWindow {
		tail = window(size-maxPDFWindow, maxPDFWindow)
	}
	t := Tags{Source: "pdf"}
	t.Title = usablePDFTitle(pdfInfoTitle(tail, head))
	if t.Title == "" {
		t.Title = usablePDFTitle(xmpTitle(head))
	}
	if t.Title == "" && size > maxPDFWindow {
		t.Title = usablePDFTitle(xmpTitle(tail))
	}
	return t, nil
}

var (
	pdfInfoRef = regexp.MustCompile(`/Info\s+(\d+)\s+(\d+)\s+R`)
	xmpTitleRe = regexp.MustCompile(`(?s)<dc:title>.*?<rdf:li[^>]*>(.*?)</rdf:li>`)
)

func pdfInfoTitle(tail, head []byte) string {
	refs := pdfInfoRef.FindAllSubmatch(tail, -1)
	if len(refs) == 0 {
		return ""
	}
	ref := refs[len(refs)-1] // the last trailer is the current one
	obj := regexp.MustCompile(`(?:^|[\r\n\s])` + string(ref[1]) + `\s+` + string(ref[2]) + `\s+obj\b`)
	for _, buf := range [][]byte{tail, head} {
		locs := obj.FindAllIndex(buf, -1)
		if len(locs) == 0 {
			continue
		}
		body := buf[locs[len(locs)-1][1]:]
		if end := bytes.Index(body, []byte("endobj")); end >= 0 {
			body = body[:end]
		}
		i := bytes.Index(body, []byte("/Title"))
		if i < 0 {
			return ""
		}
		return pdfString(body[i+len("/Title"):])
	}
	return ""
}

func xmpTitle(buf []byte) string {
	m := xmpTitleRe.FindSubmatch(buf)
	if m == nil {
		return ""
	}
	return strings.TrimSpace(html.UnescapeString(string(m[1])))
}

// pdfString reads the string object at the start of b: a literal "(…)" with
// its escapes and nested brackets, or a hex "<…>".
func pdfString(b []byte) string {
	b = bytes.TrimLeft(b, " \t\r\n")
	if len(b) == 0 {
		return ""
	}
	var raw []byte
	switch b[0] {
	case '(':
		depth := 0
		for i := 1; i < len(b); i++ {
			c := b[i]
			switch {
			case c == '\\' && i+1 < len(b):
				i++
				switch e := b[i]; e {
				case 'n':
					raw = append(raw, '\n')
				case 'r':
					raw = append(raw, '\r')
				case 't':
					raw = append(raw, '\t')
				case 'b', 'f':
				case '\r', '\n':
					// a line continuation
				default:
					if e >= '0' && e <= '7' {
						j := i
						for j < len(b) && j < i+3 && b[j] >= '0' && b[j] <= '7' {
							j++
						}
						v, _ := strconv.ParseUint(string(b[i:j]), 8, 8)
						raw = append(raw, byte(v))
						i = j - 1
					} else {
						raw = append(raw, e)
					}
				}
			case c == '(':
				depth++
				raw = append(raw, c)
			case c == ')':
				if depth == 0 {
					return pdfText(raw)
				}
				depth--
				raw = append(raw, c)
			default:
				raw = append(raw, c)
			}
		}
		return ""
	case '<':
		end := bytes.IndexByte(b, '>')
		if end < 0 {
			return ""
		}
		hex := bytes.Map(func(r rune) rune {
			if strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return r
			}
			return -1
		}, b[1:end])
		if len(hex)%2 == 1 {
			hex = append(hex, '0')
		}
		for i := 0; i+1 < len(hex); i += 2 {
			v, _ := strconv.ParseUint(string(hex[i:i+2]), 16, 8)
			raw = append(raw, byte(v))
		}
		return pdfText(raw)
	}
	return ""
}

// pdfText decodes a PDF text string: UTF-16BE behind its byte-order mark,
// UTF-8 behind its own, and otherwise PDFDocEncoding — close enough to Latin-1
// for a title.
func pdfText(b []byte) string {
	switch {
	case len(b) >= 2 && b[0] == 0xFE && b[1] == 0xFF:
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i])<<8|uint16(b[i+1]))
		}
		return strings.TrimSpace(string(utf16.Decode(u)))
	case bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}):
		return strings.TrimSpace(strings.ToValidUTF8(string(b[3:]), ""))
	}
	return strings.TrimSpace(cp1252(b))
}

// usablePDFTitle drops the titles a PDF carries that name its FILE rather than
// its book: "Untitled", "Microsoft Word - draft.docx", a bare file name.
func usablePDFTitle(s string) string {
	s = strings.TrimSpace(s)
	low := strings.ToLower(s)
	switch {
	case s == "", low == "untitled", strings.HasPrefix(low, "microsoft word - "):
		return ""
	}
	for _, ext := range []string{".doc", ".docx", ".pdf", ".rtf", ".odt", ".indd", ".txt"} {
		if strings.HasSuffix(low, ext) {
			return ""
		}
	}
	return s
}

// ReadStated opens one ebook and reads what it states about itself, for a
// review card asking "is this one book?". On demand rather than
// stored: a card is opened for a handful of files, and reading them then means
// every card already in the queue shows it without waiting for a rescan.
func ReadStated(path string) (Tags, error) {
	f, err := os.Open(path)
	if err != nil {
		return Tags{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return Tags{}, err
	}
	return readTags(f, info.Size(), filepath.Ext(path))
}
