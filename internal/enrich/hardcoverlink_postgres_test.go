package enrich

import (
	"context"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The Hardcover linking pass against a real database: what it reads
// (the work's catalogue match, the edition's identifiers), what it stores, and
// that a person's pick is never re-derived over.

type fakeHardcover struct {
	byASIN   map[string][]providers.HardcoverEdition
	byISBN   map[string][]providers.HardcoverEdition
	defaults map[int][2]int
	books    map[int]providers.CatalogueBook
	asked    int
}

func (f *fakeHardcover) BookByID(_ context.Context, _, id string) (providers.CatalogueBook, bool, error) {
	n, _ := strconv.Atoi(id)
	b, ok := f.books[n]
	return b, ok, nil
}

func (f *fakeHardcover) EditionsByIdentifiers(_ context.Context, asin, isbn13, isbn10 string) ([]providers.HardcoverEdition, error) {
	f.asked++
	out := append([]providers.HardcoverEdition{}, f.byASIN[asin]...)
	out = append(out, f.byISBN[isbn13]...)
	return append(out, f.byISBN[isbn10]...), nil
}

func (f *fakeHardcover) BookDefaults(_ context.Context, id int) (int, int, bool, error) {
	d, ok := f.defaults[id]
	return d[0], d[1], ok, nil
}

func (l *lib) hardcoverLink(ed pgtype.UUID) dbq.HardcoverLink {
	l.t.Helper()
	row, err := dbq.New(l.pool).GetHardcoverLink(context.Background(), ed)
	if err != nil {
		l.t.Fatalf("read link: %v", err)
	}
	return row
}

func TestEveryEditionGetsItsHardcoverBookAndEditionOrAReasonPostgres(t *testing.T) {
	l := newLib(t)
	// An audiobook with an ASIN Hardcover holds.
	_, byASIN := l.recording("The Prince and the Pauper", "B0FAKE0020")
	// An audiobook the catalogue matched, with no identifier: the book's
	// default audio edition.
	matched, byWork := l.recording("The Monster Men", "")
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '55')`, matched)
	// Nothing to go on.
	_, bare := l.recording("Nobody Knows", "")

	src := &fakeHardcover{
		byASIN:   map[string][]providers.HardcoverEdition{"B0FAKE0020": {{ID: 30385446, BookID: 467611, ReadingFormat: 2, Via: "asin"}}},
		defaults: map[int][2]int{55: {5501, 5502}},
	}
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Hardcover: src}
	rep := svc.LinkHardcover(context.Background())
	if rep.Considered != 3 || rep.Linked != 2 || rep.WithEdition != 2 || rep.Unmatched != 1 {
		t.Fatalf("report = %+v", rep)
	}

	if got := l.hardcoverLink(byASIN); got.State != "linked" || *got.BookID != 467611 || *got.EditionHcID != 30385446 || got.How != "asin" {
		t.Errorf("by ASIN = %+v", got)
	}
	if got := l.hardcoverLink(byWork); got.State != "linked" || *got.BookID != 55 || *got.EditionHcID != 5501 || got.How != "default" {
		t.Errorf("by the catalogue's match = %+v", got)
	}
	if got := l.hardcoverLink(bare); got.State != "unmatched" || got.Reason == "" || got.BookID != nil {
		t.Errorf("with nothing = %+v", got)
	}

	// Nothing is due again straight away: a second run asks about nobody.
	src.asked = 0
	if rep := svc.LinkHardcover(context.Background()); rep.Considered != 0 || src.asked != 0 {
		t.Errorf("second run = %+v, asked %d", rep, src.asked)
	}

	// A person's pick stands through a catalogue change that would otherwise
	// make the edition due.
	l.Exec(`UPDATE hardcover_links SET book_id = 999, how = 'person' WHERE edition_id = $1`, byWork)
	svc.LinkHardcover(context.Background())
	if got := l.hardcoverLink(byWork); *got.BookID != 999 {
		t.Errorf("a person's pick was re-derived: %+v", got)
	}

	// A catalogue match that changes makes an automatic link due again.
	l.Exec(`UPDATE work_identifiers SET value = '66' WHERE work_id = $1 AND scheme = 'hardcover'`, matched)
	l.Exec(`UPDATE hardcover_links SET how = 'default', chosen_by = NULL, book_id = 55 WHERE edition_id = $1`, byWork)
	src.defaults[66] = [2]int{6601, 6602}
	svc.LinkHardcover(context.Background())
	if got := l.hardcoverLink(byWork); *got.BookID != 66 || *got.EditionHcID != 6601 {
		t.Errorf("after the catalogue re-matched = %+v", got)
	}
}

// One book, two Hardcover records: Waterloo's own ISBN names the
// real record, the catalogue matched a thin one. The same title and author
// settle it to the identifier's book; Hardcover's own duplicate pointer
// settles it to the record Hardcover calls the book; a different title stays
// a question for a person.
func TestAnIdentifiersBookThatIsTheCataloguesBookIsLinkedPostgres(t *testing.T) {
	l := newLib(t)
	chatrian := l.person("Settle Chatrian")
	shelf := func(title, asin, book string) pgtype.UUID {
		w, ed := l.recording(title, asin)
		l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, chatrian)
		l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2)`, w, book)
		return ed
	}
	waterloo := shelf("Settle Waterloo", "B0FAKE0023", "2780484")
	copied := shelf("Settle Copied", "B0FAKE0024", "5100")
	prime := shelf("Settle Kings Prime", "B0FAKE0025", "484948")

	credit := []providers.Credit{{ID: "85052", Name: "Settle Chatrian"}}
	src := &fakeHardcover{
		byASIN: map[string][]providers.HardcoverEdition{
			"B0FAKE0023": {{ID: 4344, BookID: 434434, ReadingFormat: 2, Via: "asin"}},
			"B0FAKE0024": {{ID: 5200, BookID: 5201, ReadingFormat: 2, Via: "asin"}},
			"B0FAKE0025": {{ID: 3864, BookID: 386446, ReadingFormat: 2, Via: "asin"}},
		},
		defaults: map[int][2]int{5100: {5101, 5102}},
		books: map[int]providers.CatalogueBook{
			434434: {ID: "434434", Title: "Settle Waterloo", Authors: credit, Readers: 3663},
			5201:   {ID: "5201", Title: "Settle Copied", Authors: credit, CanonicalID: "5100"},
			386446: {ID: "386446", Title: "Settle Kings", Authors: credit, Readers: 9000},
		},
	}
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Hardcover: src}
	rep := svc.LinkHardcover(context.Background())
	if rep.Settled != 2 || rep.Ambiguous != 1 {
		t.Fatalf("report = %+v, want two settled and one left", rep)
	}
	if got := l.hardcoverLink(waterloo); got.State != "linked" || *got.BookID != 434434 || *got.EditionHcID != 4344 || got.How != "asin" {
		t.Errorf("the identifier's book = %+v", got)
	}
	if got := l.hardcoverLink(copied); got.State != "linked" || *got.BookID != 5100 || *got.EditionHcID != 5101 {
		t.Errorf("Hardcover's own book = %+v", got)
	}
	if got := l.hardcoverLink(prime); got.State != "ambiguous" || got.BookID != nil {
		t.Errorf("a different title = %+v, want it left to a person", got)
	}

	// Settled is settled: the next run does not ask about the linked two
	// again, though their book is not the catalogue's.
	l.Exec(`UPDATE hardcover_links SET checked_at = now() - interval '1 hour'`)
	src.asked = 0
	svc.LinkHardcover(context.Background())
	if src.asked != 0 {
		t.Errorf("asked Hardcover %d times about books it settled", src.asked)
	}
}
