package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
	"github.com/Fabled-Sword/librarian/internal/db/dbtest"
)

// A series' own page, against a real database: the order is position_sort
// with the unnumbered last, an omnibus stands at every place its books hold,
// and what the reader may see is library_access's answer.

type seriesViewBody struct {
	Name   string `json:"name"`
	Author *struct {
		Name string `json:"name"`
	} `json:"author"`
	Books   int `json:"books"`
	Gaps    int `json:"gaps"`
	Volumes []struct {
		Position string `json:"position"`
		Title    string `json:"title"`
		Finished bool   `json:"finished"`
		Absent   bool   `json:"absent"`
		CoverURL string `json:"cover_url"`
		Copies   []struct {
			Title      string   `json:"title"`
			Format     string   `json:"format"`
			HoldsWorks int      `json:"holds_works"`
			State      string   `json:"state"`
			Authors    []string `json:"authors"`
		} `json:"copies"`
	} `json:"volumes"`
	Next *struct {
		Title string `json:"title"`
	} `json:"next"`
	AlsoIn []struct {
		Name string `json:"name"`
	} `json:"also_in"`
}

func (h *harness) seriesView(t *testing.T, token, id string) (*httptest.ResponseRecorder, seriesViewBody) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/series/"+id, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	var body seriesViewBody
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
	}
	return rec, body
}

