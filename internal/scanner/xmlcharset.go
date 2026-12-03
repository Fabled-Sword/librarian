package scanner

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// AN OPF THAT SAYS IT IS LATIN-1.
//
// encoding/xml reads UTF-8 and nothing else: a document declaring
// `encoding="iso-8859-1"` fails to parse at all unless the decoder is handed a
// CharsetReader. Some publishers' EPUBs declare exactly that, and without it
// the scanner reads no title and no author from them, and nothing can say
// which book they are.
//
// Latin-1 and Windows-1252 are decoded by the MOBI reader's cp1252 rather
// than by importing golang.org/x/text: one byte to one character, and a document
// labelled Latin-1 is in practice almost always Windows-1252 — its curly
// quotes and dashes sit in 0x80–0x9F, where true Latin-1 has only control
// characters — so both labels read as Windows-1252. Anything else still fails,
// as it did before.

// unmarshalXML is xml.Unmarshal that also reads a Latin-1 or Windows-1252
// document.
func unmarshalXML(raw []byte, v any) error {
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.CharsetReader = charsetReader
	return d.Decode(v)
}

// charsetReader decodes the single-byte charsets an EPUB's XML declares.
func charsetReader(label string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "iso-8859-1", "iso8859-1", "iso_8859-1", "latin1", "latin-1", "l1",
		"windows-1252", "cp1252", "us-ascii", "ascii":
	default:
		return nil, fmt.Errorf("xml: unsupported encoding %q", label)
	}
	raw, err := io.ReadAll(input)
	if err != nil {
		return nil, err
	}
	return strings.NewReader(cp1252(raw)), nil
}
