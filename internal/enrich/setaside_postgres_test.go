package enrich

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
)

// A reader's place in a forgotten book, kept and put back, against a
// real database. The copy is taken by the same query Forget runs, so what is
// put back is what a real press kept.

// copyOf catalogues a book by author in format, the way a scan would, and
// returns its edition.
func (l *lib) copyOf(title string, author pgtype.UUID, format string) pgtype.UUID {
	l.t.Helper()
	w := l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	ed := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, $2) RETURNING id`, l.id, format)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, w)
	l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, author)
	return ed
}

// readIn gives the reader everything a reader can have in a book.
func (l *lib) readIn(user, edition pgtype.UUID) {
	l.t.Helper()
	l.Exec(`INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct)
	        VALUES ($1, $2, 'cfi', '/6/14[chap05]!/4/2/1:0', 45)`, user, edition)
	l.Exec(`INSERT INTO bookmarks (user_id, edition_id, position_kind, position_value, label, excerpt, fraction)
	        VALUES ($1, $2, 'cfi', '/6/4', 'the map', 'A map of Scirland', 0.02)`, user, edition)
	l.Exec(`INSERT INTO highlights (user_id, edition_id, value, color, shared, section, fraction, excerpt, note)
	        VALUES ($1, $2, 'epubcfi(/6/8!/4,/2:0,/2:40)', 'green', true, 'Chapter Two', 0.1,
	                'the sand-fairy in the gravel pit', 'first sighting')`, user, edition)
	l.Exec(`INSERT INTO finished_records (user_id, edition_id, finished_at) VALUES ($1, $2, '2025-03-01')`, user, edition)
	l.Exec(`INSERT INTO reading_dnf (user_id, edition_id) VALUES ($1, $2)`, user, edition)
}

// forgetBook does what Forget does to the book: keep the reading, then delete the
// edition and its orphaned work.
func (l *lib) forgetBook(edition pgtype.UUID) {
	l.t.Helper()
	ctx := context.Background()
	q := dbq.New(l.pool)
	work := l.One(`SELECT work_id FROM edition_works WHERE edition_id = $1 AND ordinal = 0`, edition)
	if n, err := q.SetAsideReading(ctx, edition); err != nil || n != 1 {
		l.t.Fatalf("set aside: %d rows, %v", n, err)
	}
	l.Exec(`DELETE FROM editions WHERE id = $1`, edition)
	l.Exec(`DELETE FROM works WHERE id = $1`, work)
}

func (l *lib) restore() {
	l.t.Helper()
	(&Service{Pool: l.pool, Q: dbq.New(l.pool)}).restoreSetAsideReading(context.Background())
}

// The whole round trip: forgotten, added again, and everything back.
func TestAReadersPlaceComesBackWhenTheBookIsAddedAgainPostgres(t *testing.T) {
	l := newLib(t)
	user := l.reader("reader", "en")
	author := l.person("E. Nesbit")
	old := l.copyOf("Five Children and It", author, "ebook")
	l.readIn(user, old)

	l.forgetBook(old)
	if n := l.Count(`SELECT count(*) FROM reading_positions WHERE user_id = $1`, user); n != 0 {
		t.Fatalf("the fixture did not delete the book: %d positions left", n)
	}

	again := l.copyOf("Five Children and It", author, "ebook")
	// Marked again in the new copy before the old reading came back: one
	// bookmark per place, and the restore must not fail on it.
	l.Exec(`INSERT INTO bookmarks (user_id, edition_id, position_kind, position_value, label)
	        VALUES ($1, $2, 'cfi', '/6/4', 'marked again')`, user, again)
	l.restore()

	for table, want := range map[string]int{
		"reading_positions": 1, "bookmarks": 1, "highlights": 1, "finished_records": 1, "reading_dnf": 1,
	} {
		if n := l.Count(`SELECT count(*) FROM `+table+` WHERE user_id = $1 AND edition_id = $2`, user, again); n != want {
			t.Errorf("%s on the new copy: %d, want %d", table, n, want)
		}
	}
	if n := l.Count(`SELECT count(*) FROM reading_positions
	                  WHERE edition_id = $1 AND position_value = '/6/14[chap05]!/4/2/1:0' AND progress_pct = 45`, again); n != 1 {
		t.Error("the place came back changed")
	}
	if n := l.Count(`SELECT count(*) FROM highlights WHERE edition_id = $1 AND note = 'first sighting'
	                  AND color = 'green' AND shared AND section = 'Chapter Two' AND fraction = 0.1`, again); n != 1 {
		t.Error("the highlight did not come back whole: its note, colour, sharing and place")
	}
	if n := l.Count(`SELECT count(*) FROM reading_set_aside`); n != 0 {
		t.Errorf("%d set-aside rows left after they were put back", n)
	}

	// Once is once: a second run puts nothing back twice.
	l.restore()
	if n := l.Count(`SELECT count(*) FROM bookmarks WHERE edition_id = $1`, again); n != 1 {
		t.Errorf("bookmarks after a second run: %d, want 1", n)
	}
}

// Falsifiers: a pass that put the reading on any new book would pass
// the test above. Each of these is a book it must NOT go on, and the reading
// stays set aside for the right one.
func TestAReadersPlaceGoesOnlyOnTheSameBookPostgres(t *testing.T) {
	for _, c := range []struct {
		name  string
		again func(l *lib, author pgtype.UUID) pgtype.UUID
	}{
		{"another book by the author", func(l *lib, author pgtype.UUID) pgtype.UUID {
			return l.copyOf("The Phoenix and the Carpet", author, "ebook")
		}},
		{"the same title by someone else", func(l *lib, _ pgtype.UUID) pgtype.UUID {
			return l.copyOf("Five Children and It", l.person("Someone Else"), "ebook")
		}},
		{"the same book in the other format", func(l *lib, author pgtype.UUID) pgtype.UUID {
			return l.copyOf("Five Children and It", author, "audiobook")
		}},
		{"a library the reader may not open", func(l *lib, author pgtype.UUID) pgtype.UUID {
			other := l.One(`INSERT INTO libraries (name, format) VALUES ('Private', 'ebook') RETURNING id`)
			w := l.One(`INSERT INTO works (title, sort_title) VALUES ('Five Children and It', 'Five Children and It') RETURNING id`)
			ed := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, other)
			l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, w)
			l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, author)
			return ed
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLib(t)
			user := l.reader("reader", "en")
			author := l.person("E. Nesbit")
			old := l.copyOf("Five Children and It", author, "ebook")
			l.readIn(user, old)
			l.forgetBook(old)

			wrong := c.again(l, author)
			l.restore()

			if n := l.Count(`SELECT count(*) FROM reading_positions WHERE edition_id = $1`, wrong); n != 0 {
				t.Error("the reading went onto a book that is not the one forgotten")
			}
			if n := l.Count(`SELECT count(*) FROM reading_set_aside WHERE user_id = $1`, user); n != 1 {
				t.Errorf("set-aside rows: %d, want the reading still waiting", n)
			}
		})
	}
}

// A shared identifier finds the book when its title was written differently.
func TestAnIdentifierFindsTheBookUnderAnotherTitlePostgres(t *testing.T) {
	l := newLib(t)
	user := l.reader("reader", "en")
	author := l.person("E. Nesbit")
	old := l.copyOf("Five Children and It", author, "ebook")
	l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'isbn13', '9780000000194')`, old)
	l.readIn(user, old)
	l.forgetBook(old)

	again := l.copyOf("Five Children and It: A Psammead Story", l.person("Nesbit, E."), "ebook")
	l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'isbn13', '9780000000194')`, again)
	l.restore()

	if n := l.Count(`SELECT count(*) FROM reading_positions WHERE user_id = $1 AND edition_id = $2`, user, again); n != 1 {
		t.Error("the reading did not follow the ISBN onto the new copy")
	}
}
