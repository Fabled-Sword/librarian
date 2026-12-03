package enrich

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// A shelf book on a thin record moves to the better-read record of the same
// book, against a real database: the three shapes it handles, and
// what keeps the pass from moving a book it should not.

func (l *lib) moveToBetter() BetterRecordReport {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool)}
	rep := svc.MoveToBetterRecords(context.Background())
	if rep.Error != "" {
		l.t.Fatalf("better records: %s", rep.Error)
	}
	return rep
}

// keep stores a record nothing holds, as the bibliography pass stores every
// book it reads.
func (l *lib) keep(b providers.CatalogueBook) providers.CatalogueBook {
	l.t.Helper()
	b = record(b)
	l.Exec(`INSERT INTO provider_records (provider_code, kind, external_id, payload) VALUES ('hardcover', 'book', $1, $2)
	        ON CONFLICT DO NOTHING`, b.ID, b.Record)
	return b
}

// holding ties a shelf book to a record, applied, as adoption leaves one.
func (l *lib) holding(work pgtype.UUID, b providers.CatalogueBook) {
	l.t.Helper()
	b = l.keep(b)
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2)`, work, b.ID)
	l.Exec(`INSERT INTO catalogue_facts (work_id, provider_code, readers, author_credit, applied_at) VALUES ($1, 'hardcover', $2, true, now())`, work, b.Readers)
}

func (l *lib) records(work pgtype.UUID) []string {
	l.t.Helper()
	var ids []string
	if err := l.pool.QueryRow(context.Background(),
		`SELECT COALESCE(array_agg(value ORDER BY value), '{}') FROM work_identifiers WHERE work_id = $1 AND scheme = 'hardcover'`,
		work).Scan(&ids); err != nil {
		l.t.Fatal(err)
	}
	return ids
}

var (
	chatrian     = []providers.Credit{{ID: "85052", Name: "Erckmann-Chatrian"}}
	writers      = []providers.Credit{{ID: "160994", Name: "Émile Erckmann"}, {ID: "250812", Name: "Alexandre Chatrian"}}
	thinWaterloo = providers.CatalogueBook{ID: "2780484", Title: "Waterloo", Readers: 2, Authors: writers}
	readWaterloo = providers.CatalogueBook{ID: "434434", Title: "Waterloo", Readers: 3466, Authors: chatrian,
		Description: "The second Romans Nationaux novel.", Languages: []string{"en"}}
)

// Waterloo: the better record is held by nothing at all. The book takes
// it, its facts wait for adoption to write them, and the thin one is aliased so
// the next bibliography pass reads it as a duplicate.
func TestAShelfBookMovesToTheBetterReadRecordPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Erckmann-Chatrian")
	shelf := l.shelfBook("Waterloo", author, 0)
	l.holding(shelf, thinWaterloo)
	l.keep(readWaterloo)

	rep := l.moveToBetter()
	if rep.Considered != 1 || rep.Moved != 1 {
		t.Fatalf("report %+v, want the one book moved", rep)
	}
	if got := l.records(shelf); len(got) != 1 || got[0] != "434434" {
		t.Errorf("the book holds %q, want only the better-read record", got)
	}
	if got := l.text(`SELECT same_as FROM record_aliases WHERE provider = 'hardcover' AND record_id = '2780484'`); got != "434434" {
		t.Errorf("the thin record is aliased to %q", got)
	}
	if n := l.Count(`SELECT count(*) FROM catalogue_facts WHERE work_id = $1 AND readers = 3466 AND applied_at IS NULL`, shelf); n != 1 {
		t.Error("the better record's facts are not waiting to be written")
	}
	// Adoption writes it, as it writes any record a book took.
	if rep := l.adopt(); rep.Applied != 1 {
		t.Errorf("adoption applied %d records, want the moved one", rep.Applied)
	}
	if got := l.text(`SELECT description FROM works WHERE id = $1`, shelf); got != "The second Romans Nationaux novel." {
		t.Errorf("description = %q, want the better record's", got)
	}
	// Settled: nothing left to move, the second time.
	if again := l.moveToBetter(); again.Considered != 0 || again.Moved != 0 {
		t.Errorf("second run: %+v", again)
	}

	// The bibliography pass reads both records again. The thin one is a
	// duplicate of the one the book holds now, not a book of its own.
	works := l.Count(`SELECT count(*) FROM works`)
	cat := l.runCatalogue(&catalogue{
		authors: map[string]providers.Author{"Erckmann-Chatrian": {Provider: "hardcover", ID: "85052",
			Name: "Erckmann-Chatrian", ByIdentifier: true, Record: json.RawMessage(`{"id":85052,"name":"Erckmann-Chatrian"}`)}},
		books: map[string][]providers.CatalogueBook{"85052": {record(thinWaterloo), record(readWaterloo)}},
	})
	if cat.Error != "" || cat.Aliased != 1 {
		t.Fatalf("bibliography: %+v, want the thin record aliased", cat)
	}
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE scheme = 'hardcover' AND value = '2780484'`); n != 0 {
		t.Error("the thin record was made into a book again")
	}
	if n := l.Count(`SELECT count(*) FROM works`); n != works {
		t.Errorf("%d works, want %d", n, works)
	}
}