func TestASeriesPageListsEveryPlaceInReadingOrderPostgres(t *testing.T) {
	h := newHarness(t)
	books, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	one := dbtest.On(t, h.pool).One
	audio := one(`INSERT INTO libraries (name, format) VALUES ('Audio', 'audiobook') RETURNING id`)
	h.grant(t, uid, audio, false)

	empire := h.filed(t, books, "A Princess of Mars", [2]string{"Barsoom SP", "1"}, [2]string{"Caspak SP", "1"})
	novella := h.filed(t, books, "The Chessmen of Mars", [2]string{"Barsoom SP", "0.5"})
	well := h.filed(t, books, "The Gods of Mars", [2]string{"Barsoom SP", "2"})
	hero := h.filed(t, books, "The Warlord of Mars", [2]string{"Barsoom SP", "3"})
	h.filed(t, books, "Under the Moons of Mars", [2]string{"Barsoom SP", ""})
	// Book 3's own copy is not here: only the omnibus holds it.
	h.exec(t, `DELETE FROM editions WHERE id IN (SELECT edition_id FROM edition_works WHERE work_id = $1)`, hero)

	person := one(`INSERT INTO people (name, sort_name) VALUES ('Edgar Rice Burroughs', 'burroughs, edgar rice') RETURNING id`)
	for _, w := range []any{empire, novella, well, hero} {
		h.exec(t, `INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, w, person)
	}

	// The omnibus holds books 2 and 3, and so stands at both places.
	omnibus := one(`INSERT INTO editions (library_id, format, title) VALUES ($1, 'ebook', 'Barsoom Omnibus') RETURNING id`, books)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0), ($1, $3, 1)`, omnibus, well, hero)
	// Book 1 is held as an audiobook too.
	heard := one(`INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, audio)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, heard, empire)

	// The novella and book 1's ebook are finished: book 2 is next.
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id, finished_at)
	           SELECT $1, editions.id, now() FROM editions
	           JOIN edition_works ew ON ew.edition_id = editions.id
	           WHERE ew.work_id = ANY($2::uuid[]) AND editions.format = 'ebook'`, uid, []pgtype.UUID{novella, empire})

	var series string
	if err := h.pool.QueryRow(t.Context(), `SELECT id::text FROM series WHERE name = 'Barsoom SP'`).Scan(&series); err != nil {
		t.Fatalf("series: %v", err)
	}
	rec, page := h.seriesView(t, token, series)
	if rec.Code != http.StatusOK {
		t.Fatalf("series page: %d %s", rec.Code, rec.Body.String())
	}

	if page.Name != "Barsoom SP" || page.Author == nil || page.Author.Name != "Edgar Rice Burroughs" {
		t.Errorf("heading = %q by %+v", page.Name, page.Author)
	}
	var places []string
	for _, v := range page.Volumes {
		places = append(places, v.Position+" "+v.Title)
	}
	want := []string{
		"0.5 The Chessmen of Mars", "1 A Princess of Mars", "2 The Gods of Mars",
		"3 The Warlord of Mars", " Under the Moons of Mars",
	}
	if !slices.Equal(places, want) {
		t.Fatalf("places = %q, want %q", places, want)
	}
	if page.Books != 5 {
		t.Errorf("books = %d, want 5", page.Books)
	}

	formats := func(i int) []string {
		var out []string
		for _, c := range page.Volumes[i].Copies {
			out = append(out, c.Format+":"+c.Title)
		}
		slices.Sort(out)
		return out
	}
	if got, want := formats(1), []string{"audiobook:A Princess of Mars", "ebook:A Princess of Mars"}; !slices.Equal(got, want) {
		t.Errorf("book 1 copies = %v, want %v", got, want)
	}
	if got, want := formats(2), []string{"ebook:Barsoom Omnibus", "ebook:The Gods of Mars"}; !slices.Equal(got, want) {
		t.Errorf("book 2 copies = %v, want %v", got, want)
	}
	if got, want := formats(3), []string{"ebook:Barsoom Omnibus"}; !slices.Equal(got, want) {
		t.Errorf("book 3 copies = %v, want %v: the omnibus stands where its second book does", got, want)
	}
	for _, c := range page.Volumes[3].Copies {
		if c.HoldsWorks != 2 {
			t.Errorf("the omnibus says it holds %d books, want 2", c.HoldsWorks)
		}
		if len(c.Authors) == 0 {
			t.Errorf("the omnibus copy has no byline: the copies went through fillCards out of step")
		}
	}

	// Finished is any copy: the ebook was read, the audiobook was not.
	if !page.Volumes[1].Finished {
		t.Errorf("book 1 is not finished though its ebook is")
	}
	for _, c := range page.Volumes[1].Copies {
		if want := map[string]string{"ebook": "finished", "audiobook": "unread"}[c.Format]; c.State != want {
			t.Errorf("book 1 %s copy state = %q, want %q", c.Format, c.State, want)
		}
	}
	if page.Next == nil || page.Next.Title != "The Gods of Mars" {
		t.Errorf("next = %+v, want The Gods of Mars", page.Next)
	}
	if len(page.AlsoIn) != 1 || page.AlsoIn[0].Name != "Caspak SP" {
		t.Errorf("also in = %+v, want Caspak SP", page.AlsoIn)
	}

	// A reader with no library holding it is told there is no such series,
	// and so is anyone asking for an id that names none.
	_, stranger := h.user(t, "stranger", "read")
	if rec, _ := h.seriesView(t, stranger, series); rec.Code != http.StatusNotFound {
		t.Errorf("a reader without access got %d, want 404", rec.Code)
	}
	if rec, _ := h.seriesView(t, token, db.UUIDString(person)); rec.Code != http.StatusNotFound {
		t.Errorf("an id naming no series got %d, want 404", rec.Code)
	}
}

func TestTheSeriesTabSortsByNameAndFiltersByWhereTheReaderStandsPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	finish := func(work any) {
		t.Helper()
		h.exec(t, `INSERT INTO finished_records (user_id, edition_id, finished_at)
		           SELECT $1, edition_id, now() FROM edition_works WHERE work_id = $2`, uid, work)
	}

	h.filed(t, lib, "Z1", [2]string{"Zebra ST", "1"})
	h.filed(t, lib, "Z2", [2]string{"Zebra ST", "2"})
	finish(h.filed(t, lib, "A1", [2]string{"Aardvark ST", "1"}))
	h.filed(t, lib, "A2", [2]string{"Aardvark ST", "2"})
	finish(h.filed(t, lib, "M1", [2]string{"Mongoose ST", "1"}))
	finish(h.filed(t, lib, "M2", [2]string{"Mongoose ST", "2"}))

	names := func(query string) []string {
		t.Helper()
		var out []string
		for _, c := range h.seriesShelf(t, token, "?library_id="+db.UUIDString(lib)+"&sort=name&"+query).Items {
			out = append(out, c.Name)
		}
		return out
	}
	for state, want := range map[string][]string{
		"":          {"Aardvark ST", "Mongoose ST", "Zebra ST"},
		"unstarted": {"Zebra ST"},
		"reading":   {"Aardvark ST"},
		"finished":  {"Mongoose ST"},
	} {
		if got := names("state=" + state); !slices.Equal(got, want) {
			t.Errorf("state=%q = %v, want %v", state, got, want)
		}
	}

	for _, bad := range []string{"?state=gave_up", "?sort=length"} {
		req := httptest.NewRequest(http.MethodGet, "/series-shelf"+bad, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		h.handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s answered %d, want 400", bad, rec.Code)
		}
	}
}

