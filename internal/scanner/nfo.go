package scanner

import (
	"bufio"
	"bytes"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// AN .NFO IS A SIDECAR SOMEBODY TYPED.
//
// A scene or tracker release carries its metadata in a text file rather than
// Audiobookshelf's metadata.json. Two layouts in the downloads that raised
// this, both "key, dots or a colon, value":
//
//	Title:                  Tarzan of the Apes
//	Author:                 Edgar Rice Burroughs
//	Read By:                Jamie Reed and Jordan Hale
//	Series Name:            Tarzan
//	Position in Series:     1
//
//	Artist....: Lewis Carroll
//	Album.....: Alices Adventures In Wonderland
//
// It was moved into the library with the book and never read. Read into a
// Sidecar, it reaches every place a sidecar already does — authors, narrators,
// series, publisher, year, description — under the same distrust: a sidecar is
// a claim, and SidecarIsAboutThisBook still decides whether it describes this
// folder at all.
//
// Only where the folder has no metadata.json. That file was written by a tool
// from a provider's record; this one by a person with a text editor.

// nfoKeys maps a normalised NFO key to the Sidecar field it fills.
var nfoKeys = map[string]string{
	"title": "title", "book": "title", "book title": "title", "album": "title",
	"author": "author", "authors": "author", "written by": "author", "writer": "author", "artist": "author",
	"read by": "narrator", "narrator": "narrator", "narrators": "narrator", "narrated by": "narrator", "reader": "narrator",
	"series": "series", "series name": "series",
	"position in series": "position", "series position": "position", "series number": "position", "book number": "position",
	"publisher": "publisher", "label": "publisher",
	"copyright": "year", "year": "year", "published": "year", "release date": "year", "audiobook copyright": "",
}

// nfoLine is `Key: value`, `Key....: value` or `Key ..... value`.
var nfoLine = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z #/'-]{0,30}?)\s*(?:\.{2,}\s*:?|:)\s*(.+?)\s*$`)

// nfoHeading opens the description block: a line of its own, underlined or not.
var nfoHeading = regexp.MustCompile(`(?i)^\s*(?:book\s+)?(?:description|summary|synopsis|plot|about the book)\s*:?\s*$`)

// nfoRule is the underline under a heading, or a divider.
var nfoRule = regexp.MustCompile(`^\s*[=\-_*~]{3,}\s*$`)

var anyYear = regexp.MustCompile(`\b(1[5-9]\d\d|20\d\d)\b`)

// maxNFOBytes bounds what is read. The real ones are a few kilobytes; a
// mislabelled binary is not worth holding.
const maxNFOBytes = 256 << 10

// ReadNFO reads an .nfo into a Sidecar, or nil when it names neither a title
// nor an author — a "Downloaded From …" advert, or ASCII art.
func ReadNFO(path string) (*Sidecar, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, maxNFOBytes)
	n, _ := f.Read(buf)
	return ParseNFO(buf[:n]), nil
}

// ParseNFO is ReadNFO on bytes already read.
func ParseNFO(raw []byte) *Sidecar {
	text := nfoText(raw)
	sc := &Sidecar{}
	var series, position string
	seen := map[string]bool{}
	var desc []string
	inDesc := false

	lines := bufio.NewScanner(strings.NewReader(text))
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	for lines.Scan() {
		line := strings.TrimRight(lines.Text(), " \t\r")
		if inDesc {
			// The block ends at the next heading — a line with a rule under
			// it — or at a key line. A blank line is a paragraph break.
			if nfoRule.MatchString(line) {
				if len(desc) == 0 {
					continue // the heading's own underline
				}
				// The rule belongs to the heading on the line above.
				desc = desc[:len(desc)-1]
				inDesc = false
				continue
			}
			if !knownKeyLine(line) {
				desc = append(desc, strings.TrimSpace(line))
				continue
			}
			inDesc = false
		}
		if nfoHeading.MatchString(line) {
			inDesc = true
			continue
		}
		m := nfoLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		key := normKey(m[1])
		field, ok := nfoKeys[key]
		if !ok || field == "" || seen[field] {
			continue
		}
		val := strings.TrimSpace(m[2])
		if val == "" || strings.Trim(val, ".-_=:*") == "" {
			continue
		}
		seen[field] = true
		switch field {
		case "title":
			sc.Title = val
		case "author":
			sc.Authors = []string{val}
		case "narrator":
			sc.Narrators = []string{val}
		case "series":
			series = val
		case "position":
			position = val
		case "publisher":
			sc.Publisher = val
		case "year":
			if y := anyYear.FindString(val); y != "" {
				sc.Year = y
			}
		}
	}
	if sc.Title == "" && len(sc.Authors) == 0 {
		return nil
	}
	if series != "" {
		if position != "" {
			series += " #" + position
		}
		sc.Series = []string{series}
	}
	sc.Description = strings.TrimSpace(joinParagraphs(desc))
	return sc
}

