package enrich

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A book whose own file names a different book, taken off the record and
// matched again.

// namedPerson is a person keyed the way ingest keys them. l.person's
// lower(name) is not what RematchMisidentified upserts on, and a fixture that
// disagreed would make the test pass by creating a second person.
func (l *lib) namedPerson(name string) pgtype.UUID {
	l.t.Helper()
	return l.One(`INSERT INTO people (name, sort_name) VALUES ($1, $2) RETURNING id`,
		name, grouping.NormalizePerson(name))
}

func (l *lib) primaryWork(edition pgtype.UUID) pgtype.UUID {
	l.t.Helper()
	return l.One(`SELECT work_id FROM edition_works WHERE edition_id = $1 AND ordinal = 0`, edition)
}

func (l *lib) rematchMisidentified(edition pgtype.UUID, authors ...string) {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	if err := svc.RematchMisidentified(context.Background(), edition, authors); err != nil {
		l.t.Fatalf("rematch misidentified: %v", err)
	}
}

// An EPUB of Twenty Years After shares a work with The Hunting of the Snark
// audiobook. The record is right for the audiobook, so the ebook leaves it —
// and the audiobook keeps every bit of it.
func TestABookWhoseFileNamesAnotherBookLeavesASharedRecordPostgres(t *testing.T) {
	l := newLib(t)
	adams := l.namedPerson("Lewis Carroll")
	dumas := l.namedPerson("Alexandre Dumas")

	shared := l.shelfBook("The Hunting of the Snark", adams, 0)
	audiobook := l.editionOf(shared)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '154964')`, shared)
	l.setBy(shared, "title", "provider", "hardcover", false)

	// The ebook, joined onto that work the way an adoption joins one.
	own := l.shelfBook("The Hunting of the Snark", adams, 0)
	ebook := l.editionOf(own)
	l.Exec(`UPDATE edition_works SET work_id = $2 WHERE edition_id = $1`, ebook, shared)
	l.Exec(`DELETE FROM works WHERE id = $1`, own)
	l.filedAs(ebook, "Twenty Years After")

	// Dumas's record, stored by an earlier bibliography read.
	l.stored(providers.CatalogueBook{ID: "999", Title: "Twenty Years After", Readers: 900}, dumas)

	l.rematchMisidentified(ebook, "Alexandre Dumas")

	if got := l.primaryWork(audiobook); got != shared {
		t.Fatalf("the audiobook left its own record")
	}
	if got := l.title(shared); got != "The Hunting of the Snark" {
		t.Errorf("the audiobook's title = %q, want it untouched", got)
	}
	if got := l.providerID(shared); got != "154964" {
		t.Errorf("the audiobook's match = %q, want it untouched", got)
	}
	work := l.primaryWork(ebook)
	if work == shared {
		t.Fatal("the ebook is still on The Hunting of the Snark")
	}
	if got := l.providerID(work); got != "999" {
		t.Errorf("the ebook's match = %q, want Dumas's record", got)
	}
	if n := l.Count(`SELECT count(*)::int FROM work_contributors
	                 WHERE work_id = $1 AND person_id = $2 AND role = 'author'`, work, dumas); n != 1 {
		t.Errorf("the ebook is not credited to the author its file names")
	}
}

// A record only this book held goes with it — nothing else describes it, and a
// work left behind would be an empty card on the shelf. And a book with no
// stored record to match waits for its author's bibliography, as the button's
// own no-match does.
func TestTheWrongRecordGoesWhenNothingElseHoldsItPostgres(t *testing.T) {
	l := newLib(t)
	adams := l.namedPerson("Lewis Carroll")
	wrong := l.shelfBook("The Hunting of the Snark", adams, 0)
	ebook := l.editionOf(wrong)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '154964')`, wrong)
	l.filedAs(ebook, "Twenty Years After")

	l.rematchMisidentified(ebook, "Alexandre Dumas")

	if n := l.Count(`SELECT count(*)::int FROM works WHERE id = $1`, wrong); n != 0 {
		t.Error("the wrong record outlived the only book it was on")
	}
	work := l.primaryWork(ebook)
	if got := l.title(work); got != "Twenty Years After" {
		t.Errorf("title = %q, want the folder's", got)
	}
	if n := l.dueAuthors(work); n != 1 {
		t.Errorf("%d authors due, want the file's author made due for a read", n)
	}
}
