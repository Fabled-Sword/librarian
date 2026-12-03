package enrich

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The series pass against a real database. What it must never do is all in
// SQL — override a series, overwrite a person's choice, race a scan — so a fake
// would only prove the loop acts on answers it was handed.

func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := dbtest.Pool(t, "TRUNCATE libraries, works, series, people, provider_records, record_aliases, users CASCADE")
	return pool
}

type lib struct {
	dbtest.Fixtures
	t    *testing.T
	pool *pgxpool.Pool
	id   pgtype.UUID
	// root is created on demand by the first fixture that needs media files.
	root pgtype.UUID
}

// work catalogues one ebook: a work by author, with an edition carrying isbn.
func (l *lib) work(title, author, isbn string) pgtype.UUID {
	l.t.Helper()
	w := l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	ed := l.One(`INSERT INTO editions (library_id, format) VALUES ($1, 'ebook') RETURNING id`, l.id)
	l.Exec(`INSERT INTO edition_works (edition_id, work_id) VALUES ($1, $2)`, ed, w)
	p := l.One(`INSERT INTO people (name, sort_name) VALUES ($1, $2) RETURNING id`, author, strings.ToLower(author)+title)
	l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, p)
	if isbn != "" {
		l.Exec(`INSERT INTO edition_identifiers (edition_id, scheme, value) VALUES ($1, 'isbn13', $2)`, ed, isbn)
	}
	return w
}

func newLib(t *testing.T) *lib {
	pool := testPool(t)
	l := &lib{Fixtures: dbtest.On(t, pool), t: t, pool: pool}
	l.id = l.One(`INSERT INTO libraries (name, format) VALUES ('Books', 'ebook') RETURNING id`)
	return l
}

// source answers from a table keyed by title, and records what it was given.
type source struct {
	answers map[string]providers.Series
	fail    error
	asked   []providers.Book
	during  func(providers.Book)
}

func (s *source) SeriesFor(_ context.Context, b providers.Book) (providers.Series, bool, error) {
	s.asked = append(s.asked, b)
	if s.during != nil {
		s.during(b)
	}
	if s.fail != nil {
		return providers.Series{}, false, s.fail
	}
	a, ok := s.answers[b.Title]
	return a, ok, nil
}

func (l *lib) service(src SeriesSource) *Service {
	return &Service{Pool: l.pool, Q: dbq.New(l.pool), Source: src}
}

