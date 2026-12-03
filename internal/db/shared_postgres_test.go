package db_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// Queries that answer the same question from two places have to give the same
// answer: a count with its list, and the lookup pass with the button that does
// its work for one book.

// A book in the review queue with no primary work has no card, so the count
// above the queue does not include it either.
func TestReviewCountsMatchTheirListsPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE libraries, works, users CASCADE")
	q := dbq.New(pool)
	f := dbtest.On(t, pool)
	one, exec := f.One, f.Exec

	user := one(`INSERT INTO users (username, display_name, password_hash, is_admin)
	             VALUES ('manager', 'manager', 'x', false) RETURNING id`)
	library := one(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	exec(`INSERT INTO library_access (user_id, library_id, can_manage) VALUES ($1, $2, true)`, user, library)
	edition := func(title string, withWork bool) pgtype.UUID {
		e := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, library)
		if withWork {
			w := one(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
			exec(`INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, e, w)
		}
		g := one(`INSERT INTO book_groupings (edition_id, status, decided_by)
		          VALUES ($1, 'needs_review', 'auto') RETURNING id`, e)
		return g
	}
	a := edition("Moby-Dick", true)
	b := edition("Typee", true)
	edition("", false)
	exec(`INSERT INTO grouping_reconciliations (left_id, right_id, proposed, confidence)
	      VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'same', 0.5)`, a, b)
	c := edition("Omoo", true)
	d := edition("", false)
	exec(`INSERT INTO grouping_reconciliations (left_id, right_id, proposed, confidence)
	      VALUES (LEAST($1::uuid, $2::uuid), GREATEST($1::uuid, $2::uuid), 'same', 0.5)`, c, d)

	groupings, err := q.ListGroupingsNeedingReview(ctx, dbq.ListGroupingsNeedingReviewParams{UserID: user, PageLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	counted, err := q.CountGroupingsNeedingReview(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if int(counted) != len(groupings) {
		t.Errorf("the grouping count says %d, its list shows %d", counted, len(groupings))
	}

	pairs, err := q.ListReconciliationsNeedingReview(ctx, dbq.ListReconciliationsNeedingReviewParams{UserID: user, PageLimit: 50})
	if err != nil {
		t.Fatal(err)
	}
	pairCount, err := q.CountReconciliationsNeedingReview(ctx, user)
	if err != nil {
		t.Fatal(err)
	}
	if int(pairCount) != len(pairs) {
		t.Errorf("the pair count says %d, its list shows %d", pairCount, len(pairs))
	}
}

// A book in two series is named by the series the shelf files it under, the
// first by sort name, in the book's own series list and in the series name a
// file's title is checked against.
func TestABookInTwoSeriesIsNamedByTheOneTheShelfListsFirstPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE works, series CASCADE")
	q := dbq.New(pool)
	f := dbtest.On(t, pool)
	one, exec := f.One, f.Exec

	work := one(`INSERT INTO works (title, sort_title) VALUES ('Omoo', 'omoo') RETURNING id`)
	for _, s := range [][2]string{{"Barsoom", "barsoom"}, {"The Alpha Saga", "alpha saga"}} {
		series := one(`INSERT INTO series (name, sort_name) VALUES ($1, $2) RETURNING id`, s[0], s[1])
		exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '1')`, work, series)
	}

	var named string
	if err := pool.QueryRow(ctx, `SELECT work_series_name($1)`, work).Scan(&named); err != nil {
		t.Fatal(err)
	}
	listed, err := q.ListSeriesForWork(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	if named != "The Alpha Saga" || len(listed) != 2 || listed[0].Series.Name != named {
		t.Errorf("named %q, listed first %+v; want The Alpha Saga in both", named, listed)
	}
}

// A book matched to two records of one provider: the lookup pass and the
// button on the book page apply the same one, every time.
func TestTheLookupPassAndTheButtonApplyTheSameRecordPostgres(t *testing.T) {
	ctx := context.Background()
	pool := dbtest.Pool(t, "TRUNCATE works, provider_records CASCADE")
	q := dbq.New(pool)
	f := dbtest.On(t, pool)
	one, exec := f.One, f.Exec

	work := one(`INSERT INTO works (title, sort_title) VALUES ('Moby-Dick', 'moby-dick') RETURNING id`)
	exec(`INSERT INTO catalogue_facts (work_id, provider_code) VALUES ($1, 'hardcover')`, work)
	// Written in the opposite order to the one the view sorts by, so an
	// unordered pick would tend to return the other.
	for _, id := range []string{"2002", "1001"} {
		exec(`INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', $2)`, work, id)
		exec(`INSERT INTO provider_records (provider_code, kind, external_id, payload)
		      VALUES ('hardcover', 'book', $1, jsonb_build_object('id', $1::text))`, id)
	}

	// The zero uuid, as the pass starts: it sorts before every real one.
	start := pgtype.UUID{Valid: true}
	listed, err := q.ListCatalogueUnapplied(ctx, dbq.ListCatalogueUnappliedParams{After: start, PageLimit: 10})
	if err != nil || len(listed) != 1 {
		t.Fatalf("the pass found %d records (%v), want the book once", len(listed), err)
	}
	single, err := q.GetCatalogueUnappliedForWork(ctx, work)
	if err != nil {
		t.Fatal(err)
	}
	if string(listed[0].Payload) != string(single.Payload) {
		t.Errorf("the pass applies %s and the button %s", listed[0].Payload, single.Payload)
	}
	if string(single.Payload) != `{"id": "1001"}` {
		t.Errorf("applied %s, want the record whose id sorts first", single.Payload)
	}
}
