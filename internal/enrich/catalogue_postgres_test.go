package enrich

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db/dbq"
	"github.com/Fabled-Sword/librarian/internal/providers"
)

// The bibliography pass against a real database. Its falsifiers live here:
// re-running stores nothing twice, and a name alone imports nobody's books.

type catalogue struct {
	authors map[string]providers.Author // by our name
	books   map[string][]providers.CatalogueBook
	asked   int
	// portraits are the bytes this source hands back per author id, and
	// portraitErr the failure it reports instead.
	portraits   map[string][]byte
	portraitErr error
}

func (c *catalogue) FindAuthor(_ context.Context, q providers.AuthorQuery) (providers.Author, bool, error) {
	c.asked++
	a, ok := c.authors[q.Name]
	return a, ok, nil
}

func (c *catalogue) AuthorBooks(_ context.Context, a providers.Author) ([]providers.CatalogueBook, error) {
	return c.books[a.ID], nil
}

func (c *catalogue) AuthorPortrait(_ context.Context, a providers.Author) ([]byte, error) {
	if c.portraitErr != nil {
		return nil, c.portraitErr
	}
	return c.portraits[a.ID], nil
}

// record gives a test book the payload Hardcover would have sent for it, in
// Hardcover's own shape, because adoption reads stored records back
// (providers.CatalogueBookFromRecord) rather than trusting the struct.
func record(b providers.CatalogueBook) providers.CatalogueBook {
	b.Provider = "hardcover"
	num := func(s string) any {
		n, err := strconv.Atoi(s)
		if err != nil {
			return nil
		}
		return n
	}
	hb := map[string]any{"id": num(b.ID), "title": b.Title, "subtitle": b.Subtitle, "description": b.Description,
		"users_count": b.Readers, "compilation": b.Compilation, "canonical_id": num(b.CanonicalID)}
	if !b.Released.IsZero() {
		hb["release_date"] = b.Released.Format("2006-01-02")
	}
	if b.CoverURL != "" {
		hb["image"] = map[string]any{"url": b.CoverURL}
	}
	var series, contributions, editions []any
	for _, sr := range b.Series {
		pos, _ := strconv.ParseFloat(sr.Position, 64)
		series = append(series, map[string]any{"position": pos, "series": map[string]any{"name": sr.Name}})
	}
	for _, a := range b.Authors {
		contributions = append(contributions, map[string]any{"contribution": nil, "author": map[string]any{"id": num(a.ID), "name": a.Name}})
	}
	field := map[string]string{"isbn13": "isbn_13", "isbn10": "isbn_10", "asin": "asin"}
	for _, id := range b.Identifiers {
		editions = append(editions, map[string]any{field[id.Scheme]: id.Value, "reading_format_id": 1})
	}
	for _, lang := range b.Languages {
		editions = append(editions, map[string]any{"reading_format_id": 1, "language": map[string]any{"code2": lang}})
	}
	// The provider's own statement about formats, which is what the
	// pass now reads — the per-edition reading_format_id is only its
	// fallback.
	if b.HasEbook {
		hb["default_ebook_edition_id"] = 1
	}
	if b.HasAudio {
		hb["default_audio_edition_id"] = 2
	}
	hb["book_series"], hb["contributions"], hb["editions"] = series, contributions, editions
	b.Record, _ = json.Marshal(hb)
	return b
}

