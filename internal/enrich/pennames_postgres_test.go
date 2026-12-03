package enrich

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/grouping"
	"github.com/Fabled-Sword/librarian/internal/people"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The pen-name pass against a real schema: three real
// Clemens rows, joined, taken apart, and not joined again.

// namedCatalogue is a catalogue source that can also say what Hardcover
// calls each author.
type namedCatalogue struct {
	catalogue
	names []providers.AuthorNames
	asked [][]string
}

func (c *namedCatalogue) AuthorNames(_ context.Context, ids []string) ([]providers.AuthorNames, error) {
	c.asked = append(c.asked, ids)
	return c.names, nil
}

func (l *lib) author(name, hardcoverID string) pgtype.UUID {
	l.t.Helper()
	p := l.One(`INSERT INTO people (name, sort_name) VALUES ($1, $2) RETURNING id`, name, grouping.NormalizePerson(name))
	if hardcoverID != "" {
		l.Exec(`INSERT INTO person_identifiers (person_id, scheme, value) VALUES ($1, 'hardcover', $2)`, p, hardcoverID)
	}
	return p
}

func (l *lib) wrote(person pgtype.UUID, titles ...string) {
	l.t.Helper()
	for _, title := range titles {
		w := l.One(`SELECT (SELECT id FROM works WHERE title = $1)`, title)
		if !w.Valid {
			w = l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
		}
		l.Exec(`INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, person)
	}
}

func (l *lib) titlesBy(person pgtype.UUID) string {
	l.t.Helper()
	return l.text(`SELECT string_agg(works.title, ', ' ORDER BY works.title)
	               FROM work_contributors JOIN works ON works.id = work_contributors.work_id
	               WHERE work_contributors.person_id = $1`, person)
}

func (l *lib) peopleNamed(name string) int {
	l.t.Helper()
	return l.Count(`SELECT count(*) FROM people WHERE sort_name = $1`, grouping.NormalizePerson(name))
}

func TestAPenNameJoinsItsAuthorAndCanBeTakenApartPostgres(t *testing.T) {
	l := newLib(t)
	ctx := context.Background()

	twain := l.author("Mark Twain", "260331")
	iii := l.author("Samuel Langhorne Clemens", "424005")
	iv := l.author("Samuel L. Clemens IV", "291955")
	l.wrote(twain, "The Gilded Age")
	// The Innocents Abroad credits both rows: the join drops III's credit rather than
	// moving it, and taking it apart has to write it back.
	l.wrote(iii, "The Innocents Abroad", "Life on the Mississippi")
	l.wrote(twain, "The Innocents Abroad")
	l.wrote(iv, "Pudd'nhead Wilson")

	src := &namedCatalogue{names: []providers.AuthorNames{
		{ID: "260331", Name: "Mark Twain", Books: 69,
			Alternates: []string{"Samuel L. Clemens", "Samuel Langhorne Clemens", "Mark Twain"}},
		{ID: "424005", Name: "Samuel Langhorne Clemens", Books: 28},
		{ID: "291955", Name: "Samuel L. Clemens IV", Books: 13},
	}}
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Catalogue: src}

	rep := svc.joinPenNames(ctx)
	if rep.Joined != 1 {
		t.Fatalf("report = %+v, want one join", rep)
	}
	if l.peopleNamed("Samuel Langhorne Clemens") != 0 {
		t.Error("Clemens III is still an author of his own")
	}
	if got := l.titlesBy(twain); got != "Life on the Mississippi, The Gilded Age, The Innocents Abroad" {
		t.Errorf("Twain wrote %q", got)
	}
	if l.peopleNamed("Samuel L. Clemens IV") != 1 || l.titlesBy(iv) != "Pudd'nhead Wilson" {
		t.Error("Clemens IV, whose name no record lists, was touched")
	}
	if n := l.Count(`SELECT count(*) FROM person_identifiers WHERE person_id = $1`, twain); n != 2 {
		t.Errorf("Twain holds %d Hardcover records, want both his own and III's", n)
	}

	folds, err := dbq.New(l.pool).ListPersonFolds(ctx, twain)
	if err != nil || len(folds) != 1 || folds[0].RetiredName != "Samuel Langhorne Clemens" ||
		folds[0].ClaimedName != "Mark Twain" {
		t.Fatalf("recorded joins = %+v, %v", folds, err)
	}

	restored, err := people.Unfold(ctx, dbq.New(l.pool), twain, folds[0].ID)
	if err != nil {
		t.Fatalf("take apart: %v", err)
	}
	if got := l.titlesBy(restored); got != "Life on the Mississippi, The Innocents Abroad" {
		t.Errorf("the restored author wrote %q, want both his books back", got)
	}
	if got := l.titlesBy(twain); got != "The Gilded Age, The Innocents Abroad" {
		t.Errorf("Twain wrote %q after the undo, want his own two", got)
	}
	if got := l.text(`SELECT string_agg(value, ',') FROM person_identifiers WHERE person_id = $1`, restored); got != "424005" {
		t.Errorf("the restored author holds records %q, want 424005", got)
	}
	if n := l.Count(`SELECT count(*) FROM person_aliases WHERE person_id = $1`, twain); n != 0 {
		t.Errorf("Twain still answers to %d taken-back names", n)
	}

	// The next run leaves them apart.
	if rep := svc.joinPenNames(ctx); rep.Joined != 0 || rep.Refused != 1 {
		t.Errorf("second run = %+v, want the undone join refused", rep)
	}
	if l.peopleNamed("Samuel Langhorne Clemens") != 1 {
		t.Error("the run joined a name a person took apart")
	}
	if _, err := people.Unfold(ctx, dbq.New(l.pool), twain, folds[0].ID); err == nil {
		t.Error("a join was taken apart twice")
	}
}