func TestASeriesShowsItsBooksNotInTheLibraryAndABookArrivingFillsItsPlacePostgres(t *testing.T) {
	h := newHarness(t)
	books, token := h.shelfLibrary(t)
	one := dbtest.On(t, h.pool).One
	h.filed(t, books, "A Princess of Mars", [2]string{"Barsoom GP", "1"})
	history := h.filed(t, books, "Under the Moons of Mars", [2]string{"Barsoom GP", ""})
	// Under the Moons of Mars is Hardcover's record 7677099 though the series gives it no
	// number here; Hardcover's place for it is no gap.
	h.exec(t, `INSERT INTO work_identifiers (work_id, scheme, value) VALUES ($1, 'hardcover', '7677099')`, history)

	var series pgtype.UUID
	if err := h.pool.QueryRow(t.Context(), `SELECT id FROM series WHERE name = 'Barsoom GP'`).Scan(&series); err != nil {
		t.Fatalf("series: %v", err)
	}
	jacket := one(`INSERT INTO assets (content_hash, media_type, byte_size)
	               VALUES (md5(random()::text) || md5(random()::text), 'image/jpeg', 10) RETURNING id`)
	h.exec(t, `INSERT INTO provider_covers (provider_code, external_id, cover_url, asset_id)
	           VALUES ('hardcover', '7677002', 'https://assets.hardcover.app/well.jpeg', $1)`, jacket)
	for _, sl := range [][3]string{
		{"0.5", "The Chessmen of Mars", "7677005"},
		{"1", "A Princess of Mars", "7677001"},
		{"2", "The Gods of Mars", "7677002"},
		{"3", "The Warlord of Mars", "7677003"},
		{"3.5", "Under the Moons of Mars", "7677099"},
	} {
		h.exec(t, `INSERT INTO series_slots (series_id, position, position_sort, provider_code, external_id, title)
		           VALUES ($1, $2::text, $2::text::numeric, 'hardcover', $3, $4)`, series, sl[0], sl[2], sl[1])
	}

	places := func() ([]string, seriesViewBody) {
		t.Helper()
		rec, page := h.seriesView(t, token, db.UUIDString(series))
		if rec.Code != http.StatusOK {
			t.Fatalf("series page: %d %s", rec.Code, rec.Body.String())
		}
		var out []string
		for _, v := range page.Volumes {
			mark := ""
			if v.Absent {
				mark = " (absent)"
				if len(v.Copies) != 0 {
					t.Errorf("the gap at %s has copies", v.Position)
				}
			}
			out = append(out, v.Position+" "+v.Title+mark)
		}
		return out, page
	}

	got, page := places()
	want := []string{
		"0.5 The Chessmen of Mars (absent)", "1 A Princess of Mars", "2 The Gods of Mars (absent)",
		"3 The Warlord of Mars (absent)", " Under the Moons of Mars",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("places = %q, want %q", got, want)
	}
	if page.Books != 2 || page.Gaps != 3 {
		t.Errorf("books, gaps = %d, %d; want 2, 3", page.Books, page.Gaps)
	}
	if page.Volumes[2].CoverURL != "/api/assets/"+db.UUIDString(jacket) {
		t.Errorf("the gap's cover = %q, want the stored Hardcover cover", page.Volumes[2].CoverURL)
	}
	if page.Next == nil || page.Next.Title != "A Princess of Mars" {
		t.Errorf("next = %+v, want A Princess of Mars: a gap is never where the reader carries on", page.Next)
	}

	// Book 2 arrives on the shelf, and stands where its gap was.
	h.filed(t, books, "The Gods of Mars", [2]string{"Barsoom GP", "2"})
	got, page = places()
	want[2] = "2 The Gods of Mars"
	if !slices.Equal(got, want) {
		t.Fatalf("after book 2 arrived, places = %q, want %q", got, want)
	}
	if page.Gaps != 2 {
		t.Errorf("gaps = %d after book 2 arrived, want 2", page.Gaps)
	}
}

