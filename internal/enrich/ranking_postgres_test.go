package enrich

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The trust ranking is one SQL function every writer asks. These pin
// what it answers, against the shipped ranking rather than a fixture one, so a
// reseed that put the file above Hardcover would fail here.

func (l *lib) allowed(id pgtype.UUID, field, kind, ref string) bool {
	l.t.Helper()
	ok, err := dbq.New(l.pool).FieldWriteAllowed(context.Background(), dbq.FieldWriteAllowedParams{
		EntityKind: "work", EntityID: id, FieldName: field, SourceKind: kind, SourceRef: ref,
	})
	if err != nil {
		l.t.Fatalf("field_write_allowed: %v", err)
	}
	return ok
}

func (l *lib) setBy(id pgtype.UUID, field, kind, ref string, locked bool) {
	l.t.Helper()
	l.Exec(`DELETE FROM field_provenance WHERE entity_id = $1 AND field_name = $2`, id, field)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref, locked)
	        VALUES ('work', $1, $2, $3, NULLIF($4, ''), $5)`, id, field, kind, ref, locked)
}

func TestTheRankingDecidesWhoMayWritePostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("The Monster Men", "Edgar Rice Burroughs", "")

	// Title unless a case names its field: OpenLibrary writes series only
	//, so its cases are asked about series.
	cases := []struct {
		name         string
		field        string
		kind, ref    string // who set the field; "" kind means nobody
		locked       bool
		writer, wref string
		want         bool
	}{
		{"nobody has claimed it", "", "", "", false, "filetag", "", true},
		{"Hardcover replaces the file", "", "filetag", "", false, "provider", "hardcover", true},
		{"the file never replaces Hardcover", "", "provider", "hardcover", false, "filetag", "", false},
		{"a field Hardcover lacks is filled from the next source", "series", "filetag", "", false, "provider", "openlibrary", true},
		{"OpenLibrary never replaces Hardcover", "series", "provider", "hardcover", false, "provider", "openlibrary", false},
		{"Hardcover replaces OpenLibrary", "series", "provider", "openlibrary", false, "provider", "hardcover", true},
		{"a source restates its own answer", "", "provider", "hardcover", false, "provider", "hardcover", true},
		{"a lock beats Hardcover", "", "filetag", "", true, "provider", "hardcover", false},
		{"a person's saved correction beats Hardcover", "", "human", "", true, "provider", "hardcover", false},
		{"a person who unlocked handed it back", "", "human", "", false, "filetag", "", true},
		{"the engine's own reading ranks last", "", "derived", "", false, "filetag", "", true},
	}
	for _, c := range cases {
		field := c.field
		if field == "" {
			field = "title"
		}
		l.Exec(`DELETE FROM field_provenance WHERE entity_id = $1`, w)
		if c.kind != "" {
			l.setBy(w, field, c.kind, c.ref, c.locked)
		}
		if got := l.allowed(w, field, c.writer, c.wref); got != c.want {
			t.Errorf("%s: field_write_allowed = %v, want %v", c.name, got, c.want)
		}
	}
}

// Language is the deliberate exception: it is read off the book's own prose, so
// the file outranks every provider.
func TestTheFilesLanguageOutranksAProviderPostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("Treasure Island", "Robert Louis Stevenson", "")
	l.setBy(w, "language", "filetag", "", false)
	if l.allowed(w, "language", "provider", "hardcover") {
		t.Error("Hardcover may overwrite a language measured from the book itself")
	}
}

// The scan's guarded statements ask the same question: once Hardcover has set a
// title or the authors, a rescan restating them from the file changes nothing.
// A guard that still checked only the lock would rewrite both.
func TestAScanCannotRestateWhatHardcoverSetPostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("Barsoom: A Princess of Mars", "Edgar Rice Burroughs", "")
	q := dbq.New(l.pool)
	ctx := context.Background()

	l.setBy(w, "title", "provider", "hardcover", false)
	if n, err := q.RefreshWorkTitleIfUnlocked(ctx, dbq.RefreshWorkTitleIfUnlockedParams{
		WorkID: w, Title: "1, part 3 - A Princess of Mars", SortTitle: "finalempire",
	}); err != nil || n != 0 {
		t.Errorf("a rescan rewrote Hardcover's title: %d rows, %v", n, err)
	}

	l.setBy(w, "authors", "provider", "hardcover", false)
	if locked, err := q.WorkAuthorshipIsLocked(ctx, w); err != nil || !locked {
		t.Errorf("authorship reads open to the file after Hardcover set it: %v, %v", locked, err)
	}
	if n, err := q.ClearDerivedWorkAuthorsIfUnlocked(ctx, w); err != nil || n != 0 {
		t.Errorf("a rescan cleared Hardcover's authors: %d rows, %v", n, err)
	}

	// And the file still refreshes what only the file has said.
	l.setBy(w, "title", "filetag", "", false)
	if n, err := q.RefreshWorkTitleIfUnlocked(ctx, dbq.RefreshWorkTitleIfUnlockedParams{
		WorkID: w, Title: "A Princess of Mars", SortTitle: "finalempire",
	}); err != nil || n != 1 {
		t.Errorf("a rescan could not restate its own title: %d rows, %v", n, err)
	}
}

// The publication date Hardcover wrote survives a scan. Hardcover
// stamped it as 'release_date' while the scan's refresh asks about
// 'original_publication_date', so on a work with one edition the refresh never
// saw the stamp and replaced Hardcover's date with the file's year, and the
// next bibliography pass wrote Hardcover's back.
func TestAScanCannotRestateADateHardcoverSetPostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("A Princess of Mars", "Edgar Rice Burroughs", "")
	q := dbq.New(l.pool)
	ctx := context.Background()
	released := time.Date(2006, 7, 17, 0, 0, 0, 0, time.UTC)
	if err := applyBook(ctx, q, w, providers.CatalogueBook{
		Provider: "hardcover", Title: "A Princess of Mars", Released: released,
	}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	fileYear := pgtype.Date{Time: time.Date(2010, 1, 1, 0, 0, 0, 0, time.UTC), Valid: true}
	if n, err := q.RefreshWorkFieldsFromFilesIfUnlocked(ctx, dbq.RefreshWorkFieldsFromFilesIfUnlockedParams{
		WorkID: w, OriginalPublicationDate: fileYear,
	}); err != nil || n != 0 {
		t.Errorf("a rescan rewrote Hardcover's date: %d rows, %v", n, err)
	}
	if got := l.text(`SELECT original_publication_date::text FROM works WHERE id = $1`, w); got != "2006-07-17" {
		t.Errorf("date = %s, want Hardcover's 2006-07-17", got)
	}

	// And the file still restates a date only the file has given.
	l.setBy(w, "original_publication_date", "filetag", "", false)
	if n, err := q.RefreshWorkFieldsFromFilesIfUnlocked(ctx, dbq.RefreshWorkFieldsFromFilesIfUnlockedParams{
		WorkID: w, OriginalPublicationDate: fileYear,
	}); err != nil || n != 1 {
		t.Errorf("a rescan could not restate its own date: %d rows, %v", n, err)
	}
}
