package enrich

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// Which books hold no provider record, and WHY.
//
// The gap: adoption reported "19 unmatched" and nothing anywhere named the 19.
// A read-only sweep of /api/books could not find them either — a work inside a
// collection edition is not listed there at all, and that is one of the reasons
// a book lands here, so the books missing from the list were exactly the
// unfindable ones.
//
// The reasons are not one thing. Each case below is one of them, and the
// classification is pure SQL, so these run against a real database.

// unmatched reads the list the Providers card shows, from the start.
func (l *lib) unmatched() []dbq.ListUnmatchedShelfBooksRow {
	l.t.Helper()
	rows, err := dbq.New(l.pool).ListUnmatchedShelfBooks(context.Background(),
		dbq.ListUnmatchedShelfBooksParams{
			ProviderCode: "hardcover",
			AfterTitle:   "",
			AfterID:      pgtype.UUID{Valid: true}, // the zero uuid sorts first
			PageLimit:    100,
		})
	if err != nil {
		l.t.Fatalf("list unmatched: %v", err)
	}
	return rows
}

func (l *lib) reasonFor(title string) string {
	l.t.Helper()
	for _, r := range l.unmatched() {
		if r.Title == title {
			return r.Reason
		}
	}
	return "(not listed)"
}

// THE FIVE REASONS, each a real shape. One test rather than
// five, because the CASE is ordered and what matters is that each book picks
// the reason that is TRUE OF IT while the others are also present — a per-case
// test would pass against a CASE whose arms were in the wrong order.
func TestEveryUnmatchedBookSaysWhyPostgres(t *testing.T) {
	l := newLib(t)
	narrator := l.person("Morgan Blake")
	burroughs := l.person("Edgar Rice Burroughs")

	// author_unknown: the "author" is really the narrator, so no bibliography
	// was ever stored for them.
	l.shelfBook("The Sea-Wolf", narrator, 0)

	// no_title_match: Burroughs IS known and his books ARE stored, so the
	// title is the thing that disagrees.
	l.shelfBook("A Princess of Mars", burroughs, 0)
	l.stored(providers.CatalogueBook{ID: "701", Title: "Barsoom: A Princess of Mars", Readers: 9000}, burroughs)

	// fragment: an edition holding one part of a split book is refused a
	// record describing the whole.
	l.shelfBook("The Return of Tarzan", burroughs, 2)

	// no_author: nothing is credited, so there is no bibliography to search.
	orphan := l.One(`INSERT INTO works (title, sort_title) VALUES ('Here We Stand', 'here we stand') RETURNING id`)
	orphanEd := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.id)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, orphanEd, orphan)

	// collection: a later work inside a collection edition, where
	// RepointEditionWork (ordinal 0 only) cannot move it.
	inside := l.One(`INSERT INTO works (title, sort_title) VALUES ('The Gods of Mars', 'gods of mars') RETURNING id`)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 1)`, orphanEd, inside)
	l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, inside, burroughs)

	want := map[string]string{
		"The Sea-Wolf":         "author_unknown",
		"A Princess of Mars":   "no_title_match",
		"The Return of Tarzan": "fragment",
		"Here We Stand":        "no_author",
		"The Gods of Mars":     "collection",
	}
	for title, reason := range want {
		if got := l.reasonFor(title); got != reason {
			t.Errorf("%q is listed as %q, want %q", title, got, reason)
		}
	}

	// AND A RECORD IS NOT IN THE LIST. A book that exists at the provider and
	// not on the shelf is not a shelf book, matched or otherwise.
	if got := l.reasonFor("Barsoom: A Princess of Mars"); got != "(not listed)" {
		t.Errorf("a stored record appears in the shelf's unmatched list as %q", got)
	}
}

// A book that HOLDS a record is not in the list. The falsifier for the whole
// query: a list that named every book would also name the 19, and would be
// useless in exactly the same way the count was.
func TestAMatchedBookIsNotListedAsUnmatchedPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("H. G. Wells")
	work := l.shelfBook("The Time Machine", author, 0)

	if got := l.reasonFor("The Time Machine"); got == "(not listed)" {
		t.Fatalf("the fixture is wrong — an unlinked book should be listed")
	}
	l.Exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '901')`, work)

	if got := l.reasonFor("The Time Machine"); got != "(not listed)" {
		t.Errorf("a matched book is still listed as %q", got)
	}
	if n := l.Count(`SELECT count(*)::int FROM works`); n == 0 {
		t.Fatal("no works at all — the fixture did not build")
	}
}

// The count and the list describe the same population. They are separate
// statements, and a page that says "4" above three rows is a page nobody can
// trust against the number the lookup reported.
func TestTheUnmatchedCountMatchesTheListPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Edgar Rice Burroughs")
	for _, title := range []string{"The Monster Men", "The Outlaw of Torn", "The Land That Time Forgot"} {
		l.shelfBook(title, author, 0)
	}

	n, err := dbq.New(l.pool).CountUnmatchedShelfBooks(context.Background(), "hardcover")
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	if rows := l.unmatched(); int(n) != len(rows) {
		t.Errorf("count says %d, the list holds %d", n, len(rows))
	}
}

// The keyset pages forward and repeats nothing, INCLUDING across two books
// that share a title — which is the case an ordering on title alone loops on
// forever, and the shelf has several (two `Five Weeks in a Balloon`, two `The Monster Men`).
func TestTheUnmatchedListPagesWithoutRepeatingPostgres(t *testing.T) {
	l := newLib(t)
	author := l.person("Jules Verne")
	for i := 0; i < 5; i++ {
		l.shelfBook("Five Weeks in a Balloon", author, 0)
	}

	q := dbq.New(l.pool)
	seen := map[string]bool{}
	afterTitle, afterID := "", pgtype.UUID{Valid: true}
	for page := 0; page < 6; page++ {
		rows, err := q.ListUnmatchedShelfBooks(context.Background(), dbq.ListUnmatchedShelfBooksParams{
			ProviderCode: "hardcover", AfterTitle: afterTitle, AfterID: afterID, PageLimit: 2,
		})
		if err != nil {
			t.Fatalf("page %d: %v", page, err)
		}
		if len(rows) == 0 {
			break
		}
		for _, r := range rows {
			key := string(r.WorkID.Bytes[:])
			if seen[key] {
				t.Fatalf("page %d returned a book already seen — the cursor is not advancing", page)
			}
			seen[key] = true
		}
		last := rows[len(rows)-1]
		afterTitle, afterID = last.SortTitle, last.WorkID
	}
	if len(seen) != 5 {
		t.Errorf("paged through %d books, want all 5", len(seen))
	}
}