// A series is headed by the author most of the reader's books in it are by.
// Books in a library the reader cannot open are not counted: their author's
// name would say something about that library, and the series would open on
// an author whose books in it the reader cannot see.
func TestASeriesIsHeadedByTheAuthorOfTheBooksTheReaderCanSeePostgres(t *testing.T) {
	h := newHarness(t)
	books, token := h.shelfLibrary(t)
	one := dbtest.On(t, h.pool).One
	hidden := one(`INSERT INTO libraries (name, format) VALUES ('Elsewhere', 'ebook') RETURNING id`)

	seen := one(`INSERT INTO people (name, sort_name) VALUES ('Seen Author LA', 'author la, seen') RETURNING id`)
	unseen := one(`INSERT INTO people (name, sort_name) VALUES ('Unseen Author LA', 'author la, unseen') RETURNING id`)
	credit := func(work, person any) {
		t.Helper()
		h.exec(t, `INSERT INTO work_contributors (work_id, person_id, role) VALUES ($1, $2, 'author')`, work, person)
	}
	credit(h.filed(t, books, "Lead One", [2]string{"Lead ACL", "1"}), seen)
	credit(h.filed(t, hidden, "Lead Two", [2]string{"Lead ACL", "2"}), unseen)
	credit(h.filed(t, hidden, "Lead Three", [2]string{"Lead ACL", "3"}), unseen)

	var series string
	if err := h.pool.QueryRow(t.Context(), `SELECT id::text FROM series WHERE name = 'Lead ACL'`).Scan(&series); err != nil {
		t.Fatalf("series: %v", err)
	}
	const want = "Seen Author LA"

	rec, page := h.seriesView(t, token, series)
	if rec.Code != http.StatusOK {
		t.Fatalf("series page: %d %s", rec.Code, rec.Body.String())
	}
	if page.Author == nil || page.Author.Name != want {
		t.Errorf("the series page is headed by %+v, want %s", page.Author, want)
	}

	shelved := false
	for _, c := range h.seriesShelf(t, token, "?library_id="+db.UUIDString(books)).Items {
		if c.Name != "Lead ACL" {
			continue
		}
		shelved = true
		if c.Author == nil || c.Author.Name != want {
			t.Errorf("the series shelf's card is by %+v, want %s", c.Author, want)
		}
	}
	if !shelved {
		t.Errorf("Lead ACL is not on the series shelf")
	}

	req := httptest.NewRequest(http.MethodGet, "/series?q=Lead+ACL", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	var found struct {
		Items []seriesMatch `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &found); err != nil || len(found.Items) != 1 {
		t.Fatalf("series search: %d %s", rec.Code, rec.Body.String())
	}
	if got := found.Items[0].AuthorName; got != want {
		t.Errorf("series search offers it by %q, want %s", got, want)
	}
}
