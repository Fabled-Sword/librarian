package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// Authors as the shelf knows them, against a real database. The fixture holds
// the cases the queries could get wrong:
//
//   - books on the shelf, in a Barsoom block whose position '10' sorts after
//     '2' only because of the numeric projection beside the text;
//   - a book by the same author with no edition, which is not on the shelf
//     and must not be listed;
//   - an author credited only on such a book, who is no author of the shelf;
//   - a reader with no grant, who sees no author at all.

type authorRow struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Portrait string `json:"portrait"`
}

type authorBookRow struct {
	ID             string   `json:"id"`
	Title          string   `json:"title"`
	Series         string   `json:"series"`
	SeriesPosition string   `json:"series_position"`
	State          string   `json:"state"`
	Formats        []string `json:"formats"`
	EditionID      string   `json:"edition_id"`
	HasAudio       bool     `json:"has_audio"`
	HasCover       bool     `json:"has_cover"`
}

// shelfAuthors holds the fixture's ids so a test can name a book without a
// query.
type shelfAuthors struct {
	Library            pgtype.UUID
	Burroughs, Unknown pgtype.UUID
	Works              map[string]pgtype.UUID
}

func (h *harness) authorShelf(t *testing.T) shelfAuthors {
	t.Helper()
	c := shelfAuthors{Works: map[string]pgtype.UUID{}}
	one := dbtest.On(t, h.pool).One

	// newHarness truncates users and libraries, which does not reach works,
	// people or series: a previous test's Burroughs would be a second row in
	// this one's list. CASCADE reaches their credits, series places and
	// editions.
	h.exec(t, `TRUNCATE works, people, series CASCADE`)

	c.Library = one(`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	c.Burroughs = one(`INSERT INTO people (name, sort_name) VALUES ('Edgar Rice Burroughs', 'burroughs, edgar rice') RETURNING id`)
	c.Unknown = one(`INSERT INTO people (name, sort_name) VALUES ('An Unheld Author', 'author, an unheld') RETURNING id`)
	barsoom := one(`INSERT INTO series (name, sort_name) VALUES ('Barsoom', 'barsoom') RETURNING id`)

	work := func(author pgtype.UUID, title, released string, onShelf bool) pgtype.UUID {
		t.Helper()
		id := one(`INSERT INTO works (title, sort_title, original_publication_date)
		           VALUES ($1, lower($1), NULLIF($2, '')::date) RETURNING id`, title, released)
		h.exec(t, `INSERT INTO work_contributors (work_id, person_id, role, ordinal) VALUES ($1, $2, 'author', 0)`,
			id, author)
		if onShelf {
			edition := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, c.Library)
			h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, edition, id)
		}
		c.Works[title] = id
		return id
	}

	work(c.Burroughs, "The Monster Men", "2005-04-21", true)
	for _, v := range []struct{ title, pos string }{
		{"A Princess of Mars", "1"}, {"The Gods of Mars", "2"}, {"The Warlord of Mars", "10"},
	} {
		id := work(c.Burroughs, v.title, "", true)
		// The position passed twice rather than as one $3 cast both ways:
		// Postgres refuses to deduce one type for a parameter used as text in
		// one column and numeric in the next.
		h.exec(t, `INSERT INTO work_series (work_id, series_id, position, position_sort)
		           VALUES ($1, $2, $3, $4::numeric)`, id, barsoom, v.pos, v.pos)
	}
	work(c.Burroughs, "The Outlaw of Torn", "2009-06-09", false)
	work(c.Unknown, "A Book Nobody Holds", "2020-01-01", false)
	return c
}

func (h *harness) getJSON(t *testing.T, token, path string, into any) int {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK && into != nil {
		if err := json.Unmarshal(rec.Body.Bytes(), into); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	return rec.Code
}

func TestTheAuthorsAreThoseOfTheShelfPostgres(t *testing.T) {
	h := newHarness(t)
	c := h.authorShelf(t)
	reader, token := h.user(t, "reader", "read")
	h.grant(t, reader, c.Library, false)
	_, strangerToken := h.user(t, "stranger", "read")

	names := func(token, path string) []string {
		t.Helper()
		var page struct{ Items []authorRow }
		if code := h.getJSON(t, token, path, &page); code != http.StatusOK {
			t.Fatalf("%s = %d", path, code)
		}
		out := []string{}
		for _, a := range page.Items {
			out = append(out, a.Name)
		}
		return out
	}
	if got := names(token, "/authors"); !slices.Equal(got, []string{"Edgar Rice Burroughs"}) {
		t.Errorf("the reader's authors = %v, want only the one with a book on their shelf", got)
	}
	if got := names(token, "/authors?q=burr"); !slices.Equal(got, []string{"Edgar Rice Burroughs"}) {
		t.Errorf("by name = %v", got)
	}
	if got := names(token, "/authors?q=unheld"); len(got) != 0 {
		t.Errorf("an author with nothing on the shelf was found: %v", got)
	}
	if got := names(strangerToken, "/authors"); len(got) != 0 {
		t.Errorf("a reader with no library sees authors: %v", got)
	}
}

func TestAnAuthorsPageListsTheirBooksOnTheShelfPostgres(t *testing.T) {
	h := newHarness(t)
	c := h.authorShelf(t)
	reader, token := h.user(t, "reader", "read")
	h.grant(t, reader, c.Library, false)
	_, strangerToken := h.user(t, "stranger", "read")
	author := "/authors/" + db.UUIDString(c.Burroughs)

	var page struct{ Items []authorBookRow }
	if code := h.getJSON(t, token, author+"/books", &page); code != http.StatusOK {
		t.Fatalf("books = %d", code)
	}
	titles := []string{}
	for _, b := range page.Items {
		titles = append(titles, b.Title)
		if b.State != "have" || !slices.Equal(b.Formats, []string{"audiobook"}) || b.EditionID == "" || !b.HasAudio {
			t.Errorf("%q = %+v, want a book on the shelf with its copy", b.Title, b)
		}
		if b.Title == "The Warlord of Mars" && b.SeriesPosition != "10" {
			t.Errorf("Warlord of Mars position = %q, want the source's own text", b.SeriesPosition)
		}
	}
	// Series first, in numeric position order, then the standalones; the book
	// with no edition is not among them.
	want := []string{"A Princess of Mars", "The Gods of Mars", "The Warlord of Mars", "The Monster Men"}
	if !slices.Equal(titles, want) {
		t.Errorf("books:\n got %v\nwant %v", titles, want)
	}

	var head struct {
		Name  string `json:"name"`
		Books int    `json:"books"`
	}
	if code := h.getJSON(t, token, author, &head); code != http.StatusOK || head.Books != 4 {
		t.Errorf("author = %d %+v, want 4 books", code, head)
	}
	// A reader who can see none of their books finds the author and nothing of
	// theirs; an id that is no person is a 404.
	if code := h.getJSON(t, strangerToken, author, &head); code != http.StatusOK || head.Books != 0 {
		t.Errorf("stranger's author = %d %+v, want 0 books", code, head)
	}
	page.Items = nil
	if code := h.getJSON(t, strangerToken, author+"/books", &page); code != http.StatusOK || len(page.Items) != 0 {
		t.Errorf("stranger's books = %d %v, want none", code, page.Items)
	}
	if code := h.getJSON(t, token, "/authors/00000000-0000-0000-0000-000000000001/books", nil); code != http.StatusNotFound {
		t.Errorf("no such author = %d, want 404", code)
	}
}

// A cover the shelf has is the book's cover, and only from a library the
// reader can see: a reader with no grant is answered as though there were
// none, because there is none they may see.
func TestTheShelfsOwnCoverIsTheWorksCoverPostgres(t *testing.T) {
	h := newHarness(t)
	c := h.authorShelf(t)
	reader, readerToken := h.user(t, "reader", "read")
	h.grant(t, reader, c.Library, false)
	_, strangerToken := h.user(t, "stranger", "read")

	ctx := context.Background()
	theMonsterMen := c.Works["The Monster Men"]
	var edition, asset pgtype.UUID
	if err := h.pool.QueryRow(ctx,
		`SELECT edition_id FROM edition_works WHERE work_id = $1`, theMonsterMen).Scan(&edition); err != nil {
		t.Fatalf("find the edition: %v", err)
	}
	if err := h.pool.QueryRow(ctx,
		`INSERT INTO assets (content_hash, media_type, byte_size)
		 VALUES (repeat('a', 64), 'image/jpeg', 10) RETURNING id`).Scan(&asset); err != nil {
		t.Fatalf("insert asset: %v", err)
	}
	h.exec(t, `UPDATE editions SET cover_asset_id = $1 WHERE id = $2`, asset, edition)

	get := func(token, path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		return rec
	}
	wantAsset := "/api/assets/" + db.UUIDString(asset)
	for _, path := range []string{
		"/works/" + db.UUIDString(theMonsterMen) + "/cover",
		"/works/" + db.UUIDString(theMonsterMen) + "/cover?medium=ebook",
		"/books/" + db.UUIDString(edition) + "/cover",
	} {
		rec := get(readerToken, path)
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != wantAsset {
			t.Errorf("reader %s = %d %q, want 302 to %s", path, rec.Code, rec.Header().Get("Location"), wantAsset)
		}
		if rec := get(strangerToken, path); rec.Code != http.StatusNotFound {
			t.Errorf("stranger %s = %d %q, want 404", path, rec.Code, rec.Header().Get("Location"))
		}
	}

	// The card is told there is one to ask for.
	var page struct{ Items []authorBookRow }
	h.getJSON(t, readerToken, "/authors/"+db.UUIDString(c.Burroughs)+"/books", &page)
	for _, b := range page.Items {
		if got := b.Title == "The Monster Men"; b.HasCover != got {
			t.Errorf("%q has_cover = %v, want %v", b.Title, b.HasCover, got)
		}
	}
}