// A book nothing placed is placed from the provider's answer, with where the
// answer came from recorded beside it — and the provider was asked with what
// the catalogue knows, the ISBN included.
func TestABookWithNoSeriesIsFilledPostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("Five Weeks in a Balloon", "Jules Verne", "9780000000255")
	src := &source{answers: map[string]providers.Series{
		"Five Weeks in a Balloon": {Name: "Voyages Extraordinaires", Position: "1", Provider: "hardcover"},
	}}

	rep := l.service(src).FillSeries(context.Background())

	if rep.Considered != 1 || rep.Filled != 1 {
		t.Fatalf("report = %+v, want 1 considered and 1 filled", rep)
	}
	// Settings shows "finished … ago" from this, so a stamp written to a copy
	// would read as finishing in year 1.
	if rep.Finished.IsZero() || rep.Finished.Before(rep.Started) {
		t.Errorf("finished = %v, started = %v; the report must carry when it finished", rep.Finished, rep.Started)
	}
	if len(src.asked) != 1 || len(src.asked[0].ISBNs) != 1 || src.asked[0].Authors[0] != "Jules Verne" {
		t.Errorf("the provider was asked with %+v", src.asked)
	}
	if n := l.Count(`SELECT count(*) FROM work_series JOIN series ON series.id = work_series.series_id
	                 WHERE work_series.work_id = $1 AND series.name = 'Voyages Extraordinaires' AND work_series.position = '1'`, w); n != 1 {
		t.Error("the work was not placed in the provider's series at its position")
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance WHERE entity_kind = 'work' AND entity_id = $1
	                 AND field_name = 'series' AND source_kind = 'provider' AND source_ref = 'hardcover' AND NOT locked`, w); n != 1 {
		t.Error("the provider's provenance was not recorded")
	}
	if n := l.Count(`SELECT count(*) FROM field_candidates WHERE entity_id = $1 AND field_name = 'series'
	                 AND value = 'Voyages Extraordinaires #1'`, w); n != 1 {
		t.Error("the provider's candidate was not recorded")
	}
}

// A PERSON IS NEVER ASKED ABOUT (a falsifier). "Place every work in
// whatever the provider says" passes the test above. A work whose series is
// locked is not asked about — including a person who took it out of every
// series, which leaves provenance and no work_series row — and neither is one
// the most trusted provider already answered.
func TestAPersonAndHardcoverAreNotAskedAgainPostgres(t *testing.T) {
	l := newLib(t)
	chosen := l.work("The Blue Castle", "L. M. Montgomery", "")
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('work', $1, 'series', 'human', true)`, chosen)
	locked := l.work("The Story Girl", "L. M. Montgomery", "")
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
	        VALUES ('work', $1, 'series', 'filetag', true)`, locked)
	answered := l.work("The Conscript", "Erckmann-Chatrian", "")
	s := l.One(`INSERT INTO series (name, sort_name) VALUES ('Romans Nationaux', 'romans nationaux') RETURNING id`)
	l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '1')`, answered, s)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	        VALUES ('work', $1, 'series', 'provider', 'hardcover')`, answered)

	src := &source{answers: map[string]providers.Series{
		"The Blue Castle": {Name: "Invented", Position: "1", Provider: "hardcover"},
		"The Story Girl":  {Name: "Invented", Position: "2", Provider: "hardcover"},
		"The Conscript":   {Name: "Something Else", Position: "9", Provider: "openlibrary"},
	}}
	rep := l.service(src).FillSeries(context.Background())

	if rep.Considered != 0 || len(src.asked) != 0 {
		t.Errorf("asked about works it must leave alone: %+v, %+v", rep, src.asked)
	}
	if n := l.Count(`SELECT count(*) FROM work_series`); n != 1 {
		t.Errorf("work_series rows = %d, want only Hardcover's", n)
	}
}

// THE RANKING REPLACES (a falsifier). A folder's series is a less trusted
// answer than Hardcover's, so it is replaced rather than kept beside it — and
// what it said is kept as a candidate, so the replacement can be seen and undone.
// "Fill only what is empty" fails this.
func TestHardcoverReplacesTheFoldersSeriesPostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("Tanar of Pellucidar", "Edgar Rice Burroughs", "")
	folder := l.One(`INSERT INTO series (name, sort_name) VALUES ('Pellucidar', 'pellucidar') RETURNING id`)
	l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '6')`, w, folder)

	src := &source{answers: map[string]providers.Series{
		"Tanar of Pellucidar": {Name: "The Pellucidar Novels", Position: "6", Provider: "hardcover"},
	}}
	rep := l.service(src).FillSeries(context.Background())

	if rep.Considered != 1 || rep.Replaced != 1 || rep.Filled != 0 {
		t.Fatalf("report = %+v, want 1 considered and 1 replaced", rep)
	}
	if n := l.Count(`SELECT count(*) FROM work_series JOIN series ON series.id = work_series.series_id
	                 WHERE work_series.work_id = $1`, w); n != 1 {
		t.Errorf("the work sits in %d series, want only Hardcover's", n)
	}
	if n := l.Count(`SELECT count(*) FROM work_series JOIN series ON series.id = work_series.series_id
	                 WHERE work_series.work_id = $1 AND series.name = 'The Pellucidar Novels'`, w); n != 1 {
		t.Error("the work is not in Hardcover's series")
	}
	if n := l.Count(`SELECT count(*) FROM field_candidates WHERE entity_id = $1 AND field_name = 'series'
	                 AND source_kind = 'filetag' AND value = 'Pellucidar #6'`, w); n != 1 {
		t.Error("what the folder said was not kept as a candidate")
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance WHERE entity_id = $1 AND field_name = 'series'
	                 AND source_ref = 'hardcover'`, w); n != 1 {
		t.Error("the replacement does not say it came from Hardcover")
	}
}

// A lesser provider's answer is replaced by Hardcover's, and a book already in
// exactly the series Hardcover names is only re-attributed, not rewritten.
func TestHardcoverOutranksOpenLibraryAndConfirmsWhatMatchesPostgres(t *testing.T) {
	l := newLib(t)
	lesser := l.work("Journey to the Center of the Earth", "Jules Verne", "")
	ol := l.One(`INSERT INTO series (name, sort_name) VALUES ('Voyages Extraordinaires', 'voyages extraordinaires') RETURNING id`)
	l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '2')`, lesser, ol)
	l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, source_ref)
	        VALUES ('work', $1, 'series', 'provider', 'openlibrary')`, lesser)
	same := l.work("Five Weeks in a Balloon", "Jules Verne", "")
	md := l.One(`INSERT INTO series (name, sort_name) VALUES ('Voyages Extraordinaires', 'voyagesextraordinaires') RETURNING id`)
	l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '1')`, same, md)

	src := &source{answers: map[string]providers.Series{
		"Journey to the Center of the Earth": {Name: "Voyages Extraordinaires", Position: "2", Provider: "hardcover"},
		"Five Weeks in a Balloon":            {Name: "Voyages Extraordinaires", Position: "1", Provider: "hardcover"},
	}}
	rep := l.service(src).FillSeries(context.Background())

	if rep.Replaced != 1 || rep.Confirmed != 1 {
		t.Fatalf("report = %+v, want 1 replaced and 1 confirmed", rep)
	}
	if n := l.Count(`SELECT count(*) FROM work_series WHERE series_id = $1`, ol); n != 0 {
		t.Error("OpenLibrary's series is still placed beside Hardcover's")
	}
	if n := l.Count(`SELECT count(*) FROM field_candidates WHERE entity_id = $1 AND field_name = 'series'
	                 AND source_kind = 'filetag'`, same); n != 0 {
		t.Error("a confirmed series recorded a replaced value it never replaced")
	}
	if n := l.Count(`SELECT count(*) FROM field_provenance WHERE entity_id = $1 AND source_ref = 'hardcover'`, same); n != 1 {
		t.Error("a confirmed series was not attributed to Hardcover")
	}
}

