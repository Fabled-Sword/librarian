package adopt

import (
	"context"
	"testing"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/sidecar"
)

// THE MIGRATION, end to end against the real schema: a tree moved to a new
// instance, scanned there from its tags, and then adopted from the sidecars it
// carried. Everything the restore claims is a join — credits on two sides,
// aliases, provenance keyed by entity — so a fake would hide exactly the
// defects worth catching.

const elsewhere = "0b0b0b0b-0000-0000-0000-000000000000"

// moved is the sidecar the old instance wrote: its edition id names nothing
// here, and it records a person's locked title, a provider's publisher, a
// cover a person chose, a pen name and identifiers on both sides.
func moved() sidecar.Book {
	return sidecar.Book{
		Writer: sidecar.Writer, Schema: sidecar.Schema, EditionID: elsewhere,
		Format: "audiobook", Title: "Roughing It", Subtitle: "A Tom Sawyer Novel",
		Publisher: "Brilliance Audio", RuntimeSeconds: 43200,
		People: []sidecar.Person{
			{Scope: "edition", Role: "narrator", Name: "Drew Ellis"},
			{Scope: "work", Role: "author", Name: "Mark Twain", AlsoKnownAs: []string{"Samuel L. Clemens"}},
		},
		Series:      []sidecar.Series{{Name: "Tom Sawyer", Position: "5", PositionSort: "5"}},
		Identifiers: []sidecar.Identifier{{Scope: "edition", Scheme: "asin", Value: "B00TEST"}, {Scope: "work", Scheme: "hardcover", Value: "hc-1"}},
		Files: []sidecar.File{
			{Ordinal: 0, Name: "Roughing It - 01.m4b", ContentHash: "h1"},
			{Ordinal: 1, Name: "Roughing It - 02.m4b", ContentHash: "h2"},
		},
		Provenance: []sidecar.Field{
			{Entity: "edition", Field: "cover", Source: "human", Locked: true},
			{Entity: "edition", Field: "publisher", Source: "provider", Ref: "hardcover"},
			{Entity: "work", Field: "title", Source: "human", Locked: true, SetAt: "2025-01-02T03:04:05Z"},
		},
	}
}

