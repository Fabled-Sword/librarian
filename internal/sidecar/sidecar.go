// Package sidecar writes a book's record next to the book as a Calibre-style
// metadata.opf, so the library describes itself to any tool that reads one
// (Calibre, Audiobookshelf, a downloader checking what is held) and can be
// rebuilt when Fabled Librarian is not running.
//
// AN EXPORT, NEVER AN INPUT. The database is the only authority; this file is a
// projection of it. Where the two disagree the database wins and the file is
// rewritten. The OPF carries the full record in one <meta> element
// (scanner.OwnRecordMeta), which is how a scan recognises the file as ours and
// declines to read it back as evidence about the book. The standard Dublin Core
// fields beside it are for other programs.
//
// A metadata.opf another program left beside a book is read by the scan first
// (scanner.adoptPackage), so what it said is in the catalogue before this
// package replaces it.
package sidecar

import (
	"encoding/json"
	"fmt"
)

// Name is the file written beside a book's content files.
const Name = "metadata.opf"

// LegacyName is the JSON sidecar earlier versions wrote. Write removes one of
// ours once the OPF beside it is in place.
const LegacyName = "fabledlibrarian.json"

// Writer identifies who produced a sidecar, so a reader can tell ours from
// somebody else's before believing a word of it.
const Writer = "fabledlibrarian"

// Schema is the format version. Bumped when a field changes meaning, never for
// an addition — a reader that ignores unknown fields survives those.
const Schema = 1

// Book is one edition as the sidecar states it.
//
// FIELD ORDER IS THE RENDERED ORDER, and the rendered bytes are compared to
// decide whether to write. So is every slice's order, which is why the queries
// behind this sort explicitly rather than leaving it to the planner.
//
// NO TIMESTAMP ANYWHERE IN HERE. An obvious "written_at" would make every render
// differ from the last, which would defeat the idempotent write and churn the
// mtime of every book on every pass — the exact thing the task singles out.
// When a sidecar was written is a fact about the file, and the filesystem
// already records it.
type Book struct {
	// Writer and Schema first, so the two questions a reader must answer before
	// trusting anything — who wrote this, and in what format — are answerable
	// from the first line without parsing the rest.
	Writer string `json:"writer"`
	Schema int    `json:"schema"`

	EditionID string `json:"edition_id"`
	WorkID    string `json:"work_id,omitempty"`
	Format    string `json:"format,omitempty"`

	Title    string `json:"title"`
	Subtitle string `json:"subtitle,omitempty"`
	// EditionMarker is what this edition IS when the work has more than one —
	// "GraphicAudio", "Dramatized Adaptation". Written whether or not the folder
	// name carries it: the folder only states it when a sibling forces the
	// issue, and the sidecar describes the book rather than the shelf.
	EditionMarker string `json:"edition_marker,omitempty"`
	Language      string `json:"language,omitempty"`
	Abridged      bool   `json:"abridged,omitempty"`
	Publisher     string `json:"publisher,omitempty"`
	// Released is this edition's date; FirstPublished is the work's. Both, and
	// not one: a 2011 audiobook of a 1979 novel is two facts, and collapsing
	// them is how a shelf comes to think the novel is from 2011.
	Released       string `json:"released,omitempty"`
	FirstPublished string `json:"first_published,omitempty"`
	RuntimeSeconds int    `json:"runtime_seconds,omitempty"`
	PageCount      int    `json:"page_count,omitempty"`
	Description    string `json:"description,omitempty"`

	People      []Person     `json:"people,omitempty"`
	Series      []Series     `json:"series,omitempty"`
	Identifiers []Identifier `json:"identifiers,omitempty"`
	Files       []File       `json:"files,omitempty"`
	Provenance  []Field      `json:"provenance,omitempty"`
}

// Person is one credit.
type Person struct {
	// Scope says which side of the work/edition split this credit lives on, so
	// a restore puts it back where it came from rather than making every
	// narrator an author of the work.
	Scope   string `json:"scope"`
	Role    string `json:"role"`
	Ordinal int    `json:"ordinal"`
	Name    string `json:"name"`
	// SortName is what a lookup matches on — grouping.NormalizePerson(Name).
	// Written rather than left to be recomputed, so a reader can see what this
	// instance actually matched by, and a difference between the two is visible
	// instead of silent.
	SortName string `json:"sort_name,omitempty"`
	// AlsoKnownAs are the spellings a merge retired into this person.
	//
	// THE REASON THIS FIELD EXISTS. After a merge only one of the two names
	// appears anywhere in the tree, and the fact that they are one person lives
	// only in FL's database. Without this, a reimport into a fresh instance
	// meets the retired spelling again and rebuilds exactly the duplicate the
	// merge removed — the failure person_aliases prevents, one layer out.
	AlsoKnownAs []string `json:"also_known_as,omitempty"`
}

