package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// ---------- a book's own Hardcover edition ----------
//
// A reader's status goes to a Hardcover BOOK and their progress to an EDITION,
// so each edition on the shelf needs both. These two questions are what the
// resolver asks: which Hardcover editions carry this ASIN or ISBN, and which
// editions a Hardcover book names as its audio and ebook defaults. Both are
// read-only, cached, and paced with every other Hardcover call.
//
// Measured against the live API: `editions.asin` is
// the reliable ASIN lookup — the Audible platform mapping was missing for an
// edition whose asin column held it.

// HardcoverEdition is one Hardcover edition an identifier named.
type HardcoverEdition struct {
	ID     int
	BookID int
	// ReadingFormat is Hardcover's reading_format_id: 1 read, 2 listened,
	// 3 both, 4 ebook. 0 when Hardcover does not say.
	ReadingFormat int
	// Via is the identifier that named it: "asin" or "isbn".
	Via string
}

// Hardcover reading formats (reading_format_id), as the live API has them.
const (
	HardcoverFormatRead     = 1
	HardcoverFormatListened = 2
	HardcoverFormatBoth     = 3
	HardcoverFormatEbook    = 4
)

// EditionsByIdentifiers is the Hardcover editions carrying any of these
// identifiers. Empty values are not asked about; nothing to ask is no answer.
func (c *Client) EditionsByIdentifiers(ctx context.Context, asin, isbn13, isbn10 string) ([]HardcoverEdition, error) {
	type ask struct{ alias, column, value, via string }
	var asks []ask
	for _, a := range []ask{
		{"a", "asin", strings.TrimSpace(asin), "asin"},
		{"i13", "isbn_13", strings.TrimSpace(isbn13), "isbn"},
		{"i10", "isbn_10", strings.TrimSpace(isbn10), "isbn"},
	} {
		if a.value != "" {
			asks = append(asks, a)
		}
	}
	if len(asks) == 0 {
		return nil, nil
	}

	// Built from only the identifiers present: GraphQL refuses a declared
	// variable nothing uses, so a fixed query with three optional ones would
	// fail for every book that has fewer. Three top-level fields at most,
	// inside Hardcover's five.
	var decl, body []string
	vars := map[string]any{}
	keys := make([]string, 0, len(asks))
	for _, a := range asks {
		decl = append(decl, fmt.Sprintf("$%s: String!", a.alias))
		body = append(body, fmt.Sprintf(
			"%s: editions(where: {%s: {_eq: $%s}}, limit: 3) { id book_id reading_format_id }",
			a.alias, a.column, a.alias))
		vars[a.alias] = a.value
		keys = append(keys, a.alias+"="+a.value)
	}
	query := fmt.Sprintf("query EditionsByIdentifier(%s) { %s }", strings.Join(decl, ", "), strings.Join(body, " "))

	type edition struct {
		ID            int  `json:"id"`
		BookID        int  `json:"book_id"`
		ReadingFormat *int `json:"reading_format_id"`
	}
	type response struct {
		Data map[string][]edition `json:"data"`
	}
	raw, err := c.hardcoverGraphQL(ctx, "edition/identifier", strings.Join(keys, ";"), query, vars,
		func(b []byte) (bool, error) {
			var r response
			if err := json.Unmarshal(b, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			for _, list := range r.Data {
				if len(list) > 0 {
					return true, nil
				}
			}
			return false, nil
		})
	if err != nil || raw == nil {
		return nil, err
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return nil, fmt.Errorf("decode hardcover editions: %w", err)
	}
	var out []HardcoverEdition
	seen := map[int]bool{}
	for _, a := range asks {
		for _, e := range r.Data[a.alias] {
			if e.ID == 0 || e.BookID == 0 || seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			f := 0
			if e.ReadingFormat != nil {
				f = *e.ReadingFormat
			}
			out = append(out, HardcoverEdition{ID: e.ID, BookID: e.BookID, ReadingFormat: f, Via: a.via})
		}
	}
	return out, nil
}

// BookDefaults is the editions a Hardcover book names as its default audio and
// ebook editions; 0 where it names none. found is false for a book Hardcover
// does not hold.
func (c *Client) BookDefaults(ctx context.Context, bookID int) (audio, ebook int, found bool, err error) {
	if bookID <= 0 {
		return 0, 0, false, nil
	}
	type book struct {
		Audio *int `json:"default_audio_edition_id"`
		Ebook *int `json:"default_ebook_edition_id"`
	}
	type response struct {
		Data struct {
			Books []book `json:"books"`
		} `json:"data"`
	}
	raw, err := c.hardcoverGraphQL(ctx, "book/defaults", strconv.Itoa(bookID), hardcoverBookDefaults,
		map[string]any{"id": bookID},
		func(b []byte) (bool, error) {
			var r response
			if err := json.Unmarshal(b, &r); err != nil {
				return false, fmt.Errorf("decode: %w", err)
			}
			return len(r.Data.Books) > 0, nil
		})
	if err != nil || raw == nil {
		return 0, 0, false, err
	}
	var r response
	if err := json.Unmarshal(raw, &r); err != nil {
		return 0, 0, false, fmt.Errorf("decode hardcover book defaults: %w", err)
	}
	b := r.Data.Books[0]
	if b.Audio != nil {
		audio = *b.Audio
	}
	if b.Ebook != nil {
		ebook = *b.Ebook
	}
	return audio, ebook, true, nil
}

const hardcoverBookDefaults = `query BookDefaults($id: Int!) {
  books(where: {id: {_eq: $id}}, limit: 1) { default_audio_edition_id default_ebook_edition_id }
}`