func TestATreeIsAdoptedOntoWhatTheScanBuiltPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE people, works, series, libraries, users CASCADE")
	f := dbtest.On(t, pool)
	dir := t.TempDir()
	text := func(sql string, args ...any) string {
		t.Helper()
		var out *string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("query %q: %v", sql, err)
		}
		if out == nil {
			return ""
		}
		return *out
	}

	// What the scan of the moved tree built, from tags alone: a tag spelling
	// of the author, the title lower-cased, no narrator, no series, no ids,
	// the files in the order the walk met them, and nothing decided yet.
	library := f.One(`INSERT INTO libraries (name, format) VALUES ('Audio', 'audiobook') RETURNING id`)
	root := f.One(`INSERT INTO root_folders (library_id, path) VALUES ($1, $2) RETURNING id`, library, dir)
	work := f.One(`INSERT INTO works (title, sort_title) VALUES ('roughing it', 'roughing it') RETURNING id`)
	edition := f.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, library)
	f.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
	tagged := f.One(`INSERT INTO people (name, sort_name) VALUES ('Twain, Mark', 'twain w e b') RETURNING id`)
	f.Exec(`INSERT INTO work_contributors (work_id, person_id, role, ordinal) VALUES ($1, $2, 'author', 0)`, work, tagged)
	f.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind)
	        VALUES ('work', $1, 'title', 'filetag')`, work)
	group := f.One(`INSERT INTO book_groupings (edition_id, status, decided_by)
	                VALUES ($1, 'needs_review', 'auto') RETURNING id`, edition)
	for i, h := range []string{"h2", "h1"} {
		file := f.One(`INSERT INTO media_files (content_hash, current_path, root_folder_id, size_bytes)
		               VALUES ($1, $2, $3, 1024) RETURNING id`, h, dir+"/Roughing It - 0"+h[1:]+".m4b", root)
		f.Exec(`INSERT INTO grouping_members (grouping_id, media_file_id, ordinal, role)
		        VALUES ($1, $2, $3, 'content')`, group, file, i)
	}
	if _, err := sidecar.Write(dir, moved()); err != nil {
		t.Fatalf("write the moved sidecar: %v", err)
	}

	// THE PREVIEW SAYS, AND CHANGES NOTHING.
	rep, err := Run(ctx, pool, false, nil)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if rep.Sidecars != 1 || rep.Adopted != 1 || rep.Applied {
		t.Fatalf("preview = %+v, want one book that would be adopted", rep)
	}
	if got := text(`SELECT title FROM works WHERE id = $1`, work); got != "roughing it" {
		t.Fatalf("the preview wrote: title = %q", got)
	}

	// THE PRESS.
	rep, err = Run(ctx, pool, true, nil)
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if rep.Adopted != 1 || rep.Refused != 0 {
		t.Fatalf("press = %+v, want the book adopted", rep)
	}

	// A person's locked title comes back as theirs, locked, from when they set it.
	if got := text(`SELECT title FROM works WHERE id = $1`, work); got != "Roughing It" {
		t.Errorf("title = %q, want the sidecar's", got)
	}
	if got := text(`SELECT source_kind || '/' || locked::text || '/' || to_char(set_at AT TIME ZONE 'UTC', 'YYYY')
	                   FROM field_provenance WHERE entity_kind = 'work' AND entity_id = $1 AND field_name = 'title'`,
		work); got != "human/true/2025" {
		t.Errorf("title provenance = %q, want human/true/2025", got)
	}
	if got := text(`SELECT publisher || '/' || (SELECT source_ref FROM field_provenance
	                   WHERE entity_kind = 'edition' AND entity_id = $1 AND field_name = 'publisher')
	                   FROM editions WHERE id = $1`, edition); got != "Brilliance Audio/hardcover" {
		t.Errorf("publisher = %q, want the provider's value with its origin", got)
	}
	// A value the file does not carry is not restored, and neither is its
	// origin: a person's lock over the scan's cover would protect the wrong one.
	if n := f.Count(`SELECT count(*) FROM field_provenance WHERE entity_id = $1 AND field_name = 'cover'`, edition); n != 0 {
		t.Errorf("cover provenance restored without its cover")
	}

	// Credits on their own sides, and the pen name joined to the author.
	if got := text(`SELECT string_agg(people.name || ':' || role, ',' ORDER BY role)
	                   FROM work_contributors JOIN people ON people.id = person_id WHERE work_id = $1`, work); got != "Mark Twain:author" {
		t.Errorf("work credits = %q, want only the sidecar's author", got)
	}
	if got := text(`SELECT string_agg(people.name, ',') FROM edition_contributors
	                   JOIN people ON people.id = person_id WHERE edition_id = $1`, edition); got != "Drew Ellis" {
		t.Errorf("narrators = %q", got)
	}
	if n := f.Count(`SELECT count(*) FROM person_aliases WHERE name = 'Samuel L. Clemens'`); n != 1 {
		t.Errorf("the pen name's alias was not restored")
	}

	if got := text(`SELECT series.name || ' ' || position FROM work_series
	                   JOIN series ON series.id = series_id WHERE work_id = $1`, work); got != "Tom Sawyer 5" {
		t.Errorf("series = %q", got)
	}
	if n := f.Count(`SELECT (SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND value = 'hc-1')
	                    + (SELECT count(*) FROM edition_identifiers WHERE edition_id = $2 AND value = 'B00TEST')`,
		work, edition); n != 2 {
		t.Errorf("identifiers restored = %d, want both sides", n)
	}

	// The grouping: decided, in the sidecar's order rather than the walk's.
	if got := text(`SELECT status FROM book_groupings WHERE id = $1`, group); got != "confirmed" {
		t.Errorf("grouping = %q, want confirmed", got)
	}
	if got := text(`SELECT string_agg(content_hash, ',' ORDER BY ordinal) FROM grouping_members
	                   JOIN media_files ON media_files.id = media_file_id WHERE grouping_id = $1`, group); got != "h1,h2" {
		t.Errorf("file order = %q, want the sidecar's h1,h2", got)
	}

	// The file beside the book now names the record it was adopted onto...
	back, err := sidecar.Read(dir)
	if err != nil {
		t.Fatalf("read the rewritten sidecar: %v", err)
	}
	if back.EditionID != db.UUIDString(edition) {
		t.Errorf("sidecar edition = %s, want the adopted %s", back.EditionID, db.UUIDString(edition))
	}
	// ...so a second press finds nothing to do.
	rep, err = Run(ctx, pool, true, nil)
	if err != nil {
		t.Fatalf("second press: %v", err)
	}
	if rep.Matched != 1 || rep.Adopted != 0 {
		t.Errorf("second press = %+v, want the book matched and nothing adopted", rep)
	}

	// THE DATABASE WINS. The same old sidecar, now meeting a book a person has
	// corrected here, is refused rather than written over it.
	if _, err := sidecar.Write(dir, moved()); err != nil {
		t.Fatalf("rewrite the old sidecar: %v", err)
	}
	rep, err = Run(ctx, pool, false, nil)
	if err != nil {
		t.Fatalf("preview over a corrected book: %v", err)
	}
	if rep.Refused != 1 || len(rep.Books) != 1 || rep.Books[0].Failed {
		t.Errorf("over a corrected book = %+v, want one refusal that is not a failure", rep)
	}
}
