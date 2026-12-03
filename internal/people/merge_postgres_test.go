package people

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/grouping"
)

// A merge against a real schema, because every risk in it is a constraint:
// the primary keys on the two contributor tables, the global unique index on
// person_identifiers (scheme, value), and the ON DELETE CASCADE that removes
// the retired row's links. None of those exist in a fake.

func testPool(t *testing.T) (*pgxpool.Pool, *dbq.Queries) {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE people, works, libraries, users CASCADE")
	return pool, dbq.New(pool)
}

type shelf struct {
	dbtest.Fixtures
	t    *testing.T
	pool *pgxpool.Pool
	q    *dbq.Queries
}

func (s *shelf) person(name string) pgtype.UUID {
	s.t.Helper()
	row, err := s.q.UpsertPersonByName(context.Background(), dbq.UpsertPersonByNameParams{
		Name: name, SortName: grouping.NormalizePerson(name)})
	if err != nil {
		s.t.Fatalf("create %q: %v", name, err)
	}
	return row.ID
}

func (s *shelf) work(title string) pgtype.UUID {
	s.t.Helper()
	var id pgtype.UUID
	err := s.pool.QueryRow(context.Background(),
		`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title).Scan(&id)
	if err != nil {
		s.t.Fatalf("create work %q: %v", title, err)
	}
	return id
}

func (s *shelf) credit(work, person pgtype.UUID, ordinal int) {
	s.t.Helper()
	_, err := s.pool.Exec(context.Background(),
		`INSERT INTO work_contributors (work_id, person_id, role, ordinal)
		 VALUES ($1, $2, 'author', $3)`, work, person, ordinal)
	if err != nil {
		s.t.Fatalf("credit: %v", err)
	}
}

func (s *shelf) worksOf(person pgtype.UUID) []string {
	s.t.Helper()
	rows, err := s.pool.Query(context.Background(),
		`SELECT works.title FROM work_contributors
		 JOIN works ON works.id = work_contributors.work_id
		 WHERE work_contributors.person_id = $1 ORDER BY works.title`, person)
	if err != nil {
		s.t.Fatalf("read works: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var title string
		if err := rows.Scan(&title); err != nil {
			s.t.Fatalf("scan: %v", err)
		}
		out = append(out, title)
	}
	return out
}

func newShelf(t *testing.T) *shelf {
	pool, q := testPool(t)
	return &shelf{Fixtures: dbtest.On(t, pool), t: t, pool: pool, q: q}
}

// The real case, end to end.
func TestMergingTwoRowsOfOneAuthorPostgres(t *testing.T) {
	s := newShelf(t)
	ctx := context.Background()

	twain := s.person("Mark Twain")
	clemens := s.person("Samuel L. Clemens")
	s.credit(s.work("The Innocents Abroad"), clemens, 0)
	s.credit(s.work("Roughing It"), twain, 0)

	done, err := Merge(ctx, s.q, Plan{Retire: clemens, Keep: twain, Name: "Mark Twain"})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if done.Name != "Mark Twain" || len(done.Unrecorded) != 0 {
		t.Errorf("result = %+v, want the chosen name and nothing unrecorded", done)
	}

	// Every credit is on the survivor.
	got := s.worksOf(twain)
	if len(got) != 2 || got[0] != "Roughing It" || got[1] != "The Innocents Abroad" {
		t.Errorf("works of the survivor = %v, want both books", got)
	}
	// The retired row is gone.
	if _, err := s.q.GetPerson(ctx, clemens); err == nil {
		t.Error("the retired row still exists")
	}

	// THE ALIAS IS THE POINT. A provider record spelling the author the retired
	// way must find the survivor, not build the duplicate again.
	found, err := s.q.UpsertPersonByName(ctx, dbq.UpsertPersonByNameParams{
		Name:     "Samuel L. Clemens",
		SortName: grouping.NormalizePerson("Samuel L. Clemens"),
	})
	if err != nil {
		t.Fatalf("look up the retired spelling: %v", err)
	}
	if found.ID != twain {
		t.Errorf("the retired spelling created a new row (%v), so the merge undid itself",
			found.ID)
	}
}

// The survivor's sort_name is REPAIRED, not inherited. This shelf's Twain row
// carries `twainmarktomsawyer05` — a series and a volume number welded
// on by a sidecar before filenameShaped rejected that shape — and keeping it
// would leave the survivor findable by nothing.
func TestTheSurvivorsSortNameIsRebuiltFromItsNamePostgres(t *testing.T) {
	s := newShelf(t)
	ctx := context.Background()

	bad := s.person("Twain, Mark - Tom Sawyer 05")
	good := s.person("Samuel L. Clemens")

	if _, err := Merge(ctx, s.q, Plan{Retire: good, Keep: bad, Name: "Mark Twain"}); err != nil {
		t.Fatalf("merge: %v", err)
	}

	row, err := s.q.GetPerson(ctx, bad)
	if err != nil {
		t.Fatalf("read survivor: %v", err)
	}
	if row.Name != "Mark Twain" {
		t.Errorf("name = %q, want the name the merge was given", row.Name)
	}
	if want := grouping.NormalizePerson("Mark Twain"); row.SortName != want {
		t.Errorf("sort_name = %q, want %q — derived from the new name, not kept",
			row.SortName, want)
	}
	// And the survivor's OWN old spelling is an alias too, or a provider record
	// using it would create a third row.
	if found, err := s.q.UpsertPersonByName(ctx, dbq.UpsertPersonByNameParams{
		Name:     "Twain, Mark - Tom Sawyer 05",
		SortName: grouping.NormalizePerson("Twain, Mark - Tom Sawyer 05"),
	}); err != nil {
		t.Fatalf("look up the survivor's old spelling: %v", err)
	} else if found.ID != bad {
		t.Error("the survivor's own retired spelling created a new row")
	}
}

// A work crediting BOTH rows in the same role is the case a plain repoint
// cannot survive: (work_id, person_id, role) is the primary key, so the UPDATE
// would raise a unique violation and take the whole merge down.
func TestAWorkCreditingBothRowsDoesNotBreakTheMergePostgres(t *testing.T) {
	s := newShelf(t)
	ctx := context.Background()

	keep := s.person("Jacob Abbott")
	retire := s.person("J. Abbott")
	both := s.work("The Sunken World")
	s.credit(both, keep, 0)
	s.credit(both, retire, 1)

	if _, err := Merge(ctx, s.q, Plan{Retire: retire, Keep: keep}); err != nil {
		t.Fatalf("merge: %v", err)
	}
	if got := s.worksOf(keep); len(got) != 1 {
		t.Errorf("works = %v, want the one book exactly once", got)
	}
}

func TestAMergeRefusesTheCasesItCannotMeanPostgres(t *testing.T) {
	s := newShelf(t)
	ctx := context.Background()
	one := s.person("H. G. Wells")

	if _, err := Merge(ctx, s.q, Plan{Retire: one, Keep: one}); err != ErrSamePerson {
		t.Errorf("merging a row into itself = %v, want ErrSamePerson", err)
	}
	if _, err := Merge(ctx, s.q, Plan{Retire: one, Keep: pgtype.UUID{}}); err != ErrNoPerson {
		t.Errorf("merging into nothing = %v, want ErrNoPerson", err)
	}
	two := s.person("Edwin A. Abbott")
	if _, err := Merge(ctx, s.q, Plan{Retire: two, Keep: one, Name: "   "}); err != ErrUnnameable {
		t.Errorf("a nameless survivor = %v, want ErrUnnameable", err)
	}
}

// A SPELLING A THIRD PERSON ALREADY ANSWERS TO — the case the unique index on
// person_aliases.sort_name makes unavoidable, and the one place this package can
// half-fail.
//
// The merge lands and SAYS SO, rather than raising. Raising would roll back a
// merge a person asked for over a row they cannot see; staying quiet would
// be worse, because the alias is the half that stops the next provider import
// rebuilding the duplicate — so a lost alias looks exactly like a merge that
// worked and comes apart weeks later.
func TestAnAliasAnotherPersonHoldsIsReportedNotRaisedPostgres(t *testing.T) {
	s := newShelf(t)
	ctx := context.Background()

	keep := s.person("Mark Twain")
	retire := s.person("Samuel L. Clemens")
	s.credit(s.work("The Innocents Abroad"), retire, 0)

	// An unrelated person who is already found by the spelling about to retire.
	third := s.person("Someone Else")
	if _, err := s.q.AddPersonAlias(ctx, dbq.AddPersonAliasParams{
		PersonID: third,
		Name:     "Samuel L. Clemens",
		SortName: grouping.NormalizePerson("Samuel L. Clemens"),
	}); err != nil {
		t.Fatalf("claim the spelling: %v", err)
	}

	done, err := Merge(ctx, s.q, Plan{Retire: retire, Keep: keep, Name: "Mark Twain"})
	if err != nil {
		t.Fatalf("merge: %v — it should land and report, not raise", err)
	}
	if len(done.Unrecorded) != 1 || done.Unrecorded[0] != "Samuel L. Clemens" {
		t.Errorf("Unrecorded = %v, want the spelling that could not be kept", done.Unrecorded)
	}
	// The merge really happened, which is what makes the report a report.
	if got := s.worksOf(keep); len(got) != 1 {
		t.Errorf("works of the survivor = %v, want the retired row's book", got)
	}
	// And the third person still owns the spelling — a merge must never take an
	// alias off somebody else.
	held, err := s.q.ListPersonAliases(ctx, third)
	if err != nil {
		t.Fatalf("read the third person's aliases: %v", err)
	}
	if len(held) != 1 {
		t.Errorf("the third person holds %d aliases, want the one they started with", len(held))
	}
}

// sortKeyOf reads a person's stored key.
func (s *shelf) sortKeyOf(id pgtype.UUID) string {
	s.t.Helper()
	p, err := s.q.GetPerson(context.Background(), id)
	if err != nil {
		s.t.Fatalf("read person: %v", err)
	}
	return p.SortName
}

// Mark Twain under a key a bad sidecar welded a
// series onto, holding the books, beside a clean Mark Twain holding none.
// The repair puts the first back under its own key and folds the second in —
// the same name, so nobody has anything to decide.
func TestADriftedKeyIsRepairedAndItsTwinFoldedInPostgres(t *testing.T) {
	pool, q := testPool(t)
	s := &shelf{Fixtures: dbtest.On(t, pool), t: t, pool: pool, q: q}
	drifted := s.person("Mark Twain")
	s.Exec(`UPDATE people SET sort_name = 'twainmarktomsawyer05' WHERE id = $1`, drifted)
	twin := s.person("Mark Twain") // the key missed, so an import made a second row
	if twin == drifted {
		t.Fatal("the fixture did not make a second row")
	}
	book := s.work("Roughing It")
	s.credit(book, drifted, 0)

	changed, err := RepairSortKey(context.Background(), q, drifted)
	if err != nil || !changed {
		t.Fatalf("repair = %v, %v", changed, err)
	}
	if got := s.sortKeyOf(drifted); got != grouping.NormalizePerson("Mark Twain") {
		t.Errorf("key = %q, want the name's own", got)
	}
	if n := s.Count(`SELECT count(*)::int FROM people WHERE id = $1`, twin); n != 0 {
		t.Error("the empty twin is still there")
	}
	if n := s.Count(`SELECT count(*)::int FROM work_contributors WHERE person_id = $1`, drifted); n != 1 {
		t.Errorf("the book's credit: %d rows, want it kept", n)
	}
	// And the next import under the name finds this row.
	again := s.person("Mark Twain")
	if again != drifted {
		t.Error("an import under the name still founds another row")
	}
}

// Falsifies the one above: a repair that merged every row sharing
// a word, or touched rows whose key is right, would pass it.
func TestAKeyThatAgreesWithItsNameIsLeftAlonePostgres(t *testing.T) {
	pool, q := testPool(t)
	s := &shelf{Fixtures: dbtest.On(t, pool), t: t, pool: pool, q: q}
	iv := s.person("Samuel L. Clemens IV")
	iii := s.person("Samuel Langhorne Clemens")

	changed, err := RepairSortKey(context.Background(), q, iv)
	if err != nil || changed {
		t.Fatalf("repair = %v, %v; want nothing to do", changed, err)
	}
	if n := s.Count(`SELECT count(*)::int FROM people WHERE id IN ($1, $2)`, iv, iii); n != 2 {
		t.Error("two different people were folded together")
	}
}

// A person corrects how a name is written, and it holds: the name is locked
// against a provider's spelling, a changed key keeps the old one as an alias,
// and a name another author already has is refused.
func TestARenameIsLockedAndKeepsTheOldSpellingPostgres(t *testing.T) {
	pool, q := testPool(t)
	s := &shelf{Fixtures: dbtest.On(t, pool), t: t, pool: pool, q: q}
	ctx := context.Background()
	aaron := s.person("Guy De Maupassant")

	if _, err := Rename(ctx, q, aaron, "Guy de Maupassant", pgtype.UUID{}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	p, _ := q.GetPerson(ctx, aaron)
	if p.Name != "Guy de Maupassant" {
		t.Errorf("name = %q", p.Name)
	}
	renamed, err := q.RenamePersonIfAllowed(ctx, dbq.RenamePersonIfAllowedParams{
		PersonID: aaron, Name: "Guy De Maupassant", ProviderCode: "hardcover"})
	if err != nil || renamed != 0 {
		t.Errorf("a provider rewrote a name a person set (rows %d, err %v)", renamed, err)
	}

	// A new key keeps the old one findable.
	if _, err := Rename(ctx, q, aaron, "Guy de Maupassant-Smith", pgtype.UUID{}); err != nil {
		t.Fatalf("rename to a new key: %v", err)
	}
	if again := s.person("Guy de Maupassant"); again != aaron {
		t.Error("the old spelling founds a new row instead of finding this one")
	}

	// A name somebody else answers to is a merge, not a rename.
	s.person("Jules Verne")
	if _, err := Rename(ctx, q, aaron, "Jules Verne", pgtype.UUID{}); !errors.Is(err, ErrNameTaken) {
		t.Errorf("err = %v, want ErrNameTaken", err)
	}
}