// A title spelled another way still finds the better record: a leading
// article and a hyphen are spelling, not another book. "Maneaters of
// Tsavo" moves to "The Man-Eaters of Tsavo".
func TestABetterRecordSpelledAnotherWayIsFoundPostgres(t *testing.T) {
	l := newLib(t)
	adams := []providers.Credit{{ID: "327383", Name: "Lewis Carroll"}}
	author := l.person("Lewis Carroll")
	shelf := l.shelfBook("Maneaters of Tsavo", author, 0)
	l.holding(shelf, providers.CatalogueBook{ID: "2960138", Title: "Maneaters of Tsavo", Authors: adams})
	l.keep(providers.CatalogueBook{ID: "383324", Title: "The Man-Eaters of Tsavo", Readers: 836,
		Authors: adams, Languages: []string{"en"}})

	if rep := l.moveToBetter(); rep.Moved != 1 {
		t.Fatalf("report %+v, want the book moved", rep)
	}
	if got := l.records(shelf); len(got) != 1 || got[0] != "383324" {
		t.Errorf("the book holds %q, want the better-read record", got)
	}
}

// What keeps the pass off a book: a person said the copy is not that record,
// or another shelf book holds it.
func TestABetterRecordIsNotTakenAgainstAPersonOrAnotherBookPostgres(t *testing.T) {
	setup := func(t *testing.T) (*lib, pgtype.UUID) {
		l := newLib(t)
		shelf := l.shelfBook("Waterloo", l.person("Erckmann-Chatrian"), 0)
		l.holding(shelf, thinWaterloo)
		return l, shelf
	}

	t.Run("refused", func(t *testing.T) {
		l, shelf := setup(t)
		l.keep(readWaterloo)
		l.Exec(`INSERT INTO record_refusals (edition_id, provider, record_id) VALUES ($1, 'hardcover', '434434')`, l.editionOf(shelf))
		if rep := l.moveToBetter(); rep.Considered != 0 || rep.Moved != 0 {
			t.Errorf("report %+v, want the refused record left alone", rep)
		}
	})
	t.Run("another shelf book holds it", func(t *testing.T) {
		l, shelf := setup(t)
		other := l.shelfBook("Waterloo", l.person("Someone Else"), 0)
		l.holding(other, readWaterloo)
		if rep := l.moveToBetter(); rep.Moved != 0 {
			t.Errorf("report %+v, want nothing moved", rep)
		}
		if got := l.records(shelf); len(got) != 1 || got[0] != "2780484" {
			t.Errorf("the book holds %q", got)
		}
	})
}