func knownKeyLine(line string) bool {
	m := nfoLine.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	_, ok := nfoKeys[normKey(m[1])]
	return ok
}

func normKey(k string) string {
	return strings.Join(strings.Fields(strings.ToLower(k)), " ")
}

// joinParagraphs rejoins hard-wrapped lines, keeping blank lines as breaks.
func joinParagraphs(lines []string) string {
	var out, para []string
	flush := func() {
		if len(para) > 0 {
			out = append(out, strings.Join(para, " "))
			para = nil
		}
	}
	for _, l := range lines {
		if l == "" {
			flush()
			continue
		}
		para = append(para, l)
	}
	flush()
	return strings.Join(out, "\n\n")
}

// nfoText decodes an NFO. UTF-8 when it is valid UTF-8; otherwise Windows-1252,
// which is what the real ones are — `Walter ScottÆs` in a CP437 viewer is
// 0x92, a right single quote.
func nfoText(raw []byte) string {
	raw = bytes.TrimPrefix(raw, []byte("\xef\xbb\xbf"))
	if utf8.Valid(raw) {
		return string(raw)
	}
	var b strings.Builder
	for _, c := range raw {
		switch {
		case c < 0x80:
			b.WriteByte(c)
		case c == 0x91 || c == 0x92:
			b.WriteByte('\'')
		case c == 0x93 || c == 0x94:
			b.WriteByte('"')
		case c == 0x96 || c == 0x97:
			b.WriteByte('-')
		case c == 0x85:
			b.WriteString("...")
		case c >= 0xA0:
			b.WriteRune(rune(c))
		}
	}
	return b.String()
}

// adoptPackage makes a folder's standalone OPF its sidecar when it has no
// metadata.json, so a book that arrives with a Calibre-style metadata.opf is
// described by it: title, authors, narrators, series, publisher, date,
// identifiers, language, subjects and description.
//
// Only when the OPF names this folder's book (or names no title at all). A
// standalone OPF is often left over from a copy that has since moved, and
// one describing another book would otherwise lend this one its authors and
// series. Two OPFs are none, as Package says.
func adoptPackage(ds *DirectoryScan) {
	pkg := ds.Package()
	if ds.Sidecar != nil || pkg == nil {
		return
	}
	if t := strings.TrimSpace(pkg.Title); t != "" &&
		grouping.NormalizeTitle(t) != grouping.NormalizeFiledTitle(ds.DirTitle()) {
		return
	}
	ds.Sidecar = sidecarFromPackage(*pkg)
}

// sidecarFromPackage restates an OPF's claims in the Sidecar's shape.
func sidecarFromPackage(t Tags) *Sidecar {
	s := &Sidecar{
		Title:       t.Title,
		Subtitle:    t.Subtitle,
		Authors:     t.Creators,
		Narrators:   t.Narrators,
		Publisher:   t.Publisher,
		Year:        t.Year,
		Language:    t.Language,
		Genres:      t.Subjects,
		Description: t.Description,
	}
	if t.Series != "" {
		series := t.Series
		if t.SeriesIndex != "" {
			series += " #" + t.SeriesIndex
		}
		s.Series = []string{series}
	}
	if len(t.ISBNs) > 0 {
		s.ISBN = t.ISBNs[0]
	}
	for _, id := range t.Identifiers {
		if id.Scheme == "asin" && s.ASIN == "" {
			s.ASIN = id.Value
		}
	}
	if grouping.IsPlaceholder(s.Subtitle, "subtitle") {
		s.Subtitle = ""
	}
	return s
}

// adoptNFO makes a folder's .nfo its sidecar when it has no metadata.json.
// Two that both name something is none, as with two package documents:
// nothing says which describes the files here.
func adoptNFO(ds *DirectoryScan) {
	if ds.Sidecar == nil && len(ds.nfos) == 1 {
		ds.Sidecar = ds.nfos[0]
	}
	ds.nfos = nil
}