// A person set the series while the provider was answering. The transaction
// asks again, and the person's answer stands.
func TestAPersonWhoSetTheSeriesMeanwhileWinsPostgres(t *testing.T) {
	l := newLib(t)
	w := l.work("The Land That Time Forgot", "Edgar Rice Burroughs", "")
	src := &source{
		answers: map[string]providers.Series{"The Land That Time Forgot": {Name: "The Land That Time Forgot", Position: "1", Provider: "hardcover"}},
		during: func(providers.Book) {
			s := l.One(`INSERT INTO series (name, sort_name) VALUES ('Cytoverse', 'cytoverse') RETURNING id`)
			l.Exec(`INSERT INTO work_series (work_id, series_id, position) VALUES ($1, $2, '1')`, w, s)
			l.Exec(`INSERT INTO field_provenance (entity_kind, entity_id, field_name, source_kind, locked)
			        VALUES ('work', $1, 'series', 'human', true)`, w)
		},
	}
	rep := l.service(src).FillSeries(context.Background())

	if rep.Filled != 0 || rep.Replaced != 0 {
		t.Errorf("wrote over a series a person had just set: %+v", rep)
	}
	if n := l.Count(`SELECT count(*) FROM work_series WHERE work_id = $1`, w); n != 1 {
		t.Errorf("work_series rows = %d, want only the person's", n)
	}
}

// No network: a few books in a row finding every provider unreachable stops the
// run, and none of them is counted as "nobody knows".
func TestNoNetworkStopsTheRunEarlyPostgres(t *testing.T) {
	l := newLib(t)
	for i := 0; i < giveUpAfter+3; i++ {
		l.work(fmt.Sprintf("Book %d", i), "Somebody", "")
	}
	src := &source{fail: fmt.Errorf("%w: hardcover: dial tcp: no route", providers.ErrUnreachable)}
	rep := l.service(src).FillSeries(context.Background())

	if rep.Finished.IsZero() {
		t.Error("a run that stopped early did not say when")
	}
	if !rep.Stopped || len(src.asked) != giveUpAfter {
		t.Errorf("asked %d, report %+v; want a stop after %d", len(src.asked), rep, giveUpAfter)
	}
	if rep.Unanswered != 0 || rep.Unreachable != giveUpAfter {
		t.Errorf("unreachable books were miscounted: %+v", rep)
	}
}
