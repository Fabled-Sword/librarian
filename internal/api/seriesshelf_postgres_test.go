package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Fabled-Sword/librarian/internal/db"
)

// The Series shelf: one card per series, newest arrival first, its
// books stacked in series order. Against Postgres because the order is a
// max() over a filtered join and the stack a windowed cut, and a fake of
// either would be the predicate written twice.
//
// SERIES NAMES OF THEIR OWN, one set per test: newHarness
// truncates users and libraries, not works or series, and filed() finds a
// series by name. The shelf counts a series' books across the whole catalogue
// to leave out a series of one, so a shared "Tarzan" would pass or fail
// on whichever earlier test had filed a second book in it.

type seriesPage struct {
	Items []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Author *struct {
			Name string `json:"name"`
		} `json:"author"`
		Books int `json:"books"`
		Stack []struct {
			Title string `json:"title"`
		} `json:"stack"`
		Next *struct {
			Title string `json:"title"`
		} `json:"next"`
	} `json:"items"`
	Next int `json:"next_page"`
}

func (h *harness) seriesShelf(t *testing.T, token, query string) seriesPage {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/series-shelf"+query, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("series shelf: %d %s", rec.Code, rec.Body.String())
	}
	var page seriesPage
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return page
}

func (h *harness) arrived(t *testing.T, work pgtype.UUID, age string) {
	t.Helper()
	h.exec(t, `UPDATE editions SET created_at = now() - $2::interval
	           WHERE id = (SELECT edition_id FROM edition_works WHERE work_id = $1)`, work, age)
}

func TestTheSeriesShelfOrdersByNewestArrivalAndStacksInSeriesOrderPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)

	// Barsoom's books arrived long ago but one landed yesterday; Tarzan's
	// arrived last week. The shelf leads with Barsoom, whatever the names or
	// the counts say — and stacks it in reading order, not arrival order.
	h.arrived(t, h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom SS", "1"}), "90 days")
	h.arrived(t, h.filed(t, lib, "The Warlord of Mars", [2]string{"Barsoom SS", "3"}), "1 day")
	h.arrived(t, h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom SS", "2"}), "60 days")
	h.arrived(t, h.filed(t, lib, "Tarzan of the Apes", [2]string{"Tarzan SS", "1"}), "7 days")
	h.uncopied(t, h.filed(t, lib, "The Return of Tarzan", [2]string{"Tarzan SS", "2"}), 500)
	h.filed(t, lib, "The Monster Men") // no series: not a card

	page := h.seriesShelf(t, token, "?library_id="+db.UUIDString(lib))
	var names []string
	for _, c := range page.Items {
		names = append(names, c.Name)
	}
	if want := []string{"Barsoom SS", "Tarzan SS"}; !slices.Equal(names, want) {
		t.Fatalf("series = %v, want %v", names, want)
	}
	mist := page.Items[0]
	if mist.Books != 3 {
		t.Errorf("Barsoom counts %d books, want 3", mist.Books)
	}
	var stack []string
	for _, b := range mist.Stack {
		stack = append(stack, b.Title)
	}
	if want := []string{"A Princess of Mars", "The Gods of Mars", "The Warlord of Mars"}; !slices.Equal(stack, want) {
		t.Errorf("stack = %v, want series order %v", stack, want)
	}
	if page.Next != 0 {
		t.Errorf("next_page = %d on a shelf of two", page.Next)
	}
}

// A card stacks only what its count includes: the library on screen, and the
// languages the reader reads. A series held in another library is not on
// this library's shelf at all.
func TestTheSeriesShelfFollowsTheLibraryOnScreenPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	var audio pgtype.UUID
	if err := h.pool.QueryRow(t.Context(),
		`INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`).Scan(&audio); err != nil {
		t.Fatalf("library: %v", err)
	}
	var uid pgtype.UUID
	if err := h.pool.QueryRow(t.Context(), `SELECT id FROM users WHERE username = 'shelf-reader'`).Scan(&uid); err != nil {
		t.Fatalf("user: %v", err)
	}
	h.grant(t, uid, audio, false)

	h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom SS library", "1"})
	h.uncopied(t, h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom SS library", "2"}), 500)
	h.filed(t, audio, "Tarzan of the Apes", [2]string{"Tarzan SS library", "1"})
	h.uncopied(t, h.filed(t, lib, "The Return of Tarzan", [2]string{"Tarzan SS library", "2"}), 500)

	page := h.seriesShelf(t, token, "?library_id="+db.UUIDString(lib))
	if len(page.Items) != 1 || page.Items[0].Name != "Barsoom SS library" {
		t.Fatalf("the ebook library's shelf = %+v, want Barsoom alone", page.Items)
	}
	// Without a library: every series the reader can see.
	if page := h.seriesShelf(t, token, ""); len(page.Items) != 2 {
		t.Errorf("every library's shelf has %d series, want 2", len(page.Items))
	}
}

// A reader with no access to the library sees no series from it: the ACL is
// the shelf's own JOIN, so a series name — which is a title — cannot leak.
func TestTheSeriesShelfIsGatedByLibraryAccessPostgres(t *testing.T) {
	h := newHarness(t)
	lib, _ := h.shelfLibrary(t)
	h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom SS gate", "1"})
	h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom SS gate", "2"})
	_, stranger := h.user(t, "stranger", "read")

	if page := h.seriesShelf(t, stranger, ""); len(page.Items) != 0 {
		t.Fatalf("a reader with no access sees %+v", page.Items)
	}
}

// The card starts the reader where they are in the series: its Next
// is the first book in series order they have not finished — finished in any
// format — and it is named even when it lies past the stack's cut.
func TestTheSeriesCardKnowsTheReadersNextBookPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	finish := func(work pgtype.UUID) {
		t.Helper()
		h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
		           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, uid, work)
	}
	titles := []string{"One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight"}
	works := make([]pgtype.UUID, len(titles))
	for i, title := range titles {
		works[i] = h.filed(t, lib, title, [2]string{"Octet", strconv.Itoa(i + 1)})
	}

	next := func() string {
		t.Helper()
		page := h.seriesShelf(t, token, "?library_id="+db.UUIDString(lib))
		if len(page.Items) != 1 {
			t.Fatalf("cards = %d, want 1", len(page.Items))
		}
		c := page.Items[0]
		if len(c.Stack) != seriesStackDepth {
			t.Fatalf("stack of %d, want the first %d", len(c.Stack), seriesStackDepth)
		}
		if c.Next == nil {
			return ""
		}
		return c.Next.Title
	}

	// Nothing read: the series starts at its first book.
	if got := next(); got != "One" {
		t.Errorf("unread series: next %q, want One", got)
	}
	// The first two read: the third.
	finish(works[0])
	finish(works[1])
	if got := next(); got != "Three" {
		t.Errorf("two read: next %q, want Three", got)
	}
	// Seven read: the eighth, which is past the stack of six and named anyway.
	for _, w := range works[2:7] {
		finish(w)
	}
	if got := next(); got != "Eight" {
		t.Errorf("seven read: next %q, want Eight", got)
	}
	// All read: no next.
	finish(works[7])
	if got := next(); got != "" {
		t.Errorf("all read: next %q, want none", got)
	}
}

