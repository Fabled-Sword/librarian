package sidecar

import (
	"bytes"
	"cmp"
	"encoding/xml"
	"fmt"
	"strings"

	"github.com/Fabled-Sword/librarian/internal/scanner"
)

// The OPF 2.0 package written as metadata.opf. Element and attribute names
// carry their dc: and opf: prefixes literally, because Audiobookshelf matches
// those prefixes by name rather than by namespace.
type opfPackage struct {
	XMLName  xml.Name    `xml:"package"`
	XMLNS    string      `xml:"xmlns,attr"`
	UniqueID string      `xml:"unique-identifier,attr"`
	Version  string      `xml:"version,attr"`
	Metadata opfMetadata `xml:"metadata"`
}

type opfMetadata struct {
	DC           string          `xml:"xmlns:dc,attr"`
	OPF          string          `xml:"xmlns:opf,attr"`
	Identifiers  []opfIdentifier `xml:"dc:identifier"`
	Title        string          `xml:"dc:title"`
	Subtitle     string          `xml:"dc:subtitle,omitempty"`
	Creators     []opfCreator    `xml:"dc:creator"`
	Contributors []opfCreator    `xml:"dc:contributor"`
	Publisher    string          `xml:"dc:publisher,omitempty"`
	Date         string          `xml:"dc:date,omitempty"`
	Language     string          `xml:"dc:language,omitempty"`
	Description  string          `xml:"dc:description,omitempty"`
	Metas        []opfMeta       `xml:"meta"`
}

type opfIdentifier struct {
	ID     string `xml:"id,attr,omitempty"`
	Scheme string `xml:"opf:scheme,attr"`
	Value  string `xml:",chardata"`
}

type opfCreator struct {
	Role string `xml:"opf:role,attr"`
	Name string `xml:",chardata"`
}

type opfMeta struct {
	Name    string `xml:"name,attr"`
	Content string `xml:"content,attr"`
}

// producer is the dc:contributor naming the program that wrote the file, as
// Calibre names itself in the OPFs it writes.
const producer = "Fabled Librarian"

// renderOPF lays a book out as a Calibre-style OPF, with the full record in the
// scanner.OwnRecordMeta element.
func renderOPF(b Book, record string) ([]byte, error) {
	md := metadataOf(b)
	md.Contributors = append(md.Contributors, opfCreator{Role: "bkp", Name: producer})
	md.Metas = append(md.Metas, opfMeta{Name: scanner.OwnRecordMeta, Content: record})

	p := opfPackage{
		XMLNS:    "http://www.idpf.org/2007/opf",
		UniqueID: "uuid_id",
		Version:  "2.0",
		Metadata: md,
	}
	var buf bytes.Buffer
	buf.WriteString(xml.Header)
	enc := xml.NewEncoder(&buf)
	enc.Indent("", "  ")
	if err := enc.Encode(p); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// metadataOf is what the catalogue knows of a book, as OPF metadata: neither
// the program that wrote it nor Fabled Librarian's own record, which only a
// file of its own carries.
func metadataOf(b Book) opfMetadata {
	md := opfMetadata{
		DC:          "http://purl.org/dc/elements/1.1/",
		OPF:         "http://www.idpf.org/2007/opf",
		Identifiers: []opfIdentifier{{ID: "uuid_id", Scheme: "uuid", Value: b.EditionID}},
		Title:       b.Title,
		Subtitle:    b.Subtitle,
		Publisher:   b.Publisher,
		Date:        cmp.Or(b.Released, b.FirstPublished),
		Language:    b.Language,
		Description: b.Description,
	}

	seen := map[opfIdentifier]bool{}
	for _, id := range b.Identifiers {
		v := opfIdentifier{Scheme: opfScheme(id.Scheme), Value: id.Value}
		if v.Value == "" || seen[v] {
			continue
		}
		seen[v] = true
		md.Identifiers = append(md.Identifiers, v)
	}

	// Authors, then narrators, as dc:creator: the two roles other programs read.
	// Every other credit is a dc:contributor.
	for _, want := range []string{"aut", "nrt"} {
		for _, p := range b.People {
			if marcRole(p.Role) == want {
				md.Creators = append(md.Creators, opfCreator{Role: want, Name: p.Name})
			}
		}
	}
	for _, p := range b.People {
		if r := marcRole(p.Role); r != "aut" && r != "nrt" {
			md.Contributors = append(md.Contributors, opfCreator{Role: r, Name: p.Name})
		}
	}

	// Calibre holds one series. calibre:series_index must follow calibre:series
	// directly: Audiobookshelf reads the index from the next element only.
	if len(b.Series) > 0 && b.Series[0].Name != "" {
		s := b.Series[0]
		md.Metas = append(md.Metas, opfMeta{Name: "calibre:series", Content: s.Name})
		if idx := seriesIndex(s.PositionSort); idx != "" {
			md.Metas = append(md.Metas, opfMeta{Name: "calibre:series_index", Content: idx})
		}
	}
	return md
}

// recordOf is the content of the scanner.OwnRecordMeta element, or ErrNotOurs
// when the package has none.
func recordOf(data []byte) (string, error) {
	var doc struct {
		Metas []opfMeta `xml:"metadata>meta"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil {
		return "", fmt.Errorf("sidecar: parse: %w", err)
	}
	for _, m := range doc.Metas {
		if m.Name == scanner.OwnRecordMeta {
			return m.Content, nil
		}
	}
	return "", ErrNotOurs
}

// opfScheme is the opf:scheme other programs expect for a catalogue scheme.
// ISBN and ASIN are matched case-sensitively by Audiobookshelf, so they are
// always upper case.
func opfScheme(scheme string) string {
	switch scheme {
	case "isbn10", "isbn13":
		return "ISBN"
	case "asin", "audible_asin":
		return "ASIN"
	case "olid":
		return "OPENLIBRARY"
	case "google_books":
		return "GOOGLE"
	}
	return strings.ToUpper(scheme)
}

// marcRole is the MARC relator code for a contributor role.
func marcRole(role string) string {
	switch role {
	case "author":
		return "aut"
	case "narrator", "full_cast":
		return "nrt"
	case "editor":
		return "edt"
	case "translator":
		return "trl"
	case "illustrator":
		return "ill"
	case "abridger":
		return "abr"
	}
	return "ctb"
}

// seriesIndex is a stored position as Calibre writes one: "5", "1.5", never
// "5.000".
func seriesIndex(sort string) string {
	if !strings.Contains(sort, ".") {
		return sort
	}
	return strings.TrimSuffix(strings.TrimRight(sort, "0"), ".")
}