// Series is one series membership, with the position as the source stated it.
type Series struct {
	Name string `json:"name"`
	// Position is the source's own string: "1-2" and "下" are real values here,
	// so it is never parsed into a number on the way out.
	Position string `json:"position,omitempty"`
	// PositionSort is the sortable projection, absent when the position has
	// none. Both are written because rendering must not lose the original and
	// ordering must not depend on re-parsing it.
	PositionSort string `json:"position_sort,omitempty"`
}

// Identifier is one provider or standard id.
type Identifier struct {
	Scope  string `json:"scope"`
	Scheme string `json:"scheme"`
	Value  string `json:"value"`
}

// File is one of the book's content files.
type File struct {
	// Ordinal and Role are the grouping's decision about this file — which part
	// it is, and whether it is content or an extra. That decision is what the
	// grouping engine exists to make and the thing least recoverable from a
	// directory listing, so it goes in the file.
	Ordinal int    `json:"ordinal"`
	Role    string `json:"role,omitempty"`
	// Name, not a path. A path is wrong the moment the tree moves, and the
	// sidecar sits in the same directory as the file it names.
	Name string `json:"name"`
	// ContentHash is the identity. A future tool matches a file to its record
	// by this, which is what makes the export portable rather than dependent on
	// nobody ever renaming anything.
	ContentHash string `json:"content_hash"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	// DurationSeconds as text, because the column is numeric and a float here
	// would render 4399.140875 differently on different platforms — which would
	// make the idempotent write rewrite the file forever.
	DurationSeconds string `json:"duration_seconds,omitempty"`
}

// Field is one value's origin.
type Field struct {
	Entity string `json:"entity"`
	Field  string `json:"field"`
	// Source is 'human', 'filetag', 'provider' or 'derived'.
	// Carrying it is what lets a restore tell a person's correction from a
	// provider's guess instead of having to treat them alike.
	Source string `json:"source"`
	Ref    string `json:"ref,omitempty"`
	Locked bool   `json:"locked,omitempty"`
	SetAt  string `json:"set_at,omitempty"`
}

// Render is the metadata.opf to put on disk.
//
// Deterministic by construction — struct fields render in declaration order and
// every slice arrives pre-sorted. That is what the idempotent write depends on.
func Render(b Book) ([]byte, error) {
	record, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("sidecar: render: %w", err)
	}
	out, err := renderOPF(b, string(record))
	if err != nil {
		return nil, fmt.Errorf("sidecar: render: %w", err)
	}
	return out, nil
}

// ErrNotOurs is returned by Parse for a file some other program wrote.
var ErrNotOurs = fmt.Errorf("sidecar: not written by %s", Writer)

// Parse reads the record back out of a metadata.opf, refusing a file another
// program wrote.
//
// For adopting a tree when there is no database: a deliberate operator action,
// never part of a scan. Without the refusal Librarian would read some other
// tool's OPF as its own record.
func Parse(data []byte) (Book, error) {
	record, err := recordOf(data)
	if err != nil {
		return Book{}, err
	}
	return parseRecord([]byte(record))
}

// parseRecord reads the record's JSON, which is also the whole of a LegacyName
// file.
func parseRecord(data []byte) (Book, error) {
	var b Book
	if err := json.Unmarshal(data, &b); err != nil {
		return Book{}, fmt.Errorf("sidecar: parse: %w", err)
	}
	if b.Writer != Writer {
		return Book{}, ErrNotOurs
	}
	// A LOWER schema is readable and a HIGHER one is not. Schema only moves when
	// a field changes meaning, so a file from the future may say something this
	// build would misread — and misreading a migration is worse than refusing
	// it. Additions never move the number, so they arrive as ignored fields.
	if b.Schema > Schema {
		return Book{}, fmt.Errorf("sidecar: schema %d is newer than this build's %d",
			b.Schema, Schema)
	}
	return b, nil
}