// A series of one book is not a card. Counted over the catalogue, not the
// shelf: a series whose book 2 is not here is still a series, and a book
// filed at two positions of one is still one book.
func TestTheSeriesShelfLeavesOutASeriesOfOneBookPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)

	h.filed(t, lib, "The Thirty-Nine Steps", [2]string{"Hannay SS one", "1"})
	h.filed(t, lib, "A Princess of Mars", [2]string{"Barsoom SS one", "1"})
	h.uncopied(t, h.filed(t, lib, "The Gods of Mars", [2]string{"Barsoom SS one", "2"}), 500)
	h.filed(t, lib, "The Complete Omnibus", [2]string{"Omnibus SS one", "1"}, [2]string{"Omnibus SS one", "2"})

	page := h.seriesShelf(t, token, "?library_id="+db.UUIDString(lib))
	var names []string
	for _, c := range page.Items {
		names = append(names, c.Name)
	}
	if want := []string{"Barsoom SS one"}; !slices.Equal(names, want) {
		t.Fatalf("series = %v, want %v", names, want)
	}
	if page.Items[0].Books != 1 {
		t.Errorf("Barsoom counts %d books, want the 1 on the shelf", page.Items[0].Books)
	}
}

// A card counts and stacks books, not copies, as the series page does: a
// book held as an ebook and as an audiobook is one book. And a book is
// finished when any copy of it is, so a series read through in one format is
// finished on the shelf's Reading filter while the other format's copies sit
// unread.
func TestTheSeriesCardCountsAndStacksBooksNotCopiesPostgres(t *testing.T) {
	h := newHarness(t)
	lib, token := h.shelfLibrary(t)
	uid := h.readerID(t, "shelf-reader")
	audio := h.one(t, `INSERT INTO libraries (name, format) VALUES ('Audiobooks', 'audiobook') RETURNING id`)
	h.grant(t, uid, audio, false)

	first := h.filed(t, lib, "At the Earth's Core", [2]string{"Pellucidar SS copies", "1"})
	second := h.filed(t, lib, "Pellucidar", [2]string{"Pellucidar SS copies", "2"})
	listened := h.one(t, `INSERT INTO editions (library_id, format) VALUES ($1, 'audiobook') RETURNING id`, audio)
	h.exec(t, `INSERT INTO edition_works (edition_id, work_id, ordinal) VALUES ($1, $2, 0)`, listened, first)

	card := func(query string) (int, bool) {
		t.Helper()
		page := h.seriesShelf(t, token, query)
		for _, c := range page.Items {
			if c.Name == "Pellucidar SS copies" {
				return c.Books, true
			}
		}
		return 0, false
	}
	if books, ok := card(""); !ok || books != 2 {
		t.Fatalf("Pellucidar counts %d books (on shelf: %v), want 2: three copies of two books", books, ok)
	}
	// And stacks each book once, not its ebook beside its audiobook.
	var stack []string
	for _, c := range h.seriesShelf(t, token, "").Items {
		if c.Name == "Pellucidar SS copies" {
			for _, b := range c.Stack {
				stack = append(stack, b.Title)
			}
		}
	}
	if want := []string{"At the Earth's Core", "Pellucidar"}; !slices.Equal(stack, want) {
		t.Errorf("stack = %v, want each book once %v", stack, want)
	}

	// The first book listened to, the second read: every book is finished,
	// though the first's ebook never was.
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id) VALUES ($1, $2)`, uid, listened)
	h.exec(t, `INSERT INTO finished_records (user_id, edition_id)
	           SELECT $1, edition_id FROM edition_works WHERE work_id = $2`, uid, second)
	if _, ok := card("?state=finished"); !ok {
		t.Errorf("a series whose every book is finished in some format is not under Finished")
	}
	if _, ok := card("?state=reading"); ok {
		t.Errorf("a series whose every book is finished is still under Reading")
	}
}