func wells() *catalogue {
	author := providers.Author{Provider: "hardcover", ID: "168073", Name: "Jules Verne", ByIdentifier: true,
		Record: json.RawMessage(`{"id":168073,"name":"Jules Verne"}`)}
	credit := []providers.Credit{{ID: "168073", Name: "Jules Verne"}}
	voyagesExtraordinaires := func(pos string) []providers.Series {
		return []providers.Series{{Name: "Voyages Extraordinaires", Position: pos, Provider: "hardcover"}}
	}
	dup := record(providers.CatalogueBook{ID: "3", CanonicalID: "2", Title: "Journey to the Center of the Earth",
		Identifiers: []providers.Identifier{{Scheme: "isbn13", Value: "9780000000286"}}})
	return &catalogue{
		authors: map[string]providers.Author{"Jules Verne": author},
		books: map[string][]providers.CatalogueBook{"168073": {
			record(providers.CatalogueBook{ID: "1", Title: "Five Weeks in a Balloon", Readers: 90000, AuthorCredit: true, Authors: credit,
				Series: voyagesExtraordinaires("1"), HasEbook: true, Languages: []string{"en"},
				Identifiers: []providers.Identifier{{Scheme: "isbn13", Value: "9780000000248"}}}),
			record(providers.CatalogueBook{ID: "2", Title: "Journey to the Center of the Earth", Readers: 4100, AuthorCredit: true,
				Authors: append(credit, providers.Credit{ID: "900", Name: "Imaginary Coauthor"}), Series: voyagesExtraordinaires("2"),
				Description: "<p>A <b>voyages extraordinaires</b>.</p>", Languages: []string{"en"}}),
			dup,
			record(providers.CatalogueBook{ID: "4", Title: "Voyages Extraordinaires, Vol. 1", Readers: 800, Compilation: true,
				AuthorCredit: true, Authors: credit, Split: true}),
		}},
	}
}

func (l *lib) runCatalogue(src *catalogue) CatalogueReport {
	l.t.Helper()
	svc := &Service{Pool: l.pool, Q: dbq.New(l.pool), Catalogue: src}
	return svc.FillCatalogue(context.Background())
}

func TestTheBibliographyIsStoredOnceHoweverOftenItRunsPostgres(t *testing.T) {
	l := newLib(t)
	ctx := context.Background()
	owned := l.work("Five Weeks in a Balloon", "Jules Verne", "9780000000248")

	rep := l.runCatalogue(wells())
	if rep.Error != "" || rep.Matched != 1 || rep.Linked != 1 || rep.Books != 3 {
		t.Fatalf("first run: %+v", rep)
	}

	// The owned book is LINKED, and its details are untouched until adoption
	// writes them.
	if n := l.Count(`SELECT count(*) FROM work_identifiers WHERE work_id = $1 AND scheme = 'hardcover' AND value = '1'`, owned); n != 1 {
		t.Error("the owned book was not tied to its Hardcover record")
	}
	if n := l.Count(`SELECT count(*) FROM work_series WHERE work_id = $1`, owned); n != 0 {
		t.Error("the pass wrote a series onto a book on the shelf; that is the adopt step's")
	}
	if n := l.Count(`SELECT count(*) FROM catalogue_facts WHERE work_id = $1 AND applied_at IS NULL`, owned); n != 1 {
		t.Error("the shelf book's record is not left for adoption to apply")
	}
	// The rest are records to match against, and nothing more: no book exists
	// for a record nobody holds the files of.
	if n := l.Count(`SELECT count(*) FROM works`); n != 1 {
		t.Errorf("%d works, want only the book on the shelf", n)
	}
	var stored []string
	if err := l.pool.QueryRow(ctx, `SELECT array_agg(external_id ORDER BY external_id) FROM bibliography_books`).Scan(&stored); err != nil ||
		len(stored) != 3 || stored[0] != "1" || stored[1] != "2" || stored[2] != "4" {
		t.Errorf("bibliography = %v, %v; want the three canonical books", stored, err)
	}
	// A duplicate record is not a book of its own; its ISBN finds the
	// canonical one.
	if n := l.Count(`SELECT count(*) FROM bibliography_books WHERE external_id = '2' AND '9780000000286' = ANY(identifiers)`); n != 1 {
		t.Error("the duplicate's ISBN does not find its canonical book")
	}
	// The series lookup asks only about books on the shelf.
	wanting, err := dbq.New(l.pool).ListWorksWantingSeries(ctx, pgtype.UUID{})
	if err != nil || len(wanting) != 1 || wanting[0].WorkID != owned {
		t.Errorf("series worklist = %d works, %v; want only the owned book", len(wanting), err)
	}

	counts := func() [5]int {
		return [5]int{
			l.Count(`SELECT count(*) FROM works`),
			l.Count(`SELECT count(*) FROM bibliography_books`),
			l.Count(`SELECT count(*) FROM people`),
			l.Count(`SELECT count(*) FROM provider_records`),
			l.Count(`SELECT count(*) FROM work_identifiers`),
		}
	}
	before := counts()

	// FALSIFIER: run it again, due again, and nothing is stored twice.
	l.Exec(`UPDATE people SET bibliography_checked_at = NULL`)
	again := l.runCatalogue(wells())
	if again.Error != "" || again.Linked != 0 || again.Books != 3 {
		t.Errorf("second run: %+v", again)
	}
	if after := counts(); after != before {
		t.Errorf("works, bibliography, people, records, identifiers went %v -> %v", before, after)
	}

	// And an author settled within the cache lifetime has their BIBLIOGRAPHY
	// left alone. Not "is not due at all": an author is also due for a missing
	// portrait, and this harness sets no Portraits store, so Wells is due again
	// for one. Books and Linked staying zero is exactly "the bibliography was
	// not re-read", because a portrait-only author never calls AuthorBooks.
	if r := l.runCatalogue(wells()); r.Books != 0 || r.Linked != 0 {
		t.Errorf("a settled author's bibliography was re-read: %+v", r)
	}
}

