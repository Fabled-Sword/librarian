package enrich

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// collision is the card a scan raises when an edition's files carry an
// identifier another edition already holds, on books catalogued as the given
// Hardcover books (0 for none).
func (l *lib) collision(scheme, value string, claimantBook, ownerBook int) (claimant, owner pgtype.UUID) {
	l.t.Helper()
	cw, claimant := l.recording("claimant", "")
	ow, owner := l.recording("holder", "")
	for w, b := range map[pgtype.UUID]int{cw: claimantBook, ow: ownerBook} {
		if b != 0 {
			l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2::int::text)`, w, b)
		}
	}
	l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, $2, $3)`, owner, scheme, value)
	l.Exec(`INSERT INTO metadata_alerts (library_id, entity_kind, entity_id, field_name, kind, severity, detail)
	        VALUES ($1, 'edition', $2, 'identifier:' || $3::text, 'scan_warning', 'warning',
	                jsonb_build_object('message', 'identifier ' || $3::text || '=' || $4::text || ' already names another edition'))`,
		l.id, claimant, scheme, value)
	return claimant, owner
}

func (l *lib) holderOf(scheme, value string) pgtype.UUID {
	l.t.Helper()
	return l.One(`SELECT edition_id FROM edition_identifiers WHERE scheme = $1 AND value = $2`, scheme, value)
}

func (l *lib) verdict(edition pgtype.UUID, scheme, value string) string {
	l.t.Helper()
	return l.text(`SELECT verdict FROM identifier_verdicts WHERE edition_id = $1 AND scheme = $2 AND value = $3`,
		edition, scheme, value)
}

func (l *lib) openIdentifierCard(edition pgtype.UUID) bool {
	l.t.Helper()
	return l.text(`SELECT count(*)::text FROM metadata_alerts WHERE entity_id = $1
	               AND field_name LIKE 'identifier:%' AND resolved_at IS NULL`, edition) != "0"
}

func TestAnIdentifierTwoEditionsClaimIsSettledByTheBookItNamesPostgres(t *testing.T) {
	l := newLib(t)
	// The ISBN names the claimant's book, so the holder's data is wrong.
	rightClaimant, wrongHolder := l.collision("isbn13", "9780000000163", 101, 102)
	l.Exec(`INSERT INTO hardcover_links (edition_id, state, book_id) VALUES ($1, 'linked', 102)`, wrongHolder)
	// The ISBN names the holder's book, so the claimant carries another book's number.
	wrongClaimant, rightHolder := l.collision("isbn13", "9780000000354", 201, 202)
	// A two-book collection's ISBN on a single volume names neither.
	collectionISBN, _ := l.collision("isbn13", "9780000000347", 12, 13)

	src := &fakeHardcover{byISBN: map[string][]providers.HardcoverEdition{
		"9780000000163": {{ID: 1, BookID: 101}},
		"9780000000354": {{ID: 2, BookID: 202}},
		"9780000000347": {{ID: 3, BookID: 301}},
	}}
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Hardcover: src}
	rep := svc.SettleIdentifierCollisions(context.Background())
	if rep.Considered != 3 || rep.Settled != 3 || rep.Given != 1 || rep.Error != "" {
		t.Fatalf("report = %+v", rep)
	}

	if got := l.holderOf("isbn13", "9780000000163"); got != rightClaimant {
		t.Errorf("the ISBN is held by %v, want the claimant whose book it names", got)
	}
	if v := l.verdict(wrongHolder, "isbn13", "9780000000163"); v != "another_book" {
		t.Errorf("the wrong holder's verdict = %q", v)
	}
	if n := l.text(`SELECT count(*)::text FROM hardcover_links WHERE edition_id = $1`, wrongHolder); n != "0" {
		t.Errorf("the wrong holder kept the link its lost ISBN found")
	}

	if got := l.holderOf("isbn13", "9780000000354"); got != rightHolder {
		t.Errorf("the holder's ISBN moved to %v", got)
	}
	if v := l.verdict(wrongClaimant, "isbn13", "9780000000354"); v != "another_book" {
		t.Errorf("the wrong claimant's verdict = %q", v)
	}
	if v := l.verdict(collectionISBN, "isbn13", "9780000000347"); v != "no_book_here" {
		t.Errorf("the collection ISBN's verdict = %q", v)
	}
	for name, ed := range map[string]pgtype.UUID{"right claimant": rightClaimant, "wrong claimant": wrongClaimant, "collection ISBN": collectionISBN} {
		if l.openIdentifierCard(ed) {
			t.Errorf("%s's card is still open", name)
		}
	}

	// A second run finds nothing left to ask.
	asked := src.asked
	if rep := svc.SettleIdentifierCollisions(context.Background()); rep.Considered != 0 || src.asked != asked {
		t.Errorf("second run = %+v, asked %d more", rep, src.asked-asked)
	}
}

// Falsifier: a card whose identifier is now free, or held by another copy of
// the same book, is taken back without asking Hardcover anything.
func TestACardWithNothingLeftToSettleIsWithdrawnWithoutAskingPostgres(t *testing.T) {
	l := newLib(t)
	freed, holder := l.collision("isbn13", "9780000000224", 427383, 0)
	l.Exec(`DELETE FROM edition_identifiers WHERE edition_id = $1`, holder)
	sameBook, other := l.collision("asin", "B0FAKE0008", 0, 0)
	l.Exec(`UPDATE edition_works SET work_id = (SELECT work_id FROM edition_works WHERE edition_id = $1)
	        WHERE edition_id = $2`, sameBook, other)

	src := &fakeHardcover{}
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Hardcover: src}
	rep := svc.SettleIdentifierCollisions(context.Background())
	if rep.Settled != 2 || src.asked != 0 {
		t.Fatalf("report = %+v, asked %d", rep, src.asked)
	}
	if l.openIdentifierCard(freed) || l.openIdentifierCard(sameBook) {
		t.Errorf("a card with nothing to settle stayed open")
	}
}
