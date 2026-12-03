package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// Up next: the book after the furthest one reached, in each series
// the reader is reading through in this library's medium. Against Postgres
// because the whole rule is the query's.
//
// SERIES NAMES OF THEIR OWN, one set per test. newHarness truncates users and
// libraries, not works or series, and filed() finds a series by name — so a
// plain "Barsoom" here collects every earlier test's Barsoom books, and the
// next book after this reader's book 1 was another test's book 2, held by
// nobody here.

type upNextPage struct {
	Items []struct {
		Series struct {
			Name string `json:"name"`
		} `json:"series"`
		Position string `json:"position"`
		WorkID   string `json:"work_id"`
		Title    string `json:"title"`
		Book     *struct {
			ID string `json:"id"`
		} `json:"book"`
		CoverURL string `json:"cover_url"`
	} `json:"items"`
}

func (h *harness) upNext(t *testing.T, token string, lib pgtype.UUID) upNextPage {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/up-next?library_id="+db.UUIDString(lib), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("up next: %d %s", rec.Code, rec.Body.String())
	}
	var page upNextPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return page
}

// uncopied leaves a work in the catalogue with no copy on any shelf — the
// next book a series is waiting on — and gives it the facts a want is held to.
func (h *harness) uncopied(t *testing.T, work pgtype.UUID, readers int) {
	t.Helper()
	h.exec(t, `DELETE FROM editions WHERE id IN (SELECT edition_id FROM edition_works WHERE work_id = $1)`, work)
	h.exec(t, `INSERT INTO catalogue_facts (work_id, provider_code, readers, author_credit, cover_url)
	           VALUES ($1, 'hardcover', $2, true, 'https://example.invalid/c.jpg')`, work, readers)
}

func TestUpNextIsTheBookAfterTheFurthestReachedPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	read := func(work pgtype.UUID, how, ago string) {
		t.Helper()
		switch how {
		case "finished":
			h.exec(t, `INSERT INTO finished_records (user_id, edition_id, finished_at)
			           SELECT $1, edition_id, now() - $3::interval FROM edition_works WHERE work_id = $2`, uid, work, ago)
		case "reading":
			h.exec(t, `INSERT INTO reading_positions (user_id, edition_id, position_kind, position_value, progress_pct, updated_at)
			           SELECT $1, edition_id, 'page', '10', 20, now() - $3::interval FROM edition_works WHERE work_id = $2`, uid, work, ago)
		}
	}

	// Barsoom: book 1 finished a month ago. Book 2 is on the shelf.
	read(h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom UN", "1"}), "finished", "30 days")
	h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom UN", "2"})
	h.filed(t, lib, "The Warlord of Mars", [2]string{"Barsoom UN", "3"})

	// Tarzan: 1 finished, 2 being read yesterday. 2.5 is a book with no
	// copy the reader can open, so it is passed over; 3 is a gap the series
	// lists and the shelf does not hold, and is offered as not here.
	read(h.filed(t, lib, "Tarzan of the Apes", [2]string{"Tarzan UN", "1"}), "finished", "60 days")
	read(h.filed(t, lib, "The Return of Tarzan", [2]string{"Tarzan UN", "2"}), "reading", "1 day")
	h.uncopied(t, h.filed(t, lib, "Jungle Tales", [2]string{"Tarzan UN", "2.5"}), 4)
	h.exec(t, `INSERT INTO series_slots (series_id, position, position_sort, provider_code, external_id, title)
	           SELECT id, '3', 3, 'hardcover', '7711003', 'The Beasts of Tarzan' FROM series WHERE name = 'Tarzan UN'`)

	// Not begun: no entry.
	h.filed(t, lib, "The Monster Men")
	h.filed(t, lib, "The Outlaw of Torn", [2]string{"The Outlaw of Torn UN", "1"})

	page := h.upNext(t, token, lib)
	var got []string
	for _, it := range page.Items {
		got = append(got, it.Series.Name+" "+it.Position+" "+it.Title)
	}
	// Most recent reading first: Tarzan was read yesterday.
	if want := []string{"Tarzan UN 3 The Beasts of Tarzan", "Barsoom UN 2 The Gods of Mars"}; !slices.Equal(got, want) {
		t.Fatalf("up next = %v, want %v", got, want)
	}
	storm, mist := page.Items[0], page.Items[1]
	if storm.Book != nil || storm.WorkID != "" {
		t.Errorf("The Beasts of Tarzan is a gap, but came back as book %+v, work %q", storm.Book, storm.WorkID)
	}
	if mist.Book == nil {
		t.Error("The Gods of Mars is on the shelf, but came back without its copy")
	}
}

// Kept apart by medium: a series listened to is up next on the
// audiobook shelf, not on the ebook one — and a book read in the other
// medium is not offered as next in this one.
func TestUpNextFollowsTheMediumItWasReadInPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	var audio pgtype.UUID
	if err := h.pool.QueryRow(t.Context(),
		`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`).Scan(&audio); err != nil {
		t.Fatalf("library: %v", err)
	}
	h.grant(t, uid, audio, false)

	heard := h.filed(t, audio, "A Princess of Mars", [2]string{"Barsoom UN medium", "1"})
	h.exec(t, `UPDATE editions SET format = 'audiobook'
	           WHERE id IN (SELECT edition_id FROM edition_works WHERE work_id = $1)`, heard)
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
	           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, uid, heard)
	well := h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom UN medium", "2"})

	if page := h.upNext(t, token, lib); len(page.Items) != 0 {
		t.Errorf("the ebook shelf offers %+v for a series only listened to", page.Items)
	}
	// On the audiobook shelf the series is running, and book 2 is next — held
	// as an ebook, so it qualifies, but with no audiobook copy the card says
	// it is not here.
	page := h.upNext(t, token, audio)
	if len(page.Items) != 1 || page.Items[0].Title != "The Gods of Mars" || page.Items[0].Book != nil {
		t.Fatalf("the audiobook shelf = %+v, want The Gods of Mars, with no audiobook copy", page.Items)
	}

	// Read book 2 as an ebook: it is no longer next on either shelf.
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
	           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, uid, well)
	if page := h.upNext(t, token, audio); len(page.Items) != 0 {
		t.Errorf("a book finished as an ebook is still next on the audiobook shelf: %+v", page.Items)
	}
}

// Another reader's reading is not this reader's series.
func TestUpNextIsTheReadersOwnPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	other, _ := h.user(t, "someone-else", "read")
	h.grant(t, other, lib, false)
	first := h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom UN own", "1"})
	h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom UN own", "2"})
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
	           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, other, first)

	if page := h.upNext(t, token, lib); len(page.Items) != 0 {
		t.Errorf("up next = %+v from someone else's reading", page.Items)
	}
}