// FALSIFIER: the shelf credits a narrator as the author, and a search for the
// narrator finds a real author by that name. Without one of our books in that
// bibliography, nothing of theirs is stored.
func TestANameAloneImportsNobodysBooksPostgres(t *testing.T) {
	l := newLib(t)
	l.work("The Sea-Wolf", "Morgan Blake", "9780000000187")

	src := &catalogue{
		authors: map[string]providers.Author{"Morgan Blake": {Provider: "hardcover", ID: "148210", Name: "Morgan Blake"}},
		books: map[string][]providers.CatalogueBook{"148210": {
			record(providers.CatalogueBook{ID: "80", Title: "The Diary of a Nobody", Readers: 900, AuthorCredit: true}),
		}},
	}
	rep := l.runCatalogue(src)
	if rep.Unmatched != 1 || rep.Matched != 0 || rep.Books != 0 {
		t.Errorf("report %+v, want the name unmatched", rep)
	}
	if n := l.Count(`SELECT count(*) FROM bibliography_books`); n != 0 {
		t.Errorf("a stranger's books were stored: %d", n)
	}
	if n := l.Count(`SELECT count(*) FROM person_identifiers WHERE value = '148210'`); n != 0 {
		t.Error("the narrator was tied to the namesake's record")
	}
}

func (l *lib) reader(name string, languages ...string) pgtype.UUID {
	l.t.Helper()
	u := l.One(`INSERT INTO users (username, display_name, password_hash, languages) VALUES ($1, $1, 'x', $2) RETURNING id`, name, languages)
	l.Exec(`INSERT INTO library_access (user_id, library_id) VALUES ($1, $2)`, u, l.id)
	return u
}

// catalogueWork is a book nobody owns, CREDITED TO AN AUTHOR, and that is
// load-bearing: a broad want reaches books through the person, so a work
// with no contributor row is unreachable by an author bookmark.
func (l *lib) catalogueWork(author pgtype.UUID, title string, readers int, languages []string, mods ...string) pgtype.UUID {
	l.t.Helper()
	if languages == nil {
		languages = []string{} // unknown, and the column is NOT NULL
	}
	w := l.One(`INSERT INTO works (title, sort_title) VALUES ($1, $1) RETURNING id`, title)
	l.Exec(`INSERT INTO work_contributors (work_id, person_id, role, ordinal) VALUES ($1, $2, 'author', 0)`, w, author)
	l.Exec(`INSERT INTO catalogue_facts (work_id, provider_code, readers, author_credit, languages) VALUES ($1, 'hardcover', $2, true, $3)`,
		w, readers, languages)
	for _, m := range mods {
		l.Exec(`UPDATE catalogue_facts SET `+m+` WHERE work_id = $1`, w)
	}
	return w
}
