package api

import (
	"net/http"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// The Library's Books tab: the shelf narrowed by where the reader stands with
// each book, and ordered five ways, against a real database.

// shelfTitles is the shelf's titles as the page lists them, unsorted.
func shelfTitles(p shelfPage) []string {
	out := make([]string, 0, len(p.Items))
	for _, b := range p.Items {
		out = append(out, b.Title)
	}
	return out
}

type filterShelf struct {
	h     *harness
	t     *testing.T
	lib   pgtype.UUID
	user  pgtype.UUID
	token string
}

func newFilterShelf(t *testing.T) *filterShelf {
	h := newHarness(t)
	one := dbtest.On(t, h.pool).One
	lib := one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	uid, token := h.user(t, "reader", "read")
	h.grant(t, uid, lib, false)
	return &filterShelf{h: h, t: t, lib: lib, user: uid, token: token}
}

// book puts one audiobook on the shelf, by `author`, released `released`
// (YYYY-MM-DD or ""), `hours` long, and returns its edition.
func (f *filterShelf) book(title, author, released string, hours int) pgtype.UUID {
	f.t.Helper()
	one := dbtest.On(f.t, f.h.pool).One
	work := one(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
	// clock_timestamp, not now(): each book is added after the one before,
	// even inside one transaction.
	edition := one(`INSERT INTO editions (library_id, format, release_date, runtime_seconds, created_at)
	                VALUES ($1, 'audiobook', NULLIF($2, '')::date, $3, clock_timestamp()) RETURNING id`,
		f.lib, released, hours*3600)
	f.h.exec(f.t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
	person := one(`INSERT INTO people (name, sort_name) VALUES ($1, $1) RETURNING id`, author)
	f.h.exec(f.t, `INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, work, person)
	return edition
}

func (f *filterShelf) list(query string) []string {
	f.t.Helper()
	rec, page := f.h.shelf(f.t, f.token, "library_id="+db.UUIDString(f.lib)+"&"+query)
	if rec.Code != http.StatusOK {
		f.t.Fatalf("%s: status = %d, body %s", query, rec.Code, rec.Body.String())
	}
	if page.Total == nil || *page.Total != int64(len(page.Items)) {
		f.t.Errorf("%s: total = %v beside %d cards", query, page.Total, len(page.Items))
	}
	return shelfTitles(page)
}

func TestTheBooksTabFiltersByWhereTheReaderStandsPostgres(t *testing.T) {
	f := newFilterShelf(t)
	f.book("Unopened", "A", "", 1)
	started := f.book("Started", "B", "", 1)
	done := f.book("Done", "C", "", 1)
	again := f.book("Again", "D", "", 1)
	quit := f.book("Quit", "E", "", 1)

	f.h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	             VALUES ($1, $2, 'seconds', '600', 25)`, f.user, started)
	f.h.exec(t, `INSERT INTO finished_records (user_id, edition_id, finished_at) VALUES ($1, $2, now())`, f.user, done)
	// Finished once, and now being read again: in progress, not finished.
	f.h.exec(t, `INSERT INTO finished_records (user_id, edition_id, finished_at)
	             VALUES ($1, $2, now() - interval '1 year')`, f.user, again)
	f.h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	             VALUES ($1, $2, 'seconds', '60', 5)`, f.user, again)
	// Given up part-way: the place left behind does not make it in progress.
	f.h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	             VALUES ($1, $2, 'seconds', '60', 40)`, f.user, quit)
	f.h.exec(t, `INSERT INTO reading_dnf (user_id, edition_id) VALUES ($1, $2)`, f.user, quit)

	for state, want := range map[string][]string{
		"":            {"Again", "Done", "Quit", "Started", "Unopened"},
		"unread":      {"Unopened"},
		"in_progress": {"Again", "Started"},
		"finished":    {"Done"},
		"gave_up":     {"Quit"},
	} {
		if got := f.list("state=" + state); !slices.Equal(got, want) {
			t.Errorf("state=%q = %v, want %v", state, got, want)
		}
	}

	rec, _ := f.h.shelf(t, f.token, "state=set_aside")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("state=set_aside answered %d, want 400: a mistyped filter is not the whole shelf", rec.Code)
	}
}

func TestTheBooksTabSortsFiveWaysPostgres(t *testing.T) {
	f := newFilterShelf(t)
	f.book("Bravo", "Zed", "2001-01-01", 5)
	f.book("Alpha", "Mid", "", 30)
	f.book("Charlie", "Abe", "2020-06-01", 12)
	// Added last, so newest.
	f.book("Delta", "Mid", "1990-01-01", 0)

	for sort, want := range map[string][]string{
		"":         {"Alpha", "Bravo", "Charlie", "Delta"},
		"title":    {"Alpha", "Bravo", "Charlie", "Delta"},
		"author":   {"Charlie", "Alpha", "Delta", "Bravo"},
		"added":    {"Delta", "Charlie", "Alpha", "Bravo"},
		"released": {"Charlie", "Bravo", "Delta", "Alpha"},
		"length":   {"Alpha", "Charlie", "Bravo", "Delta"},
	} {
		if got := f.list("sort=" + sort); !slices.Equal(got, want) {
			t.Errorf("sort=%q = %v, want %v", sort, got, want)
		}
	}

	rec, _ := f.h.shelf(t, f.token, "sort=pages")
	if rec.Code != http.StatusBadRequest {
		t.Errorf("sort=pages answered %d, want 400", rec.Code)
	}
}
