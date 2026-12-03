package api

import (
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// Narrators as the shelf knows them, against a real database: a narrator is
// someone whose voice is on a recording the reader can open, a full cast
// counts, and a recording in a library the reader cannot see names nobody.

func TestTheNarratorsAreThoseOfTheRecordingsAReaderCanOpenPostgres(t *testing.T) {
	h := newHarness(t)
	h.exec(t, `TRUNCATE works, people, series CASCADE`)
	one := dbtest.On(t, h.pool).One
	audio := one(`INSERT INTO libraries (name, format) VALUES ('Audio', 'audiobook') RETURNING id`)
	hidden := one(`INSERT INTO libraries (name, format) VALUES ('Hidden', 'audiobook') RETURNING id`)
	reader, token := h.user(t, "listener", "read")
	h.grant(t, reader, audio, false)
	_, stranger := h.user(t, "stranger", "read")

	person := func(name string) pgtype.UUID {
		return one(`INSERT INTO people (name, sort_name) VALUES ($1, lower($1)) RETURNING id`, name)
	}
	reed, cast, unseen, author := person("Jamie Reed"), person("A Full Cast"), person("Unseen Voice"), person("An Author")
	barsoom := one(`INSERT INTO series (name, sort_name) VALUES ('Barsoom NP', 'barsoom np') RETURNING id`)
	recording := func(lib pgtype.UUID, title string, voice pgtype.UUID, role, pos string) pgtype.UUID {
		t.Helper()
		work := one(`INSERT INTO works (title, sort_title) VALUES ($1, lower($1)) RETURNING id`, title)
		h.exec(t, `INSERT INTO work_contributors (work_id, person_id, role, ordinal) VALUES ($1, $2, 'author', 0)`, work, author)
		edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, lib)
		h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, work)
		h.exec(t, `INSERT INTO edition_contributors (edition_id, person_id, role) VALUES ($1, $2, $3)`, edition, voice, role)
		if pos != "" {
			h.exec(t, `INSERT INTO work_series (work_id, series_id, position, position_sort)
			           VALUES ($1, $2, $3, $4::numeric)`, work, barsoom, pos, pos)
		}
		return edition
	}
	recording(audio, "The Monster Men", reed, "narrator", "")
	well := recording(audio, "The Gods of Mars", reed, "narrator", "2")
	recording(audio, "A Princess of Mars", reed, "narrator", "1")
	recording(audio, "The Mucker", cast, "full_cast", "")
	recording(hidden, "Secret Recording", unseen, "narrator", "")

	names := func(token, query string) []string {
		t.Helper()
		var page struct {
			Items []authorRow `json:"items"`
			Total *int        `json:"total"`
		}
		if code := h.getJSON(t, token, "/narrators"+query, &page); code != 200 {
			t.Fatalf("narrators%s: %d", query, code)
		}
		var out []string
		for _, n := range page.Items {
			out = append(out, n.Name)
		}
		return out
	}
	if got, want := names(token, ""), []string{"A Full Cast", "Jamie Reed"}; !slices.Equal(got, want) {
		t.Errorf("narrators = %q, want %q: the author is no narrator, and an unseen recording names nobody", got, want)
	}
	if got := names(token, "?q=reed"); !slices.Equal(got, []string{"Jamie Reed"}) {
		t.Errorf("narrators by name = %q", got)
	}
	if got := names(stranger, ""); len(got) != 0 {
		t.Errorf("a reader with no library sees narrators %q", got)
	}

	var head struct {
		Name  string `json:"name"`
		Books int    `json:"books"`
	}
	if code := h.getJSON(t, token, "/narrators/"+db.UUIDString(reed), &head); code != 200 || head.Books != 3 {
		t.Errorf("narrator = %d %+v, want 3 books", code, head)
	}
	var books struct {
		Items []authorBookRow `json:"items"`
	}
	if code := h.getJSON(t, token, "/narrators/"+db.UUIDString(reed)+"/books", &books); code != 200 {
		t.Fatalf("narrator books: %d", code)
	}
	var order []string
	for _, b := range books.Items {
		order = append(order, b.SeriesPosition+" "+b.Title)
	}
	if want := []string{"1 A Princess of Mars", "2 The Gods of Mars", " The Monster Men"}; !slices.Equal(order, want) {
		t.Errorf("books = %q, want %q: the series in order, then the standalones", order, want)
	}
	if books.Items[1].EditionID != db.UUIDString(well) {
		t.Errorf("book 2 opens %s, want the recording in this voice", books.Items[1].EditionID)
	}
	if code := h.getJSON(t, token, "/narrators/"+db.UUIDString(unseen)+"/books", &books); code != 200 || len(books.Items) != 0 {
		t.Errorf("a voice only in a hidden library lists %d books (code %d), want none", len(books.Items), code)
	}
	if code := h.getJSON(t, token, "/narrators/"+db.UUIDString(barsoom), nil); code != 404 {
		t.Errorf("an id naming no person got %d, want 404", code)
	}
}
