package sidecar

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// ADDING TO A metadata.opf ANOTHER PROGRAM WROTE.
//
// The file is that program's, so nothing already in it changes: every element,
// value, attribute and byte stays as written. What the catalogue knows and the
// file lacks is added, as new lines just before the file's closing metadata
// tag: a title when it has none, authors when it names nobody, narrators when
// it names none, an identifier for each scheme it does not carry, a series when
// it states none, and a description, language, publisher or date when it has
// none. A value the file already holds is never "corrected", even where the
// catalogue disagrees: the file is the other program's statement, and other
// tools read it.
//
// Fabled Librarian's own record and producer line are never added, so the file
// stays another program's: the next pass merges again rather than replacing it.

// ErrNotMergeable — the existing metadata.opf is another program's, in a shape
// lines cannot safely be added to: no closing metadata tag, or no dc and opf
// prefixes declared for the elements that would be added. It is left as it is.
var ErrNotMergeable = errors.New("sidecar: another program's metadata.opf, in a shape nothing can be added to safely")

// closeMetadata is the closing tag of an OPF's metadata element, prefixed or not.
var closeMetadata = regexp.MustCompile(`</(?:[A-Za-z_][\w.-]*:)?metadata\s*>`)

// foreign is what a merge needs to know of an existing OPF. Tags carry no
// namespace, so dc:title and title, opf:scheme and scheme, all match.
type foreign struct {
	Metadata struct {
		Titles      []string        `xml:"title"`
		Creators    []opfCreatorAny `xml:"creator"`
		Contribs    []opfCreatorAny `xml:"contributor"`
		Identifiers []struct {
			Scheme string `xml:"scheme,attr"`
		} `xml:"identifier"`
		Descriptions []string  `xml:"description"`
		Languages    []string  `xml:"language"`
		Publishers   []string  `xml:"publisher"`
		Dates        []string  `xml:"date"`
		Metas        []opfMeta `xml:"meta"`
	} `xml:"metadata"`
}

// opfCreatorAny is a dc:creator or dc:contributor, whatever its prefixes.
type opfCreatorAny struct {
	Role string `xml:"role,attr"`
	Name string `xml:",chardata"`
}

// mergeOPF adds to existing what b holds and existing lacks. changed is false
// when nothing is missing, and the bytes are then existing itself.
func mergeOPF(existing []byte, b Book) (merged []byte, changed bool, err error) {
	var f foreign
	if err := xml.Unmarshal(existing, &f); err != nil {
		return nil, false, fmt.Errorf("%w: %v", ErrNotMergeable, err)
	}
	m := f.Metadata
	want := metadataOf(b)

	has := func(name string) bool {
		for _, meta := range m.Metas {
			if meta.Name == name {
				return true
			}
		}
		return false
	}
	roles := map[string]bool{}
	for _, c := range append(append([]opfCreatorAny{}, m.Creators...), m.Contribs...) {
		roles[strings.ToLower(strings.TrimSpace(c.Role))] = true
	}
	schemes := map[string]bool{}
	for _, id := range m.Identifiers {
		schemes[strings.ToLower(strings.TrimSpace(id.Scheme))] = true
	}

	var add []string
	el := func(tag, attrs, value string) {
		if strings.TrimSpace(value) == "" {
			return
		}
		add = append(add, fmt.Sprintf("<%s%s>%s</%s>", tag, attrs, escape(value), tag))
	}
	if len(m.Titles) == 0 {
		el("dc:title", "", want.Title)
	}
	if len(m.Creators) == 0 {
		for _, c := range want.Creators {
			if c.Role == "aut" {
				el("dc:creator", ` opf:role="aut"`, c.Name)
			}
		}
	}
	if !roles["nrt"] {
		for _, c := range want.Creators {
			if c.Role == "nrt" {
				el("dc:creator", ` opf:role="nrt"`, c.Name)
			}
		}
	}
	for _, id := range want.Identifiers {
		// The edition's own uuid is Librarian's, and Calibre's file already
		// carries a uuid of its own.
		s := strings.ToLower(id.Scheme)
		if s == "uuid" || schemes[s] {
			continue
		}
		schemes[s] = true
		el("dc:identifier", fmt.Sprintf(` opf:scheme="%s"`, escape(id.Scheme)), id.Value)
	}
	if len(m.Descriptions) == 0 {
		el("dc:description", "", want.Description)
	}
	if len(m.Languages) == 0 {
		el("dc:language", "", want.Language)
	}
	if len(m.Publishers) == 0 {
		el("dc:publisher", "", want.Publisher)
	}
	if len(m.Dates) == 0 {
		el("dc:date", "", want.Date)
	}
	if !has("calibre:series") {
		for _, meta := range want.Metas {
			if meta.Name == "calibre:series" || meta.Name == "calibre:series_index" {
				add = append(add, fmt.Sprintf(`<meta name="%s" content="%s"/>`, meta.Name, escape(meta.Content)))
			}
		}
	}
	if len(add) == 0 {
		return existing, false, nil
	}

	// The elements added use the dc: and opf: prefixes, so the file has to
	// declare both; a file that names them some other way is left alone.
	if !bytes.Contains(existing, []byte(`xmlns:dc=`)) ||
		(bytes.Contains([]byte(strings.Join(add, "")), []byte("opf:")) && !bytes.Contains(existing, []byte(`xmlns:opf=`))) {
		return nil, false, ErrNotMergeable
	}
	ends := closeMetadata.FindAllIndex(existing, -1)
	if len(ends) == 0 {
		return nil, false, ErrNotMergeable
	}
	at := ends[len(ends)-1][0]

	// On a line of its own, the closing tag's line is where the additions go,
	// indented as the element above it is. Otherwise they go just before the
	// tag, on its line.
	var out bytes.Buffer
	lineStart := bytes.LastIndexByte(existing[:at], '\n') + 1
	if strings.TrimSpace(string(existing[lineStart:at])) != "" || lineStart == 0 {
		out.Write(existing[:at])
		out.WriteString(strings.Join(add, ""))
		out.Write(existing[at:])
		return out.Bytes(), true, nil
	}
	indent := string(existing[lineStart:at]) + "  "
	if prev := bytes.LastIndexByte(existing[:lineStart-1], '\n') + 1; prev < lineStart-1 {
		line := string(existing[prev : lineStart-1])
		indent = line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	}
	out.Write(existing[:lineStart])
	for _, line := range add {
		out.WriteString(indent)
		out.WriteString(line)
		out.WriteString("\n")
	}
	out.Write(existing[lineStart:])
	return out.Bytes(), true, nil
}

// escape is s as XML character data or an attribute value.
func escape(s string) string {
	var b bytes.Buffer
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}
